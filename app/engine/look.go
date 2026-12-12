package engine

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// RuleView is a copy of one rule's watches, in the order of its symbols.
type RuleView struct {
	ID     string
	Live   bool
	States []SymbolView
	number uint64
}

// SymbolView carries the last decision, the latest live price, if any, and what the rule's operands are worth now.
// A zero PriceAt means there is no price, even if other rules trade this symbol.
type SymbolView struct {
	Symbol  string
	Values  map[string]float64
	Price   float64
	PriceAt time.Time
	Seen    bool
	Holds   bool
	Fired   uint64
	Loading bool
}

// Look takes one snapshot in the queue. Sorting the copy can happen off the tick path.
func (e *Engine) Look(ctx context.Context, user string) ([]RuleView, error) {
	rules := make([]RuleView, 0)
	err := e.send(ctx, time.Time{}, func() error {
		for _, watches := range e.watches {
			r := watches[0].rule
			if r.User != user {
				continue
			}
			view := RuleView{ID: r.ID, Live: r.Kind == rule.Live, number: r.Number, States: make([]SymbolView, len(watches))}
			for i, w := range watches {
				state := SymbolView{Symbol: w.symbol, Seen: w.state.Seen, Holds: w.state.Holds, Fired: w.state.Fired}
				now := w.latest
				if view.Live {
					s := e.symbols[w.symbol]
					state.Price, state.PriceAt = s.price, s.last
					state.Loading = s.waiting > 0 && !s.ready(w)
					now = s.now
				}
				state.Values = w.values(now)
				view.States[i] = state
			}
			rules = append(rules, view)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rules, func(a, b RuleView) int { return cmp.Compare(a.number, b.number) })
	return rules, nil
}

// RuleCount counts active rules across users, regardless of how many symbols each watches.
func (e *Engine) RuleCount(ctx context.Context) (int, error) {
	var count int
	err := e.send(ctx, time.Time{}, func() error {
		count = len(e.watches)
		return nil
	})
	return count, err
}
