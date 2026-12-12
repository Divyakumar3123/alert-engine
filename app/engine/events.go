package engine

import (
	"context"
	"slices"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// Event is something that happened to a symbol once, such as a piece of news. Its id tells it from every other: two can have
// the same time.
type Event struct {
	ID       string
	Headline string
	Moment   // when it happened, and what the rule's operands are worth with it
}

const (
	// knownEvents is how many ids a rule remembers for each symbol, several times what a provider lists at once.
	knownEvents = 50
	// lateEvent is how long before a rule was made an event may have happened and still be new to it: providers publish some
	// of them late. Anything older is an old one that came back into the list because another was taken out.
	lateEvent = 24 * time.Hour
)

// Happened checks a daily rule once for each event it has not been told about, by symbol and oldest first. The first list of a
// symbol only says where the rule begins. The ids are saved together with the alerts, so no event fires twice, also after a
// kill.
func (e *Engine) Happened(ctx context.Context, ruleID string, events map[string][]Event) error {
	return e.send(ctx, time.Time{}, func() error {
		watches := e.watches[ruleID]
		if len(watches) == 0 {
			return rule.ErrNotFound
		}
		for _, w := range watches {
			if list, told := events[w.symbol]; told {
				e.happened(w, list)
			}
		}
		return nil
	})
}

func (e *Engine) happened(w *watch, events []Event) {
	first := w.state.Known == nil
	known := append([]string{}, w.state.Known...)
	for _, event := range events {
		if slices.Contains(known, event.ID) {
			continue
		}
		known = append(known, event.ID)
		if first || event.At.Before(w.rule.Created.Add(-lateEvent)) {
			continue
		}
		candles := w.state.Latch
		if e.advance(w, event.Before, event.Now, event.At, time.Time{}) {
			e.changes.alerts[len(e.changes.alerts)-1].Headline = event.Headline
		}
		// An event lasts only a moment. Afterwards the rule is again where its candles left it.
		w.state.Seen, w.state.Holds = candles.Seen, candles.Holds
	}
	if first || len(known) > len(w.state.Known) {
		w.state.Known = known[max(0, len(known)-knownEvents):]
		e.changes.watches[w] = true
	}
}
