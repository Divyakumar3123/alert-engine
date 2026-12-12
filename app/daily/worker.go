package daily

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

// Engine takes the candles of daily rules. It skips those it has seen, so nothing fires twice.
type Engine interface {
	Advance(ctx context.Context, ruleID string, moments map[string][]engine.Moment) error
}

// Worker checks every daily rule when it is new and after each close of its symbols.
type Worker struct {
	data   *Data
	engine Engine
	log    *slog.Logger
	wake   chan struct{}

	mu    sync.Mutex
	rules map[string]*rule.Rule // daily ones, by id
	due   map[string]time.Time  // when a rule must be checked next; a new one now
}

// NewWorker makes the worker with the rules that were saved.
func NewWorker(data *Data, engine Engine, saved []*rule.Rule, log *slog.Logger) *Worker {
	w := &Worker{
		data: data, engine: engine, log: log, wake: make(chan struct{}, 1),
		rules: make(map[string]*rule.Rule), due: make(map[string]time.Time),
	}
	for _, r := range saved {
		w.Add(r)
	}
	return w
}

// Add takes a new rule and checks it soon. It returns at once. Live rules are not its business.
func (w *Worker) Add(r *rule.Rule) {
	if r.Kind != rule.Daily {
		return
	}
	w.mu.Lock()
	w.rules[r.ID] = r
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default: // it will wake up anyway
	}
}

// Run checks what is due, every minute and when a rule is new, until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	minute := time.NewTicker(time.Minute)
	defer minute.Stop()
	for {
		w.check(ctx, w.dueRules())
		w.data.Sweep()
		select {
		case <-minute.C:
		case <-w.wake:
		case <-ctx.Done():
			return
		}
	}
}

func (w *Worker) dueRules() []*rule.Rule {
	now := w.data.now()
	w.mu.Lock()
	defer w.mu.Unlock()
	var due []*rule.Rule
	for id, r := range w.rules {
		if !now.Before(w.due[id]) {
			due = append(due, r)
		}
	}
	return due
}

// catchUp is how many candles a rule is given: those it has missed while the engine was down are among them.
const catchUp = 30

// check gives each rule its new candles.
func (w *Worker) check(ctx context.Context, rules []*rule.Rule) {
	w.load(ctx, rules)
	sideBySide := make(chan struct{}, 16) // the engine saves what comes together in one go
	var all sync.WaitGroup
	for _, r := range rules {
		sideBySide <- struct{}{}
		all.Go(func() {
			defer func() { <-sideBySide }()
			w.advance(ctx, r)
		})
	}
	all.Wait()
}

// load reads everything the rules need before the first one is checked: the candles and then each operand once, for all symbols of
// all rules, so that the calls to the provider are full.
func (w *Worker) load(ctx context.Context, rules []*rule.Rule) {
	everything := make(map[string]bool)
	operands := make(map[string]rule.DailyOperand)
	symbols := make(map[string]map[string]bool) // by operand
	for _, r := range rules {
		reads, err := rule.DailyOperands(r.Tree)
		if err != nil {
			continue // advance reports it
		}
		for _, symbol := range r.Symbols {
			everything[symbol] = true
		}
		for _, operand := range reads {
			key := operand.Key()
			if operands[key] == nil {
				operands[key], symbols[key] = operand, make(map[string]bool)
			}
			for _, symbol := range r.Symbols {
				symbols[key][symbol] = true
			}
		}
	}
	data := w.data.window(catchUp + 1)
	data.candles(ctx, slices.Sorted(maps.Keys(everything)))
	var all sync.WaitGroup
	for key, operand := range operands {
		all.Go(func() { operand.Load(ctx, data, slices.Sorted(maps.Keys(symbols[key]))) })
	}
	all.Wait()
}

func (w *Worker) advance(ctx context.Context, r *rule.Rule) {
	operands, err := rule.DailyOperands(r.Tree)
	if err != nil {
		w.log.Error("daily rule cannot be checked", "rule", r.ID, "error", err)
		w.drop(r.ID)
		return
	}
	next := w.data.now().Add(24 * time.Hour)
	moments := make(map[string][]engine.Moment, len(r.Symbols))
	for symbol, h := range w.data.steps(ctx, operands, r.Symbols, catchUp) {
		if h.err != nil {
			w.log.Warn("daily data not read, trying again in a minute", "rule", r.ID, "symbol", symbol, "error", h.err)
			next = w.data.now()
			continue
		}
		if h.until.Before(next) {
			next = h.until
		}
		for _, step := range h.steps {
			at, err := time.Parse(time.DateOnly, step.date)
			if err != nil { // cannot be: calendar.closed has read it
				continue
			}
			moments[symbol] = append(moments[symbol], engine.Moment{At: at, Before: step.before, Now: step.now})
		}
	}
	switch err := w.engine.Advance(ctx, r.ID, moments); {
	case errors.Is(err, rule.ErrNotFound):
		w.drop(r.ID) // deleted in the meantime
	case err != nil:
		w.log.Warn("daily rule not checked, trying again in a minute", "rule", r.ID, "error", err)
	default:
		w.mu.Lock()
		defer w.mu.Unlock()
		w.due[r.ID] = next
	}
}

func (w *Worker) drop(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.rules, id)
	delete(w.due, id)
}
