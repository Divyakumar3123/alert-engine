package engine

import (
	"cmp"
	"fmt"
	"slices"

	"go.etcd.io/bbolt"

	"github.com/Divyakumar3123/alert-engine/app/alert"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// changes collects what a batch has changed. Every alert is kept, but a rule's or a symbol's state is written once, with its last
// value, however many ticks moved it.
type changes struct {
	rules     map[string]*rule.Rule // new ones, by id
	removed   []*rule.Rule
	alerts    []alert.Alert
	watches   map[*watch]bool
	symbols   map[*symbol]bool
	forgotten map[string]bool // symbols that no rule uses any more
	candles   []keptCandle

	// For the outside world, not for the disk.
	follow  bool
	history []HistoryRequest
}

// keptCandle is a closed candle that only the engine has.
type keptCandle struct {
	symbol   string
	interval market.Interval
	candle   market.Candle
}

func newChanges() *changes {
	return &changes{
		rules:     make(map[string]*rule.Rule),
		watches:   make(map[*watch]bool),
		symbols:   make(map[*symbol]bool),
		forgotten: make(map[string]bool),
	}
}

func (c *changes) empty() bool {
	return len(c.rules)+len(c.removed)+len(c.alerts)+len(c.watches)+len(c.symbols)+len(c.forgotten)+len(c.candles) == 0
}

// forget notes that a rule is gone. What it has fired in this batch is still saved.
func (c *changes) forget(watches []*watch) {
	for _, w := range watches {
		delete(c.watches, w)
	}
	gone := watches[0].rule
	delete(c.rules, gone.ID)
	c.removed = append(c.removed, gone)
}

// save writes all changes in one transaction: after a kill either all of them are there or none.
func (e *Engine) save() error {
	c := e.changes
	if c.empty() {
		return nil
	}
	err := e.db.Update(func(tx *bbolt.Tx) error {
		for _, r := range c.removed {
			if err := e.rules.Delete(tx, r); err != nil {
				return err
			}
			if err := e.states.deleteWatches(tx, r.ID); err != nil {
				return err
			}
		}
		for _, r := range c.rules {
			if err := e.rules.Save(tx, r); err != nil {
				return err
			}
		}
		for _, a := range c.alerts {
			if err := e.alerts.Save(tx, a); err != nil {
				return err
			}
		}
		for w := range c.watches {
			if err := e.states.saveWatch(tx, w); err != nil {
				return err
			}
		}
		for name := range c.forgotten {
			if err := e.states.deleteSymbol(tx, name); err != nil {
				return err
			}
		}
		for s := range c.symbols {
			if err := e.states.saveSymbol(tx, s); err != nil {
				return err
			}
		}
		for _, k := range c.candles {
			if err := e.states.saveCandle(tx, k); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	saved := newChanges()
	saved.follow, saved.history = c.follow, c.history
	e.changes = saved
	return nil
}

// restore brings back rules, their states and the symbols they use.
func (e *Engine) restore() error {
	symbols, err := e.states.symbols()
	if err != nil {
		return fmt.Errorf("restore symbols: %w", err)
	}
	states, err := e.states.watches()
	if err != nil {
		return fmt.Errorf("restore rule states: %w", err)
	}
	rules, err := e.rules.All()
	if err != nil {
		return fmt.Errorf("restore rules: %w", err)
	}
	// In the order they were made, so that rules which fire on the same tick keep their order.
	slices.SortStableFunc(rules, func(a, b *rule.Rule) int { return cmp.Compare(a.Number, b.Number) })
	e.restored = symbols
	for name := range symbols {
		if market.IsEval(name) { // it keeps its place in time even without rules
			e.symbolFor(name)
		}
	}
	for _, r := range rules {
		e.add(r, states[r.ID])
		e.added = max(e.added, r.Number)
	}
	e.restored = nil
	e.log.Info("restored", "rules", len(rules), "symbols", len(e.symbols))
	return nil
}

// candles gives the closed candles the engine has kept for a symbol, oldest first, with those that are not on disk yet.
func (e *Engine) candles(symbol string, interval market.Interval) []market.Candle {
	kept, err := e.states.candles(symbol, interval)
	if err != nil {
		panic(fmt.Errorf("read candles of %s: %w", symbol, err)) // the data file is broken; nothing sensible can follow
	}
	for _, k := range e.changes.candles {
		if k.symbol == symbol && k.interval == interval {
			kept = append(kept, k.candle)
		}
	}
	return kept
}
