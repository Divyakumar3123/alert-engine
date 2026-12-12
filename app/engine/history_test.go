package engine

import (
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

// For a rule comparing a single indicator with a constant, the only value is the indicator.
func checkOneIndicator(t *testing.T, b *bench, id, symbol string, seconds int, want float64) {
	t.Helper()
	count := 0
	at := start.Add(time.Duration(seconds) * time.Second)
	for _, a := range b.all() {
		if a.RuleID != id {
			continue
		}
		count++
		if a.Symbol != symbol || !a.Triggered.Equal(at) || len(a.Values) != 1 {
			t.Fatalf("want one %s value at %s, got %+v", symbol, at, a)
		}
		for key, got := range a.Values {
			if got != want {
				t.Errorf("%s %s at %s = %g, want %g", symbol, key, at, got, want)
			}
		}
	}
	if count != 1 {
		t.Errorf("rule %s gave %d alerts, want one for %s at %s", id, count, symbol, at)
	}
}

func takeHistory(t *testing.T, b *bench, interval market.Interval) HistoryRequest {
	t.Helper()
	// Requests go out after the batch has replied. Wait for the next batch.
	b.wait()
	requests := b.outside.take()
	if len(requests) != 1 || requests[0].Symbol != "AAPL" || requests[0].Interval != interval || requests[0].Candles < 4 {
		t.Fatalf("want one AAPL %s request for three closes and an open candle, got %+v", interval, requests)
	}
	return requests[0]
}

// The final row is the candle that began at start.
func minuteHistory(prices ...float64) []market.Candle {
	candles := make([]market.Candle, len(prices))
	for i, p := range prices {
		candles[i] = market.NewCandle(start.Add(time.Duration(i+1-len(prices))*time.Minute), p)
	}
	return candles
}

func TestOnlyRulesUsingHistoryWait(t *testing.T) {
	b := newBench(t)
	high := compare(price, "gt", `{"value":100}`)
	plain := b.add("AAPL", high)
	// Even though the price branch is already true, the whole rule must wait.
	trend := compare(indicatorOperand("sma", "1min"), "gt", `{"value":100}`)
	mixed := b.add("AAPL", `{"any":[`+high+","+trend+`]}`)
	req := takeHistory(t, b, "1min")
	b.live("AAPL", start, 110, 90, 105)
	if got := b.fired(plain); got != "AAPL@0 AAPL@2" {
		t.Errorf("price rule fired at %q, want seconds 0 and 2", got)
	}
	b.History(req, minuteHistory(10, 20, 30, 105))
	b.wait()
	if got := b.fired(mixed); got != "" {
		t.Fatalf("indicator rule fired before its first tick with history: %q", got)
	}
	b.live("AAPL", start.Add(3*time.Second), 110)
	if got := b.fired(mixed); got != "AAPL@3" {
		t.Errorf("indicator rule fired at %q, want second 3", got)
	}
}

func TestLiveTicksContinueOpenHistoryCandle(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prices []float64
		want   float64
	}{
		{"no further ticks", nil, 40},          // (10 + 20 + 90) / 3
		{"later close", []float64{40, 60}, 30}, // (10 + 20 + 60) / 3
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBench(t)
			r := b.add("AAPL", compare(indicatorOperand("sma", "1min"), "gt", `{"value":0}`))
			b.History(takeHistory(t, b, "1min"), minuteHistory(10, 20, 90))
			b.live("AAPL", start.Add(10*time.Second), tc.prices...)
			b.live("AAPL", start.Add(time.Minute), 200)
			checkOneIndicator(t, b, r.ID, "AAPL", 60, tc.want)
		})
	}
}

func TestLiveCloseWinsWhileHistoryIsInFlight(t *testing.T) {
	b := newBench(t)
	r := b.add("AAPL", compare(indicatorOperand("sma", "1min"), "gt", `{"value":0}`))
	req := takeHistory(t, b, "1min")
	b.live("AAPL", start.Add(58*time.Second), 40, 60, 200)
	b.History(req, minuteHistory(10, 20, 90)) // the provider saw 90 before the close of 60
	b.live("AAPL", start.Add(61*time.Second), 210)
	checkOneIndicator(t, b, r.ID, "AAPL", 61, 30)
}

