package news

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/rule"
)

func symbols(count int) []string {
	names := make([]string, count)
	for i := range names {
		names[i] = fmt.Sprintf("S%03d", i)
	}
	return names
}

func TestMinuteLimitAndFairness(t *testing.T) {
	names := symbols(250)
	f := start(t, makeRule(t, "r", newsCondition, names...))
	seen := make(map[string]bool)
	for minute := range 3 {
		before := len(f.source.calls)
		for range 60 {
			f.after(t, time.Second)
		}
		calls := f.source.calls[before:]
		if len(calls) != 100 {
			t.Fatalf("minute %d made %d calls", minute, len(calls))
		}
		for _, symbol := range calls {
			if minute < 2 && seen[symbol] {
				t.Fatalf("%s repeated while at least 100 others waited", symbol)
			}
			seen[symbol] = true
		}
	}
	for _, symbol := range names {
		if !seen[symbol] {
			t.Errorf("%s never got a turn", symbol)
		}
	}
}

func TestNewRuleGoesFirstWithinRollingLimit(t *testing.T) {
	f := start(t, makeRule(t, "many", newsCondition, symbols(250)...))
	f.source.err = errors.New("offline")
	f.after(t, 0)
	f.Add(makeRule(t, "new", newsCondition, "Z"))
	f.source.err = nil
	f.after(t, time.Minute-time.Nanosecond)
	if len(f.source.calls) != 100 || len(f.sink.calls) != 0 {
		t.Fatalf("failed calls did not count toward the limit: %d calls", len(f.source.calls))
	}
	f.after(t, time.Nanosecond)
	if len(f.source.calls) != 200 || !slices.Contains(f.source.calls[100:], "Z") {
		t.Fatal("new symbol missed the next available round")
	}
}

func TestNewReaderOfSharedSymbolGetsItsOwnBaseline(t *testing.T) {
	f := start(t, makeRule(t, "first", newsCondition, "AAPL"))
	f.source.rows = []any{item("a", 9)}
	f.after(t, 0)
	f.Add(makeRule(t, "later", newsCondition, "AAPL"))
	f.after(t, time.Second)
	if len(f.sink.calls["first"]) != 1 || len(f.sink.calls["later"]) != 1 {
		t.Fatalf("wrong baseline deliveries %v", f.sink.calls)
	}
}

func TestRetryOnlyUndeliveredSymbols(t *testing.T) {
	f := start(t, makeRule(t, "r", newsCondition, "A", "B"))
	f.daily.missing = "B"
	f.after(t, 0)
	f.daily.missing = ""
	f.sink.fail["r"] = errors.New("write failed")
	f.after(t, time.Minute)
	delete(f.sink.fail, "r")
	f.after(t, time.Minute)
	f.after(t, time.Minute)
	calls := f.sink.calls["r"]
	if len(calls) != 3 {
		t.Fatalf("got %d deliveries, want A then two attempts for B", len(calls))
	}
	for i, symbol := range []string{"A", "B", "B"} {
		if _, ok := calls[i][symbol]; !ok || len(calls[i]) != 1 {
			t.Fatalf("delivery %d: %v, want %s alone", i, calls[i], symbol)
		}
	}
}

func TestDeletedRuleReleasesOnlyItsOwnSymbols(t *testing.T) {
	f := start(t, makeRule(t, "both", newsCondition, "A", "B"), makeRule(t, "one", newsCondition, "A"))
	f.after(t, 0)
	f.sink.fail["both"] = fmt.Errorf("deleted: %w", rule.ErrNotFound)
	f.source.rows = []any{item("a", 10)}
	f.after(t, time.Minute)
	if len(f.polls) != 1 || f.polls["A"] == nil || len(f.polls["A"].rules) != 1 {
		t.Fatalf("incorrect remaining polls %v", f.polls)
	}
	f.after(t, time.Minute)
	if len(f.source.calls) != 5 || f.source.calls[4] != "A" {
		t.Fatalf("polls after deletion %v", f.source.calls)
	}
	f.sink.fail["one"] = rule.ErrNotFound
	f.sweep(t.Context())
	if last := f.sink.calls["one"]; last[len(last)-1] != nil {
		t.Fatal("deletion check sent an event list")
	}
	f.after(t, time.Minute)
	if len(f.polls) != 0 || len(f.source.calls) != 5 {
		t.Fatal("still polling a quiet symbol after its last rule was deleted")
	}
}

type waitingProvider struct {
	started chan string
	resume  chan struct{}
}

func (p waitingProvider) Object(ctx context.Context, _ string, q url.Values) (map[string]any, error) {
	p.started <- q.Get("symbol")
	select {
	case <-p.resume:
		return map[string]any{"press_releases": []any{}}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestRunAcceptsRulesDuringLimitedParallelReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, makeRule(t, "first", newsCondition, symbols(12)...))
		p := waitingProvider{started: make(chan string, 20), resume: make(chan struct{})}
		f.provider = p
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go f.Run(ctx)
		synctest.Wait()
		if n := len(p.started); n != sideBySide || n < 2 {
			t.Fatalf("got %d simultaneous reads", n)
		}
		f.Add(makeRule(t, "during", newsCondition, "B"))
		close(p.resume)
		synctest.Wait()
		if len(p.started) != 13 || len(f.sink.calls["during"]) != 1 {
			t.Fatalf("got %d reads and deliveries %v", len(p.started), f.sink.calls)
		}
	})
}
