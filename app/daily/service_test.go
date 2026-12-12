package daily

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// fired runs a backtest and gives the dates on which it fired, as days back from Friday.
func fired(t *testing.T, p *provider, body string, days int) []int {
	t.Helper()
	result, err := NewService(p.data()).Backtest(t.Context(), newRule(t, body), days)
	if err != nil {
		t.Fatal(err)
	}
	back := []int{}
	for _, f := range result.Firings {
		back = append(back, daysBack(t, f.Date))
	}
	return back
}

func daysBack(t *testing.T, day string) int {
	t.Helper()
	for back := range 100 {
		if date(back) == day {
			return back
		}
	}
	t.Fatalf("%s is not one of the candles", day)
	return 0
}

func TestBacktest(t *testing.T) {
	rsi := `{"indicator": {"name": "rsi", "interval": "1day"}}`
	cases := map[string]struct {
		closes, rsi []float64
		condition   string
		days        int
		want        []int // days back from Friday
	}{
		"a crossing needs a candle on each side": {[]float64{99, 100, 101, 101, 99, 101}, nil,
			compare(price, "crosses_above", number(100)), 5, []int{3, 0}},
		"a stretch of true is one alert": {[]float64{1, 5, 6, 7, 1, 8}, nil,
			compare(price, "gt", number(4)), 5, []int{4, 0}},
		"true since before the window is old news": {[]float64{1, 5, 6, 7}, nil,
			compare(price, "gt", number(4)), 2, []int{}},
		// The day before the window was itself a crossing. Whoever starts from one candle before the window cannot know that.
		"a crossing just before the window": {[]float64{99, 101, 102}, nil,
			`{"any": [` + compare(price, "crosses_above", number(100)) + `, ` + compare(price, "gt", number(101)) + `]}`, 1, []int{}},
		"the symbol's first candle can fire but not cross": {[]float64{101, 102}, nil,
			`{"any": [` + compare(price, "crosses_above", number(100)) + `, ` + compare(price, "gt", number(100)) + `]}`, 30, []int{1}},
		"an indicator without a value yet is false": {[]float64{1, 2, 3, 4}, []float64{0, 0, 25, 40},
			compare(rsi, "lt", number(30)), 30, []int{1}},
		"a cross of two lines": {[]float64{10, 30, 20, 40}, []float64{20, 20, 20, 20},
			compare(price, "crosses_below", rsi), 30, []int{}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := &provider{lines: map[string]map[string][]float64{"time_series": {"BTC/USD": c.closes}, "rsi": {"BTC/USD": c.rsi}}}
			if got := fired(t, p, on(`"BTC/USD"`, c.condition), c.days); !slices.Equal(got, c.want) {
				t.Errorf("fired on days back %v, want %v", got, c.want)
			}
		})
	}
}

func TestBacktestOfSeveralSymbols(t *testing.T) {
	p := &provider{lines: map[string]map[string][]float64{"time_series": {"MSFT": {1, 9, 1, 9}, "AAPL": {1, 1, 9, 9}}}}
	result, err := NewService(p.data()).Backtest(t.Context(), newRule(t, on(`"MSFT", "AAPL", "NOPE", "EVAL:A"`, compare(price, "gt", number(5)))), 30)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range result.Firings {
		got = append(got, f.Symbol+" "+f.Date)
	}
	want := []string{"MSFT " + date(2), "AAPL " + date(1), "MSFT " + date(0)}
	if !slices.Equal(got, want) || !slices.Equal(result.NoData, []string{"NOPE", "EVAL:A"}) {
		t.Errorf("got %v and no data for %v, want %v oldest first", got, result.NoData, want)
	}
	if result.Firings[0].Values["price"] != 9 {
		t.Errorf("values are %v, want the price of that candle", result.Firings[0].Values)
	}
}

func TestCompanyNumbersCountForEveryCandle(t *testing.T) {
	rising := map[string][]float64{"AAPL": {1, 2, 9}, "MSFT": {1, 2, 9}, "SPY": {1, 2, 9}}
	p := &provider{
		lines: map[string]map[string][]float64{"time_series": rising},
		facts: map[string]map[string]any{
			"earnings AAPL": {"earnings": []any{map[string]any{"surprise_prc": 6.06}, map[string]any{"surprise_prc": -1}}},
			"earnings MSFT": {"earnings": []any{map[string]any{"surprise_prc": 2}}},
		},
	}
	beat := compare(`{"field": "earnings.earnings.0.surprise_prc"}`, "gt", number(5))
	both := `{"all": [` + beat + `, ` + compare(price, "crosses_above", number(5)) + `]}`
	result, err := NewService(p.data()).Backtest(t.Context(), newRule(t, on(`"AAPL", "MSFT", "SPY"`, both)), 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Firings) != 1 || result.Firings[0].Symbol != "AAPL" {
		t.Errorf("got %v, want only AAPL: MSFT's surprise is too small, SPY has none", result.Firings)
	}

	// The API returns earnings even for some funds. The task says funds have none.
	p.kind = "ETF"
	if result, _ := NewService(p.data()).Backtest(t.Context(), newRule(t, on(`"AAPL"`, beat)), 30); len(result.Firings) != 0 {
		t.Errorf("got %v for a fund, want nothing", result.Firings)
	}
}

func TestBacktestNeverGuesses(t *testing.T) {
	p := &provider{
		lines:   map[string]map[string][]float64{"time_series": {"AAPL": {1, 2}, "MSFT": {1, 2}}},
		failing: map[string]bool{"MSFT": true},
	}
	service := NewService(p.data())
	_, err := service.Backtest(t.Context(), newRule(t, on(`"AAPL", "MSFT"`, compare(price, "gt", number(1)))), 30)
	var unknown *UnknownError
	if !errors.As(err, &unknown) || unknown.Symbol != "MSFT" {
		t.Errorf("got %v, want an error that names MSFT", err)
	}
	var invalid *rule.InvalidError
	_, err = service.Backtest(t.Context(), newRule(t, on(`"AAPL"`, compare(`{"indicator": {"name": "rsi", "interval": "5min"}}`, "gt", number(1)))), 30)
	if !errors.As(err, &invalid) || !strings.Contains(invalid.Reason, "1day") {
		t.Errorf("got %v for an intraday indicator, want a reason that says what to use", err)
	}
	_, err = service.Backtest(t.Context(), newRule(t, on(`"A","B","C","D","E"`, compare(price, "gt", number(1)))), MaxDays*20)
	if !errors.As(err, &invalid) || invalid.Path != "days" {
		t.Errorf("got %v for far too many candles, want an error about days", err)
	}
}
