package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.etcd.io/bbolt"

	"github.com/Divyakumar3123/alert-engine/app/alert"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/rule"
	"github.com/Divyakumar3123/alert-engine/platform/store"
)

var start = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

// outside stands in for the provider and remembers what the engine asked.
type outside struct {
	mu       sync.Mutex
	followed []string
	requests []HistoryRequest
}

func (o *outside) Follow(symbols []string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.followed = symbols
}

func (o *outside) LoadHistory(request HistoryRequest) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.requests = append(o.requests, request)
}

// take returns the requests since the last call.
func (o *outside) take() []HistoryRequest {
	o.mu.Lock()
	defer o.mu.Unlock()
	taken := o.requests
	o.requests = nil
	return taken
}

// bench is a running engine on a data file that can be stopped and started again.
type bench struct {
	*Engine
	t       testing.TB
	file    string
	db      *bbolt.DB
	alerts  *alert.Repository
	outside *outside
	stop    func()
}

func newBench(t testing.TB) *bench {
	t.Helper()
	b := &bench{t: t, file: filepath.Join(t.TempDir(), "alerts.db"), outside: &outside{}}
	b.start()
	t.Cleanup(func() { b.stop() })
	return b
}

func (b *bench) start() {
	b.t.Helper()
	db, err := store.Open(b.file)
	if err != nil {
		b.t.Fatal(err)
	}
	db.NoSync = true // the disk's speed is not what is tested
	rules, err := rule.NewRepository(db)
	if err != nil {
		b.t.Fatal(err)
	}
	if b.alerts, err = alert.NewRepository(db); err != nil {
		b.t.Fatal(err)
	}
	if b.Engine, err = New(db, rules, b.alerts, slog.New(slog.DiscardHandler)); err != nil {
		b.t.Fatal(err)
	}
	b.db = db
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx, b.outside) }()
	b.stop = sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			b.t.Error(err)
		}
		if err := db.Close(); err != nil {
			b.t.Error(err)
		}
	})
}

// restart continues from the data file, as after a kill: nothing is saved on the way out.
func (b *bench) restart() {
	b.t.Helper()
	b.stop()
	b.start()
}

func (b *bench) add(symbols, condition string) *rule.Rule {
	b.t.Helper()
	r, err := rule.New("trader", []byte(`{"symbols": ["`+strings.ReplaceAll(symbols, " ", `", "`)+`"], "condition": `+condition+`}`), time.Now())
	if err != nil {
		b.t.Fatal(err)
	}
	if err := b.Add(context.Background(), r); err != nil {
		b.t.Fatal(err)
	}
	return r
}

// feed sends prices one second apart, starting at a moment.
func (b *bench) feed(symbol string, at time.Time, prices ...float64) {
	b.t.Helper()
	ticks := make([]market.Tick, len(prices))
	for i, price := range prices {
		ticks[i] = market.Tick{Symbol: symbol, Price: price, Time: at.Add(time.Duration(i) * time.Second)}
	}
	if err := b.Eval(context.Background(), ticks); err != nil {
		b.t.Fatal(err)
	}
}

// live sends ticks the way the live feed does and waits until they have been checked.
func (b *bench) live(symbol string, at time.Time, prices ...float64) {
	b.t.Helper()
	for i, price := range prices {
		b.Live(market.Tick{Symbol: symbol, Price: price, Time: at.Add(time.Duration(i) * time.Second)})
	}
	b.wait()
}

func (b *bench) wait() {
	b.t.Helper()
	if err := b.send(context.Background(), time.Time{}, func() error { return nil }); err != nil {
		b.t.Fatal(err)
	}
}

// fired lists a rule's alerts as "symbol@seconds after start", in order.
func (b *bench) fired(r *rule.Rule) string {
	b.t.Helper()
	var list []string
	for _, a := range b.all() {
		if a.RuleID == r.ID {
			list = append(list, fmt.Sprintf("%s@%g", a.Symbol, a.Triggered.Sub(start).Seconds()))
		}
	}
	return strings.Join(list, " ")
}

func (b *bench) all() []savedAlert {
	b.t.Helper()
	alerts, err := readAlerts(b.alerts, "trader")
	if err != nil {
		b.t.Fatal(err)
	}
	return alerts
}

const price = `{"price": {}}`

func compare(left, op, right string) string {
	return `{"left": ` + left + `, "op": "` + op + `", "right": ` + right + `}`
}

func TestFiresOncePerStretchOfTrue(t *testing.T) {
	prices := []float64{99, 100, 101, 101, 99, 101, 100, 99}
	cases := map[string]string{ // the seconds at which the rule must fire
		compare(price, "crosses_above", `{"value": 100}`): "EVAL:A@2 EVAL:A@5",
		compare(price, "crosses_below", `{"value": 100}`): "EVAL:A@4 EVAL:A@7",
		compare(price, "gt", `{"value": 100}`):            "EVAL:A@2 EVAL:A@5",
		compare(price, "gte", `{"value": 100}`):           "EVAL:A@1 EVAL:A@5",
		compare(price, "lt", `{"value": 100}`):            "EVAL:A@0 EVAL:A@4 EVAL:A@7",
		compare(price, "lte", `{"value": 100}`):           "EVAL:A@0 EVAL:A@4 EVAL:A@6",
		compare(`{"value": 100}`, "crosses_above", price): "EVAL:A@4 EVAL:A@7",
		compare(price, "gt", `{"value": 0}`):              "EVAL:A@0",
		compare(price, "crosses_above", `{"value": 0}`):   "",
		`{"all": [` + compare(price, "gt", `{"value": 100}`) + `, ` + compare(price, "crosses_above", `{"value": 100}`) + `]}`: "EVAL:A@2 EVAL:A@5",
		// The second part keeps the whole condition true, so the crossing at 5 is not a new firing.
		`{"any": [` + compare(price, "crosses_above", `{"value": 100}`) + `, ` + compare(price, "lt", `{"value": 200}`) + `]}`: "EVAL:A@0",
	}
	b := newBench(t)
	rules := map[string]*rule.Rule{}
	for condition := range cases {
		rules[condition] = b.add("EVAL:A", condition)
	}
	b.feed("EVAL:A", start, prices...)
	for condition, want := range cases {
		if got := b.fired(rules[condition]); got != want {
			t.Errorf("%s\nfired at %q, want %q", condition, got, want)
		}
	}
}

