// Package news shares press release polls across rules and delivers changes to the engine.
package news

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// Values gives the other operands their values on the latest closed candle.
type Values interface {
	Latest(ctx context.Context, operands []rule.DailyOperand, symbols []string) map[string]engine.Moment
}

// Engine remembers which releases each rule has already seen, including across restarts.
type Engine interface {
	Happened(ctx context.Context, ruleID string, events map[string][]engine.Event) error
}

type subscription struct {
	id       string
	symbols  []string
	operands []rule.DailyOperand
	place    int
	sent     map[string][]release
}

// Worker polls each symbol once for all its readers. Only Run touches the polls and delivery history.
type Worker struct {
	provider Provider
	values   Values
	engine   Engine
	log      *slog.Logger
	now      func() time.Time
	polls    map[string]*poll
	expires  []time.Time

	mu    sync.Mutex
	added []*subscription
	wake  chan struct{}
}

// NewWorker starts with the rules restored from disk.
func NewWorker(provider Provider, values Values, engine Engine, saved []*rule.Rule, log *slog.Logger) *Worker {
	if log == nil {
		log = slog.Default()
	}
	w := &Worker{
		provider: provider, values: values, engine: engine, log: log, now: time.Now,
		polls: make(map[string]*poll), wake: make(chan struct{}, 1),
	}
	for _, r := range saved {
		w.Add(r)
	}
	return w
}

// Add queues a news rule without waiting for a poll or an engine write.
func (w *Worker) Add(r *rule.Rule) {
	if r.Kind != rule.Daily {
		return
	}
	operands, err := rule.DailyOperands(r.Tree)
	if err != nil {
		return
	}
	place := rule.InOrder(operands)(rule.News{})
	if place < 0 {
		return
	}
	sub := &subscription{id: r.ID, symbols: r.Symbols, operands: operands, place: place, sent: make(map[string][]release)}
	w.mu.Lock()
	w.added = append(w.added, sub)
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run checks for new rules and due polls until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	sweep := time.NewTicker(5 * time.Minute)
	defer sweep.Stop()
	for ctx.Err() == nil {
		w.check(ctx)
		select {
		case <-tick.C:
		case <-w.wake:
		case <-sweep.C:
			w.sweep(ctx)
		case <-ctx.Done():
			return
		}
	}
}

func (w *Worker) check(ctx context.Context) {
	w.accept()
	changes := make(map[*subscription]map[string][]release)
	for _, result := range w.readDue(ctx) {
		if ctx.Err() != nil {
			return
		}
		if result.err != nil {
			w.log.Warn("press releases unavailable, retrying next poll", "symbol", result.symbol, "error", result.err)
			continue
		}
		for _, sub := range result.rules {
			if last, sent := sub.sent[result.symbol]; sent && slices.Equal(last, result.list) {
				continue
			}
			if changes[sub] == nil {
				changes[sub] = make(map[string][]release)
			}
			changes[sub][result.symbol] = result.list
		}
	}
	for sub, lists := range changes {
		if ctx.Err() != nil {
			return
		}
		w.deliver(ctx, sub, lists)
	}
}

func (w *Worker) deliver(ctx context.Context, sub *subscription, lists map[string][]release) {
	symbols := slices.Sorted(maps.Keys(lists))
	latest := w.values.Latest(ctx, sub.operands, symbols)
	events := make(map[string][]engine.Event)
	for symbol, list := range lists {
		moment, ok := latest[symbol]
		if !ok {
			continue // leave this symbol pending even if the list stays the same
		}
		moment.Now = slices.Clone(moment.Now)
		moment.Now[sub.place] = rule.Known(1)
		events[symbol] = make([]engine.Event, len(list))
		for i, item := range list {
			moment.At = item.at
			events[symbol][i] = engine.Event{ID: item.id, Headline: item.title, Moment: moment}
		}
	}
	if len(events) == 0 {
		return
	}
	switch err := w.engine.Happened(ctx, sub.id, events); {
	case errors.Is(err, rule.ErrNotFound):
		w.drop(sub)
	case err != nil:
		w.log.Warn("news not delivered, retrying next poll", "rule", sub.id, "error", err)
	default:
		for symbol := range events {
			sub.sent[symbol] = lists[symbol]
		}
	}
}

// A quiet symbol might never change. A nil map checks for deletion without giving any symbol a baseline.
func (w *Worker) sweep(ctx context.Context) {
	checked := make(map[string]bool)
	for _, p := range w.polls {
		for id, sub := range p.rules {
			if ctx.Err() != nil {
				return
			}
			if checked[id] {
				continue
			}
			checked[id] = true
			if errors.Is(w.engine.Happened(ctx, id, nil), rule.ErrNotFound) {
				w.drop(sub)
			}
		}
	}
}
