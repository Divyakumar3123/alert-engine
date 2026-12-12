// Package engine decides alerts. Everything that can change a rule's state goes through one queue into one goroutine: live
// ticks, eval ticks, new and deleted rules, daily candles and history for indicators. So nothing races, and a single
// function decides whether a rule fires.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.etcd.io/bbolt"

	"github.com/Divyakumar3123/alert-engine/app/alert"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// Market is what the engine asks of the outside world. Both calls return at once.
type Market interface {
	// Follow names every live symbol that rules use now, in the order they were first wanted.
	Follow(symbols []string)
	// LoadHistory asks for a symbol's latest candles. The answer comes back through Engine.History.
	LoadHistory(request HistoryRequest)
}

// HistoryRequest asks for the latest candles of a symbol. Number tells the answer to the latest request from a late answer to
// an older one.
type HistoryRequest struct {
	series   *series // A replacement series can reuse the same request number.
	Symbol   string
	Interval market.Interval
	Candles  int
	Number   int
}

// Engine holds the active rules and the state of their symbols. Only the goroutine of Run touches them.
type Engine struct {
	db     *bbolt.DB
	rules  *rule.Repository
	alerts *alert.Repository
	states *repository
	log    *slog.Logger
	now    func() time.Time

	queue   chan command
	stopped chan struct{}
	speed   Speed

	watches  map[string][]*watch // by rule id
	symbols  map[string]*symbol
	added    uint64                 // numbers rules in the order they were made
	wanted   int                    // numbers symbols in the order they were first wanted
	restored map[string]savedSymbol // only while starting
	changes  *changes
}

// command is one thing for the loop to do. An error from do means that it changed nothing.
type command struct {
	do       func() error
	received time.Time
	done     chan<- error // gets the answer once everything is saved; nil when nobody waits for it
}

const (
	queueLength = 4096 // when it is full, senders wait: nothing is dropped and memory stays bounded
	batchLength = 1024
)

// ErrStopped means the engine no longer takes commands.
var ErrStopped = errors.New("the engine has stopped")

// New reads everything that was saved, so the engine continues exactly where the last process ended.
func New(db *bbolt.DB, rules *rule.Repository, alerts *alert.Repository, log *slog.Logger) (*Engine, error) {
	states, err := newRepository(db)
	if err != nil {
		return nil, err
	}
	e := &Engine{
		db: db, rules: rules, alerts: alerts, states: states, log: log, now: time.Now,
		queue:   make(chan command, queueLength),
		stopped: make(chan struct{}),
		watches: make(map[string][]*watch),
		symbols: make(map[string]*symbol),
		changes: newChanges(),
	}
	if err := e.restore(); err != nil {
		return nil, err
	}
	return e, nil
}

// Run works through the queue until ctx ends. It returns an error when something could not be saved: memory is then ahead of
// the disk, so the only safe way on is to start again from what was saved.
func (e *Engine) Run(ctx context.Context, outside Market) error {
	defer close(e.stopped)
	e.ask(outside)
	for {
		select {
		case <-ctx.Done():
			return nil
		case first := <-e.queue:
			if err := e.batch(first); err != nil {
				return fmt.Errorf("save: %w", err)
			}
			e.ask(outside)
		}
	}
}

// batch runs the commands that are waiting, saves all they changed in one transaction, and only then answers them. While one
// batch is being saved the next one collects, so the busier the engine, the larger the batches.
func (e *Engine) batch(first command) error {
	ran := make([]command, 0, 16)
	answers := make([]error, 0, 16)
	for next, more := first, true; more; {
		ran = append(ran, next)
		answers = append(answers, next.do())
		if len(ran) == batchLength {
			break
		}
		select {
		case next = <-e.queue:
		default:
			more = false
		}
	}
	failed := e.save()
	saved := e.now()
	for i, c := range ran {
		if !c.received.IsZero() {
			e.speed.add(saved.Sub(c.received))
		}
		if c.done != nil {
			c.done <- errors.Join(failed, answers[i])
		}
	}
	return failed
}

// ask passes on what the last batch needs from outside.
func (e *Engine) ask(outside Market) {
	if e.changes.follow {
		outside.Follow(e.liveSymbols())
	}
	for _, request := range e.changes.history {
		outside.LoadHistory(request)
	}
	e.changes.follow, e.changes.history = false, nil
}

