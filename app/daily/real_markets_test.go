package daily

import (
	"context"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
)

// The provider normally returns newest first. Each instrument may use a
// different exchange calendar, and indicator rows may be missing entirely.
type datedReplies map[string]twelvedata.Series

func (d datedReplies) Object(context.Context, string, url.Values) (map[string]any, error) {
	return nil, twelvedata.ErrNoData
}

func (d datedReplies) Series(_ context.Context, endpoint string, _ url.Values, symbols []string) map[string]twelvedata.Series {
	out := map[string]twelvedata.Series{}
	for _, symbol := range symbols {
		reply, ok := d[endpoint+" "+symbol]
		if !ok {
			reply.Err = twelvedata.ErrNoData
		}
		out[symbol] = reply
	}
	return out
}

func dailyRow(date, line string, n float64) twelvedata.Row {
	return twelvedata.Row{Time: date, Values: map[string]float64{line: n}}
}

func TestUSCloseAndCryptoMidnightHaveSeparateWindows(t *testing.T) {
	// Monday after US daylight saving begins. The exchange closes at
	// 20:15 UTC under our policy, while crypto has another 3h45 to go.
	data := NewData(datedReplies{
		"time_series AAPL": {Timezone: "America/New_York", Rows: []twelvedata.Row{
			dailyRow("2026-03-09", "close", 104), dailyRow("2026-03-06", "close", 100), dailyRow("2026-03-05", "close", 99),
		}},
		"time_series BTC/USD": {Rows: []twelvedata.Row{
			dailyRow("2026-03-09", "close", 70), dailyRow("2026-03-08", "close", 110),
			dailyRow("2026-03-07", "close", 99), dailyRow("2026-03-06", "close", 80),
		}},
	})
	closeAt := time.Date(2026, 3, 9, 20, 15, 0, 0, time.UTC)
	now := closeAt.Add(-time.Nanosecond)
	data.now = func() time.Time { return now }
	service := NewService(data)
	r := newRule(t, on(`"AAPL","BTC/USD","aapl"`, compare(price, "crosses_above", number(100))))
	check := func(want ...string) {
		t.Helper()
		got, err := service.Backtest(t.Context(), r, 1)
		if err != nil {
			t.Fatal(err)
		}
		var actual []string
		for _, a := range got.Firings {
			actual = append(actual, a.Symbol+" "+a.Date)
		}
		if !slices.Equal(actual, want) {
			t.Fatalf("at %s got %v, want %v", now, actual, want)
		}
	}
	check("BTC/USD 2026-03-08")
	now = closeAt
	check("BTC/USD 2026-03-08", "AAPL 2026-03-09")
	now = time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	check("AAPL 2026-03-09")
}

func TestMissingIndicatorRowBreaksACrossing(t *testing.T) {
	var prices, average twelvedata.Series
	for back, n := range []float64{95, 100, 102, 95, 0, 105} {
		prices.Rows = append(prices.Rows, dailyRow(date(back), "close", 100))
		if back != 4 {
			average.Rows = append(average.Rows, dailyRow(date(back), "sma", n))
		}
	}
	data := NewData(datedReplies{"time_series A": prices, "sma A": average})
	data.now = func() time.Time { return saturday }
	for op, want := range map[string][]int{"gt": {3, 0}, "crosses_above": {0}, "crosses_below": {2}} {
		condition := compare(price, op, `{"indicator":{"name":"sma","interval":"1day"}}`)
		result, err := NewService(data).Backtest(t.Context(), newRule(t, on(`"A"`, condition)), 30)
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		for _, a := range result.Firings {
			got = append(got, daysBack(t, a.Date))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s fired %v days back, want %v", op, got, want)
		}
	}
}

func TestReportSnapshotsDistinguishMissingZeroAndLoss(t *testing.T) {
	p := &provider{
		lines: map[string]map[string][]float64{"time_series": {"A": {9, 11, 9, 11}}},
		facts: map[string]map[string]any{
			"earnings A": {"earnings": []any{
				map[string]any{"eps_actual": "0", "eps_estimate": nil},
				map[string]any{"eps_actual": "-2.50", "eps_estimate": 3},
			}},
		},
	}
	service := NewService(p.data())
	field := func(path string) string { return `{"field":"earnings.earnings.` + path + `"}` }
	current, prior := field("0.eps_actual"), field("1.eps_actual")
	missing := field("0.eps_estimate")
	signal := compare(price, "crosses_above", number(10))
	check := func(condition string, want ...int) {
		t.Helper()
		result, err := service.Backtest(t.Context(), newRule(t, on(`"A"`, condition)), 30)
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		for _, a := range result.Firings {
			got = append(got, daysBack(t, a.Date))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s gave %v, want %v", condition, got, want)
		}
	}
	check(`{"all":[`+compare(current, "gte", number(0))+","+compare(prior, "lt", current)+","+signal+"]}", 2, 0)
	check(compare(current, "crosses_above", prior))
	check(`{"any":[`+compare(missing, "gt", number(0))+","+signal+"]}", 2, 0)
	for _, op := range []string{"gt", "gte", "lt", "lte", "crosses_above", "crosses_below"} {
		check(compare(missing, op, number(0)))
		check(compare(price, op, field("2.eps_actual")))
		check(compare(field("1.missing"), op, price))
	}
	if p.objects != 1 {
		t.Errorf("one snapshot should serve all paths and dates, got %d calls", p.objects)
	}
}