func TestHistoryDelayedAcrossTwoCloses(t *testing.T) {
	b := newBench(t)
	r := b.add("AAPL", compare(indicatorOperand("sma", "1min"), "gt", `{"value":0}`))
	req := takeHistory(t, b, "1min")
	b.live("AAPL", start.Add(59*time.Second), 60, 70)
	b.live("AAPL", start.Add(2*time.Minute), 200)
	b.History(req, minuteHistory(10, 20, 90))
	b.live("AAPL", start.Add(121*time.Second), 210)
	// The first live close replaces the partial 90. The second follows it.
	checkOneIndicator(t, b, r.ID, "AAPL", 121, 50) // (20 + 60 + 70) / 3
}

func TestReconnectRejectsStaleHistoryAndKeepsLatch(t *testing.T) {
	b := newBench(t)
	r := b.add("AAPL", compare(price, "gt", indicatorOperand("sma", "1min")))
	old := takeHistory(t, b, "1min")
	b.Reconnected()
	b.wait()
	current := takeHistory(t, b, "1min")
	if current.Number == old.Number {
		t.Fatal("reconnect reused the original history request")
	}
	b.History(old, minuteHistory(1, 2, 3, 4))
	b.live("AAPL", start, 25) // the stale answer would let this fire
	b.History(current, minuteHistory(10, 20, 30, 25))
	b.live("AAPL", start.Add(time.Second), 25)
	if got := b.fired(r); got != "AAPL@1" {
		t.Fatalf("after stale then current history, fired at %q, want second 1", got)
	}

	b.Reconnected()
	b.wait()
	next := takeHistory(t, b, "1min")
	b.live("AAPL", start.Add(2*time.Second), 5) // while waiting, this must not reset the latch
	b.History(next, minuteHistory(20, 30, 40, 5))
	b.live("AAPL", start.Add(3*time.Second), 35, 25, 35) // only 25 resets it against the new SMA of 30
	if got := b.fired(r); got != "AAPL@1 AAPL@5" {
		t.Errorf("after reconnect, fired at %q, want only seconds 1 and 5", got)
	}
}

func TestCrossingFiresOnFirstTickAfterHistoryReturns(t *testing.T) {
	b := newBench(t)
	cross := compare(price, "crosses_above", `{"value":100}`)
	positive := compare(indicatorOperand("sma", "1min"), "gt", `{"value":0}`)
	r := b.add("AAPL", `{"all":[`+cross+","+positive+`]}`)
	b.History(takeHistory(t, b, "1min"), minuteHistory(90, 90, 90, 90))
	b.live("AAPL", start, 99)
	b.Reconnected()
	b.wait()
	req := takeHistory(t, b, "1min")
	b.live("AAPL", start.Add(time.Second), 101, 102)
	b.History(req, minuteHistory(90, 90, 90, 102))
	b.live("AAPL", start.Add(3*time.Second), 103, 104)
	if got := b.fired(r); got != "AAPL@3" || b.all()[0].Values["price"] != 103 {
		t.Fatalf("want one alert at 103 after the wait, got %+v", b.all())
	}
}

func TestReplacementSeriesIgnoresDroppedSeriesHistory(t *testing.T) {
	b := newBench(t)
	old := b.add("AAPL", compare(indicatorOperand("sma", "1min"), "gt", `{"value":80}`))
	stale := takeHistory(t, b, "1min")
	if err := b.Remove(t.Context(), "trader", old.ID); err != nil {
		t.Fatal(err)
	}
	long := `{"indicator":{"name":"sma","interval":"1min","time_period":400}}`
	r := b.add("AAPL", compare(long, "gt", `{"value":80}`))
	current := takeHistory(t, b, "1min")
	prices := make([]float64, 1000)
	for i := range prices {
		prices[i] = 90
	}
	b.History(stale, minuteHistory(prices[:300]...))
	b.History(current, minuteHistory(prices...))
	b.live("AAPL", start, 90)
	checkOneIndicator(t, b, r.ID, "AAPL", 0, 90)
}

func TestUSStockHourlyCandlesStartAtHalfPast(t *testing.T) {
	b := newBench(t)
	r := b.add("AAPL", compare(indicatorOperand("sma", "1h"), "gt", `{"value":0}`))
	req := takeHistory(t, b, "1h")
	b.History(req, []market.Candle{
		market.NewCandle(start.Add(-150*time.Minute), 10),
		market.NewCandle(start.Add(-90*time.Minute), 20),
		market.NewCandle(start.Add(-30*time.Minute), 30),
	})
	b.live("AAPL", start.Add(-time.Second), 40, 60) // on the hour the 09:30 candle stays open
	b.live("AAPL", start.Add(30*time.Minute-time.Second), 90, 200)
	checkOneIndicator(t, b, r.ID, "AAPL", 1800, 40)
}