func TestNewRuleDoesNotCrossOnItsFirstTick(t *testing.T) {
	b := newBench(t)
	b.feed("EVAL:A", start, 99)
	crossing := b.add("EVAL:A", compare(price, "crosses_above", `{"value": 100}`))
	plain := b.add("EVAL:A", compare(price, "gt", `{"value": 100}`))
	b.feed("EVAL:A", start.Add(time.Minute), 101, 99, 101)
	if got := b.fired(crossing); got != "EVAL:A@62" {
		t.Errorf("crossing fired at %q, want only the crossing it has seen", got)
	}
	if got := b.fired(plain); got != "EVAL:A@60 EVAL:A@62" {
		t.Errorf("comparison fired at %q", got)
	}
}

func TestEvalIsAllOrNothing(t *testing.T) {
	b := newBench(t)
	a, c := b.add("EVAL:A", compare(price, "gt", `{"value": 100}`)), b.add("EVAL:C", compare(price, "gt", `{"value": 100}`))
	b.feed("EVAL:C", start.Add(time.Hour), 50)

	for range 2 { // the second time after a restart
		err := b.Eval(context.Background(), []market.Tick{
			{Symbol: "EVAL:A", Price: 101, Time: start.Add(2 * time.Hour)},
			{Symbol: "EVAL:C", Price: 101, Time: start.Add(2 * time.Hour)},
			{Symbol: "EVAL:C", Price: 102, Time: start.Add(2*time.Hour - time.Millisecond)},
		})
		var order *OrderError
		if !errors.As(err, &order) || err.Error() != "ticks[2]: EVAL:C timestamp 2026-12-12T11:59:59.999Z is before the previous tick" {
			t.Fatalf("got error %v", err)
		}
		if b.fired(a)+b.fired(c) != "" {
			t.Fatal("a refused request has fired")
		}
		b.restart()
	}
	// Had the refused ticks left anything behind, these earlier ones would be out of order.
	b.feed("EVAL:A", start, 99, 101)
	b.feed("EVAL:C", start.Add(time.Hour), 101)
	if got := b.fired(a) + " " + b.fired(c); got != "EVAL:A@1 EVAL:C@3600" {
		t.Errorf("fired at %q", got)
	}
}

func TestEqualTimesAreInOrderOfArrival(t *testing.T) {
	b := newBench(t)
	r := b.add("EVAL:A", compare(price, "crosses_above", `{"value": 10}`))
	var ticks []market.Tick
	for _, p := range []float64{9, 11, 11, 9, 11} {
		ticks = append(ticks, market.Tick{Symbol: "EVAL:A", Price: p, Time: start})
	}
	if err := b.Eval(context.Background(), ticks); err != nil {
		t.Fatal(err)
	}
	if got := b.fired(r); got != "EVAL:A@0 EVAL:A@0" {
		t.Errorf("fired at %q, want two firings at the same time", got)
	}
}

func TestDeletedRuleIsGoneAndItsAlertsStay(t *testing.T) {
	b := newBench(t)
	r := b.add("EVAL:A", compare(price, "gt", `{"value": 100}`))
	other := b.add("EVAL:A", compare(price, "gt", `{"value": 102}`))
	b.feed("EVAL:A", start, 101)
	if err := b.Remove(context.Background(), "somebody else", r.ID); !errors.Is(err, rule.ErrNotFound) {
		t.Errorf("another user deleted the rule: %v", err)
	}
	if err := b.Remove(context.Background(), "trader", r.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove(context.Background(), "trader", r.ID); !errors.Is(err, rule.ErrNotFound) {
		t.Errorf("deleted twice: %v", err)
	}
	b.restart()
	b.feed("EVAL:A", start.Add(time.Minute), 99, 101, 103)
	if got := b.fired(r); got != "EVAL:A@0" {
		t.Errorf("deleted rule fired at %q", got)
	}
	if got := b.fired(other); got != "EVAL:A@62" {
		t.Errorf("the other rule fired at %q", got)
	}
}

func TestOneRuleOnSeveralSymbols(t *testing.T) {
	b := newBench(t)
	r := b.add("EVAL:A EVAL:B", compare(price, "gt", `{"value": 100}`))
	b.feed("EVAL:A", start, 101, 102)
	b.feed("EVAL:B", start, 99, 101)
	b.restart()
	b.feed("EVAL:A", start.Add(time.Minute), 103)
	b.feed("EVAL:B", start.Add(time.Minute), 99, 103)
	if got := b.fired(r); got != "EVAL:A@0 EVAL:B@1 EVAL:B@61" {
		t.Errorf("fired at %q", got)
	}
	ids := map[string]bool{}
	for _, a := range b.all() {
		if ids[a.ID] {
			t.Errorf("id %s twice", a.ID)
		}
		ids[a.ID] = true
	}
}