// send puts a command in the queue and waits until it has been done and saved.
func (e *Engine) send(ctx context.Context, received time.Time, do func() error) error {
	done := make(chan error, 1)
	select {
	case e.queue <- command{do: do, received: received, done: done}:
	case <-e.stopped:
		return ErrStopped
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-done:
		return err
	case <-e.stopped:
		return ErrStopped
	}
}

// tell puts a command in the queue without waiting for its answer. When the queue is full it waits for a place, which makes
// the live feed read slower instead of losing ticks.
func (e *Engine) tell(received time.Time, do func()) {
	select {
	case e.queue <- command{do: func() error { do(); return nil }, received: received}:
	case <-e.stopped:
	}
}

// Add starts a rule. It returns once the rule is saved.
func (e *Engine) Add(ctx context.Context, r *rule.Rule) error {
	return e.send(ctx, time.Time{}, func() error {
		e.added++
		r.Number = e.added
		e.add(r, nil)
		e.changes.rules[r.ID] = r
		return nil
	})
}

// Remove stops and deletes a rule. Alerts it has given stay.
func (e *Engine) Remove(ctx context.Context, user, id string) error {
	return e.send(ctx, time.Time{}, func() error {
		watches := e.watches[id]
		if len(watches) == 0 || watches[0].rule.User != user {
			return rule.ErrNotFound
		}
		e.remove(watches)
		return nil
	})
}

// Live takes one tick from the live feed.
func (e *Engine) Live(t market.Tick) {
	received := e.now()
	e.tell(received, func() { e.tick(t, received) })
}

// OrderError says which eval tick goes back in time.
type OrderError struct {
	Index int
	Tick  market.Tick
}

func (o *OrderError) Error() string {
	return fmt.Sprintf("ticks[%d]: %s timestamp %s is before the previous tick", o.Index, o.Tick.Symbol, alert.Stamp(o.Tick.Time))
}

// Eval takes ticks from /eval/ticks, all of them or, when one goes back in time, none. It returns once every rule has been
// checked and every alert is saved.
func (e *Engine) Eval(ctx context.Context, ticks []market.Tick) error {
	received := e.now()
	return e.send(ctx, received, func() error {
		latest := make(map[string]time.Time)
		for i, t := range ticks {
			last, checked := latest[t.Symbol]
			if s := e.symbols[t.Symbol]; !checked && s != nil {
				last = s.last
			}
			if t.Time.Before(last) {
				return &OrderError{Index: i, Tick: t}
			}
			latest[t.Symbol] = t.Time
		}
		for _, t := range ticks {
			e.tick(t, received)
		}
		return nil
	})
}

// Moment is one step of a daily rule: the values on a candle and on the one before it. Their places follow rule.Operands.
type Moment struct {
	At     time.Time
	Before rule.Frame
	Now    rule.Frame
}

// Advance checks a daily rule on the latest candles of its symbols, oldest first. Candles it has already seen are skipped. A new
// rule begins on the latest one: what came before is for a backtest.
func (e *Engine) Advance(ctx context.Context, ruleID string, moments map[string][]Moment) error {
	return e.send(ctx, time.Time{}, func() error {
		watches := e.watches[ruleID]
		if len(watches) == 0 {
			return rule.ErrNotFound
		}
		for _, w := range watches {
			given := moments[w.symbol]
			if !w.state.Seen && len(given) > 0 {
				given = given[len(given)-1:]
			}
			for _, m := range given {
				w.latest = m.Now
				if m.At.After(w.state.Last) {
					w.state.Last = m.At
					e.changes.watches[w] = true
					e.advance(w, m.Before, m.Now, m.At, time.Time{})
				}
			}
		}
		return nil
	})
}

// History takes the candles the engine asked for, oldest first. The last one may still be open.
func (e *Engine) History(request HistoryRequest, candles []market.Candle) {
	e.tell(time.Time{}, func() {
		if s := e.symbols[request.Symbol]; s != nil {
			s.warm(request, candles)
		}
	})
}

// Reconnected is called after every connect of the live feed, before its first tick. Candles may have been missed, so the
// indicators of live symbols start again from history. Rules that read them wait for it and keep their state.
func (e *Engine) Reconnected() {
	e.tell(time.Time{}, func() {
		for _, s := range e.symbols {
			if !market.IsEval(s.name) {
				e.changes.history = append(e.changes.history, s.restart()...)
			}
		}
	})
}

// Speed is how long ticks take from their arrival until their alerts are saved.
func (e *Engine) Speed() SpeedReport { return e.speed.report() }

// Waiting is how many commands are in the queue.
func (e *Engine) Waiting() int { return len(e.queue) }
