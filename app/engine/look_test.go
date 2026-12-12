package engine

import (
	"context"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// Use the real queue. A read of these watches must never need a database or a market.
func runLookEngine(t *testing.T, symbols map[string]*symbol, watches ...*watch) *Engine {
	t.Helper()
	e := &Engine{
		queue: make(chan command, 8), stopped: make(chan struct{}),
		now: time.Now, changes: newChanges(), symbols: symbols, watches: make(map[string][]*watch),
	}
	for _, w := range watches {
		e.watches[w.rule.ID] = append(e.watches[w.rule.ID], w)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx, nil) }()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
	return e
}

func TestLookCopiesLastDecision(t *testing.T) {
	at := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)
	w := &watch{rule: &rule.Rule{ID: "r1", User: "one", Kind: rule.Live}, symbol: "AAPL"}
	w.state.Step(true)
	w.state.Step(false)
	w.state.Step(true)
	e := runLookEngine(t, map[string]*symbol{"AAPL": {price: 123, last: at}}, w)
	views, err := e.Look(t.Context(), "one")
	if err != nil || len(views) != 1 || len(views[0].States) != 1 {
		t.Fatalf("Look = %+v, %v", views, err)
	}
	want := SymbolView{Symbol: "AAPL", Price: 123, PriceAt: at, Seen: true, Holds: true, Fired: 2}
	if got := views[0].States[0]; got != want {
		t.Fatalf("got %+v for latch %+v, want %+v", got, w.state.Latch, want)
	}
	views[0].States[0] = SymbolView{}
	again, err := e.Look(t.Context(), "one")
	if err != nil || again[0].States[0] != want {
		t.Fatalf("editing a snapshot affected the next read: %+v, %v", again, err)
	}
	if e.Speed().Count != 0 {
		t.Fatal("reading a snapshot recorded tick latency")
	}
}

func TestLookScopesRulesAndHistory(t *testing.T) {
	first := &rule.Rule{ID: "price", Kind: rule.Live, User: "one", Number: 1}
	second := &rule.Rule{ID: "study", Kind: rule.Live, User: "one", Number: 2}
	daily := &rule.Rule{ID: "daily", Kind: rule.Daily, User: "one", Number: 3}
	other := &rule.Rule{ID: "other", Kind: rule.Live, User: "two", Number: 4}
	at := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)
	priced := &watch{rule: first, symbol: "MSFT", reads: []read{{place: 0}}}
	priced.state.Step(false)
	symbols := map[string]*symbol{
		"AAPL": {},
		"MSFT": {price: 42, last: at, waiting: 1, sources: []*source{{}, {uses: []usedStudy{{study: &study{}}}}}},
	}
	e := runLookEngine(t, symbols,
		&watch{rule: daily, symbol: "MSFT"}, &watch{rule: other, symbol: "AAPL"},
		&watch{rule: second, symbol: "MSFT", reads: []read{{place: 1}}},
		priced, &watch{rule: first, symbol: "AAPL"})

	got, err := e.Look(t.Context(), "one")
	if err != nil || len(got) != 3 || got[0].ID != first.ID || got[1].ID != second.ID || got[2].ID != daily.ID {
		t.Fatalf("user one's rules in creation order = %+v, %v", got, err)
	}
	want := SymbolView{Symbol: "MSFT", Seen: true, Price: 42, PriceAt: at}
	if !got[0].Live || len(got[0].States) != 2 || got[0].States[0] != want || got[0].States[1] != (SymbolView{Symbol: "AAPL"}) {
		t.Fatalf("price rule = %+v", got[0])
	}
	if got[1].States[0] != (SymbolView{Symbol: "MSFT", Price: 42, PriceAt: at, Loading: true}) {
		t.Fatalf("indicator rule = %+v", got[1])
	}
	if got[2].Live || got[2].States[0] != (SymbolView{Symbol: "MSFT"}) {
		t.Fatalf("daily rule borrowed live state: %+v", got[2])
	}
	if empty, err := e.Look(t.Context(), "new"); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("new user's rules = %#v, %v", empty, err)
	}
	if count, err := e.RuleCount(t.Context()); err != nil || count != 4 {
		t.Fatalf("RuleCount = %d, %v, want 4", count, err)
	}
}

func TestLookUsesQueue(t *testing.T) {
	e := &Engine{stopped: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.Look(ctx, "one"); err != context.Canceled {
		t.Fatalf("canceled Look = %v", err)
	}
	close(e.stopped)
	if _, err := e.Look(t.Context(), "one"); err != ErrStopped {
		t.Fatalf("stopped Look = %v", err)
	}
	if _, err := e.RuleCount(t.Context()); err != ErrStopped {
		t.Fatalf("stopped RuleCount = %v", err)
	}
}
