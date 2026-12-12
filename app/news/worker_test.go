package news

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

const newsCondition = `{"left":{"news":{}},"op":"gt","right":{"value":0}}`
const fieldCondition = `{"left":{"field":"earnings.earnings.0.surprise_prc"},"op":"gt","right":{"value":0}}`

func makeRule(t *testing.T, id, condition string, symbols ...string) *rule.Rule {
	t.Helper()
	r, err := rule.New("user", []byte(`{"symbols":["AAPL"],"condition":`+condition+`}`), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r.ID, r.Symbols = id, symbols
	return r
}

type provider struct {
	t     *testing.T
	mu    sync.Mutex
	calls []string
	rows  []any
	err   error
}

func (p *provider) Object(_ context.Context, endpoint string, q url.Values) (map[string]any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if endpoint != "press_releases" || q.Get("outputsize") != "10" || len(q["symbol"]) != 1 {
		p.t.Errorf("unexpected request %s %v", endpoint, q)
	}
	p.calls = append(p.calls, q.Get("symbol"))
	return map[string]any{"press_releases": p.rows}, p.err
}

func item(id string, hour int) any {
	return map[string]any{"id": id, "title": "Release " + id, "datetime": fmt.Sprintf("2026-12-12T%02d:20:00Z", hour)}
}

type values struct{ missing string }

func (v *values) Latest(_ context.Context, operands []rule.DailyOperand, symbols []string) map[string]engine.Moment {
	out := make(map[string]engine.Moment)
	for _, symbol := range symbols {
		if symbol != v.missing {
			before, now := make(rule.Frame, len(operands)), make(rule.Frame, len(operands))
			before[0], now[0] = rule.Known(5), rule.Known(6)
			out[symbol] = engine.Moment{Before: before, Now: now}
		}
	}
	return out
}

type recorder struct {
	calls map[string][]map[string][]engine.Event
	fail  map[string]error
}

func (r *recorder) Happened(_ context.Context, id string, events map[string][]engine.Event) error {
	r.calls[id] = append(r.calls[id], events)
	return r.fail[id]
}

type fixture struct {
	*Worker
	source *provider
	daily  *values
	sink   *recorder
	at     time.Time
}

func start(t *testing.T, saved ...*rule.Rule) *fixture {
	t.Helper()
	f := &fixture{
		source: &provider{t: t, rows: []any{}}, daily: &values{},
		sink: &recorder{calls: make(map[string][]map[string][]engine.Event), fail: make(map[string]error)},
		at:   time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC),
	}
	f.Worker = NewWorker(f.source, f.daily, f.sink, saved, slog.New(slog.DiscardHandler))
	f.now = func() time.Time { return f.at }
	return f
}

func (f *fixture) after(t *testing.T, d time.Duration) {
	f.at = f.at.Add(d)
	f.check(t.Context())
}

func TestSharedPollAndNewRelease(t *testing.T) {
	mixed := `{"all":[` + fieldCondition + "," + newsCondition + "]}"
	f := start(t, makeRule(t, "first", newsCondition, "AAPL"), makeRule(t, "plain", fieldCondition, "TSLA"))
	f.Add(makeRule(t, "second", mixed, "AAPL"))
	f.source.rows = []any{item("b", 10), item("a", 9)}
	f.after(t, 0)
	f.after(t, time.Minute)
	f.source.rows = append([]any{item("c", 10)}, f.source.rows...)
	f.after(t, time.Minute)
	f.after(t, time.Minute)
	if !slices.Equal(f.source.calls, []string{"AAPL", "AAPL", "AAPL", "AAPL"}) || len(f.sink.calls) != 2 {
		t.Fatalf("polls %v, deliveries %v", f.source.calls, f.sink.calls)
	}
	for _, id := range []string{"first", "second"} {
		calls := f.sink.calls[id]
		if len(calls) != 2 {
			t.Fatalf("%s received %d lists, want first and changed only", id, len(calls))
		}
		first, next := calls[0]["AAPL"], calls[1]["AAPL"]
		if len(first) != 2 || first[0].ID != "a" || first[1].ID != "b" || len(next) != 3 || next[2].ID != "c" {
			t.Fatalf("%s received %v then %v", id, first, next)
		}
		c := next[2]
		if c.Headline != "Release c" || !c.At.Equal(time.Date(2026, 12, 12, 10, 20, 0, 0, time.UTC)) {
			t.Fatalf("wrong release details %+v", c)
		}
		if id == "second" && (!slices.Equal(c.Now, rule.Frame{rule.Known(6), rule.Known(1)}) || c.Before[0] != rule.Known(5)) {
			t.Fatalf("wrong frames %+v", c.Moment)
		}
	}
}

func TestFirstReadFailureDoesNotSetBaseline(t *testing.T) {
	f := start(t, makeRule(t, "r", newsCondition, "AAPL"))
	f.source.err = errors.New("offline")
	f.after(t, 0)
	f.source.err = nil
	f.source.rows = []any{item("a", 9), map[string]any{"id": "b", "datetime": "bad", "title": "bad"}}
	f.after(t, time.Minute)
	if len(f.sink.calls) != 0 {
		t.Fatalf("bad reads delivered %v", f.sink.calls)
	}
	f.source.rows = []any{item("a", 9)}
	f.after(t, time.Minute)
	if calls := f.sink.calls["r"]; len(calls) != 1 || len(calls[0]["AAPL"]) != 1 {
		t.Fatalf("retry delivered %v", calls)
	}
}

func TestNoDataGivesEmptyBaseline(t *testing.T) {
	f := start(t, makeRule(t, "r", newsCondition, "BTC/USD"))
	f.source.err = fmt.Errorf("missing: %w", twelvedata.ErrNoData)
	f.after(t, 0)
	f.source.err = nil
	f.after(t, time.Minute)
	calls := f.sink.calls["r"]
	if len(calls) != 1 {
		t.Fatalf("got %d calls for an empty list", len(calls))
	}
	if list, ok := calls[0]["BTC/USD"]; !ok || len(list) != 0 {
		t.Fatalf("expected empty baseline, got %v", calls)
	}
}
