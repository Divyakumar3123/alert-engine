package daily

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// saturday is when these tests take place: every market has closed its candle of Friday, 2026-12-11.
var saturday = time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)

// provider is a Twelve Data that knows only what a test gives it.
type provider struct {
	lines   map[string]map[string][]float64 // values by "time_series" and symbol, oldest first; the last one is Friday's
	zone    string
	kind    string
	funds   map[string]bool
	facts   map[string]map[string]any // replies by "earnings AAPL"
	failing map[string]bool           // symbols

	mu      sync.Mutex
	asked   map[string]int // how often a series or a company endpoint was read, by "rsi AAPL"
	objects int            // calls for company numbers
}

func (p *provider) count(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.asked == nil {
		p.asked = make(map[string]int)
	}
	p.asked[key]++
}

func (p *provider) Series(_ context.Context, endpoint string, query url.Values, symbols []string) map[string]twelvedata.Series {
	rows, _ := strconv.Atoi(query.Get("outputsize"))
	line := endpoint
	if endpoint == "time_series" {
		line = "close"
	}
	found := make(map[string]twelvedata.Series)
	for _, symbol := range symbols {
		p.count(endpoint + " " + symbol)
		values, known := p.lines[endpoint][symbol]
		if p.failing[symbol] {
			found[symbol] = twelvedata.Series{Err: fmt.Errorf("provider is down")}
			continue
		}
		if !known {
			found[symbol] = twelvedata.Series{Err: twelvedata.ErrNoData}
			continue
		}
		reply := twelvedata.Series{Type: p.kind, Timezone: p.zone}
		if p.funds[symbol] {
			reply.Type = "ETF"
		}
		for i := range min(rows, len(values)) {
			reply.Rows = append(reply.Rows, twelvedata.Row{Time: date(i), Values: map[string]float64{line: values[len(values)-1-i]}})
		}
		found[symbol] = reply
	}
	return found
}

func (p *provider) Object(_ context.Context, endpoint string, query url.Values) (map[string]any, error) {
	symbol := query.Get("symbol")
	p.count(endpoint + " " + symbol)
	p.mu.Lock()
	p.objects++
	p.mu.Unlock()
	if p.failing[symbol] {
		return nil, fmt.Errorf("provider is down")
	}
	if reply, ok := p.facts[endpoint+" "+symbol]; ok {
		return reply, nil
	}
	return nil, twelvedata.ErrNoData
}

// date is a candle's date, counted back from Friday.
func date(back int) string { return saturday.AddDate(0, 0, -1-back).Format(time.DateOnly) }

func (p *provider) data() *Data {
	d := NewData(p)
	d.now = func() time.Time { return saturday }
	return d
}

func TestMixedEarningsSkipFundsAndReturnStocks(t *testing.T) {
	closes := make(map[string][]float64)
	p := &provider{
		lines: map[string]map[string][]float64{"time_series": closes},
		kind:  "Common Stock",
		funds: make(map[string]bool),
		facts: make(map[string]map[string]any),
	}
	var symbols []string
	for i := range 500 {
		stock, fund := fmt.Sprintf("STOCK%d", i), fmt.Sprintf("ETF%d", i)
		symbols = append(symbols, stock, fund)
		p.funds[fund] = true
	}
	for _, symbol := range symbols {
		closes[symbol] = []float64{100}
		p.facts["earnings "+symbol] = map[string]any{"surprise_prc": 1}
	}
	got := p.data().window(31).Facts(t.Context(), "earnings", symbols)
	for _, symbol := range symbols {
		f, ok := got[symbol]
		wantReply := !p.funds[symbol]
		if !ok || f.Err != nil || (len(f.Reply) > 0) != wantReply {
			t.Fatalf("wrong earnings for %s: %+v", symbol, f)
		}
	}
	if p.objects != 500 {
		t.Fatalf("got %d earnings calls, want 500 stocks only", p.objects)
	}
}

func newRule(t *testing.T, body string) *rule.Rule {
	t.Helper()
	r, err := rule.New("trader", []byte(body), saturday)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const price = `{"price": {}}`

func compare(left, op, right string) string {
	return fmt.Sprintf(`{"left": %s, "op": %q, "right": %s}`, left, op, right)
}

func number(v float64) string { return fmt.Sprintf(`{"value": %g}`, v) }

func on(symbols, condition string) string {
	return fmt.Sprintf(`{"symbols": [%s], "condition": %s}`, symbols, condition)
}
