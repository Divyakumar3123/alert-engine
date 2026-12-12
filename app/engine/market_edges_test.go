package engine

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

func TestAllPriceSourcesCloseTogetherAcrossMidnight(t *testing.T) {
	b := newBench(t)
	midnight := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	want := map[string]float64{}
	for _, interval := range []string{"1min", "5min", "1h"} {
		for source, value := range map[string]float64{"open": 100, "high": 140, "low": 70, "close": 104} {
			left := fmt.Sprintf(`{"indicator":{"name":"sma","time_period":1,"interval":%q,"series_type":%q}}`, interval, source)
			r := b.add("EVAL:NIGHT", compare(left, "gt", `{"value":0}`))
			want[r.ID] = value
		}
	}
	for i, p := range []float64{100, 140, 70, 104} {
		at := midnight.Add(time.Duration(i-4) * time.Nanosecond)
		b.feed("EVAL:NIGHT", at, p)
		if i == 2 {
			b.restart()
		}
	}
	if got := b.all(); len(got) != 0 {
		t.Fatalf("open candle fired: %+v", got)
	}
	b.feed("EVAL:NIGHT", midnight, 900)
	for _, a := range b.all() {
		value, exists := want[a.RuleID]
		if !exists || !a.Triggered.Equal(midnight) || len(a.Values) != 1 {
			t.Fatalf("wrong close: %+v", a)
		}
		for key, got := range a.Values {
			if got != value {
				t.Errorf("%s = %g, want %g", key, got, value)
			}
		}
		delete(want, a.RuleID)
	}
	if len(want) != 0 {
		t.Fatalf("missing closes: %v", want)
	}
	b.wait()
	if requests := b.outside.take(); len(requests) != 0 {
		t.Fatalf("eval requested history: %+v", requests)
	}
}

func TestIndicatorCrossIsAPulseEvenBehindAPriceGate(t *testing.T) {
	b := newBench(t)
	const one = `{"indicator":{"name":"sma","time_period":1,"interval":"1min"}}`
	const two = `{"indicator":{"name":"sma","time_period":2,"interval":"1min"}}`
	cross := compare(one, "crosses_above", two)
	gate := compare(price, "gte", `{"value":120}`)
	bare := b.add("EVAL:P", cross)
	gated := b.add("EVAL:P", `{"all":[`+gate+","+cross+`]}`)
	either := b.add("EVAL:P", `{"any":[`+gate+","+cross+`]}`)
	b.feed("EVAL:P", start, 100)
	b.feed("EVAL:P", start.Add(time.Minute), 100)
	b.feed("EVAL:P", start.Add(2*time.Minute), 110) // first pair is equal
	b.feed("EVAL:P", start.Add(3*time.Minute), 90)  // 110 crosses 105, gate shut
	b.restart()
	b.feed("EVAL:P", start.Add(181*time.Second), 120, 90) // gate opens one tick too late
	b.feed("EVAL:P", start.Add(4*time.Minute), 110)
	b.feed("EVAL:P", start.Add(5*time.Minute), 120, 120) // 110 crosses 100, gate open
	if got := b.fired(bare); got != "EVAL:P@180 EVAL:P@300" {
		t.Errorf("cross: %s", got)
	}
	if got := b.fired(gated); got != "EVAL:P@300" {
		t.Errorf("delayed or missing crossing: %s", got)
	}
	if got := b.fired(either); got != "EVAL:P@180 EVAL:P@300" {
		t.Errorf("branch handoff refired the group: %s", got)
	}
}

func TestRejectedBatchCannotCloseCandlesOrWarmAnIndicator(t *testing.T) {
	b := newBench(t)
	average := b.add("EVAL:X", compare(indicatorOperand("sma", "1min"), "gt", `{"value":0}`))
	b.feed("EVAL:X", start, 10)
	b.feed("EVAL:Y", start.Add(time.Hour), 50)
	bad := []market.Tick{
		{Symbol: "EVAL:X", Time: start.Add(time.Minute), Price: 999},
		{Symbol: "EVAL:X", Time: start.Add(2 * time.Minute), Price: 999},
		{Symbol: "EVAL:X", Time: start.Add(3 * time.Minute), Price: 999},
		{Symbol: "EVAL:Y", Time: start.Add(time.Hour - time.Nanosecond), Price: 51},
	}
	if err := b.Eval(t.Context(), bad); err == nil {
		t.Fatal("accepted a stale final tick")
	}
	b.restart()
	b.feed("EVAL:X", start.Add(time.Minute), 20)
	b.feed("EVAL:X", start.Add(2*time.Minute), 30)
	b.feed("EVAL:X", start.Add(3*time.Minute), 900)
	checkOneIndicator(t, b, average.ID, "EVAL:X", 180, 20)
}

func TestLiveAndEvalGiveTheSameIndicatorDecisions(t *testing.T) {
	b := newBench(t)
	for _, line := range indicatorLines {
		left := indicatorOperand(line, "1min")
		right := `{"value":100}`
		switch line {
		case "rsi", "lower_band":
			right = `{"value":50}`
		case "macd", "macd_signal", "macd_hist", "roc":
			right = `{"value":0}`
		}
		b.add("AAPL EVAL:TWIN", compare(left, "gt", right))
	}
	b.wait()
	requests := b.outside.take()
	if len(requests) == 0 {
		t.Fatal("no live history requested")
	}
	for _, r := range requests {
		if r.Symbol != "AAPL" {
			t.Fatalf("external request for %s", r.Symbol)
		}
		b.History(r, nil)
	}
	for i, p := range []float64{95, 96, 109, 99, 117, 80, 100, 114, 130, 70, 69, 112, 142, 80, 91, 130, 110, 120, 100, 85, 135} {
		at := start.Add(time.Duration(i) * time.Minute)
		b.Live(market.Tick{Symbol: "AAPL", Time: at, Price: p, Arrived: at.Add(time.Second)})
		b.feed("EVAL:TWIN", at.Add(time.Second), p)
	}
	type decision struct {
		rule  string
		at    time.Time
		value float64
	}
	var live, eval []decision
	distinct := map[string]bool{}
	for _, a := range b.all() {
		if len(a.Values) != 1 {
			t.Fatalf("missing value: %+v", a)
		}
		distinct[a.RuleID] = true
		for _, v := range a.Values {
			d := decision{a.RuleID, a.Triggered, v}
			if a.Symbol == "AAPL" {
				live = append(live, d)
			} else {
				eval = append(eval, d)
			}
		}
	}
	if len(distinct) != len(indicatorLines) || !slices.Equal(live, eval) {
		t.Fatalf("live=%+v eval=%+v", live, eval)
	}
}
