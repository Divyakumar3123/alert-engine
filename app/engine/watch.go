package engine

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/alert"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// watch is one rule on one symbol.
type watch struct {
	rule   *rule.Rule
	symbol string
	number int // the symbol's place in the rule, for the ids of alerts
	check  rule.Check
	reads  []read
	state  watchState
	held   rule.Frame // last check before waiting for history
	latest rule.Frame // of a daily rule: the values on the latest candle it was given, for whoever looks; not saved
}

// read is where a watch finds the value of one operand.
type read struct {
	key   string
	place int
}

// watchState is what must survive a restart.
type watchState struct {
	rule.Latch
	Last  time.Time `json:"last,omitzero"`  // the latest daily candle that was checked
	Known []string  `json:"known,omitzero"` // the ids of the events it was told about, the latest last; nil before the first list
}

// add starts a rule on each of its symbols, with the states it had before a restart.
func (e *Engine) add(r *rule.Rule, states map[string]watchState) {
	operands := rule.Operands(r.Tree)
	for number, name := range r.Symbols {
		w := &watch{rule: r, symbol: name, number: number, state: states[name]}
		place := rule.InOrder(operands) // daily rules bring their own values
		if r.Kind == rule.Live {
			s := e.symbolFor(name)
			place = s.place
			for _, o := range operands {
				e.changes.history = append(e.changes.history, s.use(o.(rule.LiveOperand), e.candles)...)
			}
			s.watches = append(s.watches, w)
		}
		w.check = r.Tree.Bind(place)
		for _, o := range operands {
			w.reads = append(w.reads, read{key: o.Key(), place: place(o)})
		}
		e.watches[r.ID] = append(e.watches[r.ID], w)
	}
}

// remove stops a rule on all of its symbols. Only eval symbols that have had a tick stay after their last rule goes,
// because only the engine knows the time of that tick and their candles.
func (e *Engine) remove(watches []*watch) {
	for _, w := range watches {
		s := e.symbols[w.symbol]
		if w.rule.Kind != rule.Live || s == nil {
			continue
		}
		s.watches = slices.DeleteFunc(s.watches, func(other *watch) bool { return other == w })
		for _, o := range rule.Operands(w.rule.Tree) {
			s.release(o)
		}
		eval := market.IsEval(s.name)
		if len(s.watches) == 0 && (!eval || s.last.IsZero()) {
			delete(e.symbols, s.name)
			delete(e.changes.symbols, s)
			if !eval {
				e.changes.forgotten[s.name] = true
				e.changes.follow = true
			}
		}
	}
	e.changes.forget(watches)
	delete(e.watches, watches[0].rule.ID)
}

// symbolFor finds a symbol or starts following it.
func (e *Engine) symbolFor(name string) *symbol {
	if s := e.symbols[name]; s != nil {
		return s
	}
	e.wanted++
	s := newSymbol(name, e.wanted)
	if saved, ok := e.restored[name]; ok {
		s.restore(saved)
	}
	e.symbols[name] = s
	if !market.IsEval(name) {
		delete(e.changes.forgotten, name)
		e.changes.follow = true
	}
	return s
}

// liveSymbols lists the symbols to follow on the live feed, the longest wanted first.
func (e *Engine) liveSymbols() []string {
	var live []*symbol
	for _, s := range e.symbols {
		if !market.IsEval(s.name) {
			live = append(live, s)
		}
	}
	slices.SortFunc(live, func(a, b *symbol) int { return a.number - b.number })
	names := make([]string, len(live))
	for i, s := range live {
		names[i] = s.name
	}
	return names
}

// tick moves one symbol one step and checks the rules on it, and only those. Live ticks and eval ticks both come here.
func (e *Engine) tick(t market.Tick, received time.Time) {
	s := e.symbols[t.Symbol]
	if s == nil {
		if !market.IsEval(t.Symbol) {
			return // the last rule on it was deleted a moment ago
		}
		s = e.symbolFor(t.Symbol)
	}
	e.changes.symbols[s] = true
	if t.Time.Before(s.last) { // only on the live feed: eval ticks that go back are refused
		s.correct(t)
		return
	}
	e.changes.candles = append(e.changes.candles, s.step(t)...)
	waits := s.waits()
	for _, w := range s.watches {
		if waits && !s.ready(w) {
			// Compare the last check with the first one after the wait. A price that crosses and
			// comes back during the wait is missed because we do not replay ticks.
			if w.held == nil {
				w.held = slices.Clone(s.before)
			}
			continue
		}
		before := s.before
		switch {
		case w.state.Seen && w.held != nil:
			before = w.held
		case !w.state.Seen && w.held == nil:
			before = nil // a new rule has no tick before its first one, so nothing can cross on it
		}
		w.held = nil
		e.advance(w, before, s.now, t.Moment(), received)
	}
}

// advance checks a rule on its newest values. This is the only place where an alert is born, so the rule "once when it turns
// true, again only after it was false" is written once. It tells whether there is one.
func (e *Engine) advance(w *watch, before, now rule.Frame, at, received time.Time) (fired bool) {
	was := w.state.Latch
	fired = w.state.Step(w.check(before, now))
	if w.state.Latch != was {
		e.changes.watches[w] = true
	}
	if !fired {
		return false
	}
	e.changes.alerts = append(e.changes.alerts, alert.Alert{
		// Made of the rule, the symbol and the number of the firing: the same firing can never have two ids.
		ID:   fmt.Sprintf("a_%s_%d_%d", strings.TrimPrefix(w.rule.ID, "r_"), w.number, w.state.Fired),
		User: w.rule.User, RuleID: w.rule.ID, RuleName: w.rule.Name, Symbol: w.symbol,
		Triggered: at, Detected: e.now().Truncate(time.Microsecond), Received: received.Truncate(time.Microsecond), Values: w.values(now),
	})
	return true
}

// values names what a frame holds for the rule, leaving out what does not exist.
func (w *watch) values(now rule.Frame) map[string]float64 {
	values := make(map[string]float64, len(w.reads))
	for _, r := range w.reads {
		if r.place < len(now) && now[r.place].OK {
			values[r.key] = now[r.place].V
		}
	}
	return values
}
