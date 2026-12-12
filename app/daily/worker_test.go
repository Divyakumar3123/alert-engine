package daily

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// recorder notes what the worker tells the engine.
type recorder struct {
	mu      sync.Mutex
	newest  map[string]string // by rule and symbol
	deleted map[string]bool
}

func (r *recorder) Advance(_ context.Context, ruleID string, moments map[string][]engine.Moment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.deleted[ruleID] {
		return rule.ErrNotFound
	}
	if r.newest == nil {
		r.newest = make(map[string]string)
	}
	for symbol, list := range moments {
		if len(list) > 0 {
			r.newest[ruleID+" "+symbol] = list[len(list)-1].At.Format(time.DateOnly)
		}
	}
	return nil
}

func newWorker(p *provider, rules ...*rule.Rule) (*Worker, *recorder) {
	e := &recorder{}
	return NewWorker(p.data(), e, rules, slog.New(slog.DiscardHandler)), e
}

func TestHundredsOfRulesShareWhatIsRead(t *testing.T) {
	const symbols, rules, each = 3000, 400, 100
	p := &provider{lines: map[string]map[string][]float64{"time_series": {}, "rsi": {}}}
	names := make([]string, symbols)
	for i := range names {
		names[i] = fmt.Sprintf("S%d", i)
		p.lines["time_series"][names[i]] = []float64{1, 2, 3}
		p.lines["rsi"][names[i]] = []float64{40, 50, 60}
	}
	low := compare(`{"indicator": {"name": "rsi", "interval": "1day"}}`, "lt", number(30))
	many := make([]*rule.Rule, rules)
	for i := range many {
		list := make([]string, each)
		for k := range list {
			list[k] = fmt.Sprintf("%q", names[(i*37+k)%symbols])
		}
		many[i] = newRule(t, on(strings.Join(list, ","), low))
	}
	w, e := newWorker(p, many...)
	w.check(t.Context(), w.dueRules())
	if len(e.newest) != rules*each {
		t.Errorf("%d pairs of rule and symbol were checked, want %d", len(e.newest), rules*each)
	}
	for key, newest := range e.newest {
		if newest != date(0) {
			t.Fatalf("%s was checked up to %s, want Friday's candle", key, newest)
		}
	}
	for key, times := range p.asked {
		if times != 1 {
			t.Fatalf("%s was read %d times, want once for all rules", key, times)
		}
	}
	if len(p.asked) != 2*symbols {
		t.Errorf("%d series were read, want the price and the indicator of each symbol", len(p.asked))
	}
	if due := w.dueRules(); len(due) != 0 {
		t.Errorf("%d rules are due again before the next close", len(due))
	}
}

func TestRulesWaitForTheNextCloseAndRetryFailures(t *testing.T) {
	fine := newRule(t, on(`"BTC/USD"`, compare(`{"field": "statistics.a.b"}`, "gt", number(0))))
	broken := newRule(t, on(`"ETH/USD"`, compare(`{"field": "statistics.a.b"}`, "gt", number(0))))
	gone := newRule(t, on(`"BTC/USD"`, compare(`{"field": "statistics.a.b"}`, "lt", number(0))))
	live := newRule(t, on(`"BTC/USD"`, compare(price, "gt", number(0))))
	p := &provider{
		lines:   map[string]map[string][]float64{"time_series": {"BTC/USD": {1, 2}, "ETH/USD": {1, 2}}},
		failing: map[string]bool{"ETH/USD": true},
	}
	w, e := newWorker(p, fine, broken, gone)
	e.deleted = map[string]bool{gone.ID: true}
	w.Add(live) // none of the worker's business
	w.check(t.Context(), w.dueRules())

	if due := w.dueRules(); len(due) != 1 || due[0].ID != broken.ID {
		t.Errorf("%d rules are due, want only the one whose data could not be read", len(due))
	}
	w.data.now = func() time.Time { return time.Date(2026, 12, 13, 0, 0, 1, 0, time.UTC) }
	if due := w.dueRules(); len(due) != 2 {
		t.Errorf("%d rules are due after the next close, want 2: the deleted one is forgotten", len(due))
	}
}

func TestCompanyNumbersAreReadOncePerDay(t *testing.T) {
	p := &provider{
		lines: map[string]map[string][]float64{"time_series": {"AAPL": {1, 2}}},
		facts: map[string]map[string]any{"statistics AAPL": {"statistics": map[string]any{"pe": 38}}},
	}
	d := p.data()
	read := func() {
		var all sync.WaitGroup
		for range 50 { // at the same time
			all.Go(func() {
				if got := d.window(30).Facts(t.Context(), "statistics", []string{"AAPL"})["AAPL"]; got.Err != nil || len(got.Reply) == 0 {
					t.Errorf("got %+v", got)
				}
			})
		}
		all.Wait()
	}
	read()
	if p.objects != 1 {
		t.Errorf("50 readers at once made %d calls, want 1", p.objects)
	}
	d.now = func() time.Time { return saturday.Add(21 * time.Hour) }
	d.Sweep()
	if len(d.facts) != 0 || len(d.series) != 0 {
		t.Errorf("%d replies and %d series are kept although they are old", len(d.facts), len(d.series))
	}
	read()
	if p.objects != 2 {
		t.Errorf("%d calls after 21 hours, want 2: numbers must never be older than a day", p.objects)
	}
}

func TestLatestValuesForChecksBetweenCandles(t *testing.T) {
	p := &provider{
		lines:   map[string]map[string][]float64{"time_series": {"AAPL": {98, 99, 101}, "MSFT": {1, 2}}},
		failing: map[string]bool{"MSFT": true},
	}
	newsAbove := `{"all": [` + compare(`{"news": {}}`, "gt", number(0)) + `, ` + compare(price, "gt", number(100)) + `]}`
	operands, err := rule.DailyOperands(newRule(t, on(`"AAPL"`, newsAbove)).Tree)
	if err != nil {
		t.Fatal(err)
	}
	got := p.data().Latest(t.Context(), operands, []string{"AAPL", "MSFT", "NONE"})
	want := map[string]engine.Moment{
		"AAPL": {Before: rule.Frame{rule.Known(0), rule.Known(99)}, Now: rule.Frame{rule.Known(0), rule.Known(101)}},
		"NONE": {Now: rule.Frame{{}, {}}}, // no candles, but news can still come
	}
	if !reflect.DeepEqual(got, want) { // MSFT cannot be read now
		t.Errorf("got %+v, want %+v", got, want)
	}
}
