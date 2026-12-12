package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

// runningAverage gives a bench with a rule on the average of three minutes, whose latest candle was closed by ticks, at 90.
func runningAverage(t *testing.T, op string) (*bench, string) {
	t.Helper()
	b := newBench(t)
	r := b.add("AAPL", compare(indicatorOperand("sma", "1min"), op, `{"value":100}`))
	b.History(takeHistory(t, b, "1min"), minuteHistory(90, 90, 90, 90))
	b.live("AAPL", start, 90)
	b.live("AAPL", start.Add(time.Minute), 90)
	return b, r.ID
}

// The live feed leaves out prices: here the minute of start really closed at 150, as the provider's history shows.
func TestNewRuleOnARunningIndicatorBeginsWithTheProvidersCandles(t *testing.T) {
	b, old := runningAverage(t, "crosses_above")
	above := compare(indicatorOperand("sma", "1min"), "gt", `{"value":100}`)
	r := b.add("AAPL", above)
	request := takeHistory(t, b, "1min")
	b.live("AAPL", start.Add(61*time.Second), 90)
	if got := b.fired(r); got != "" {
		t.Fatalf("the new rule did not wait for history, fired at %q", got)
	}
	b.History(request, minuteHistory(90, 90, 150))
	b.live("AAPL", start.Add(62*time.Second), 90)
	checkOneIndicator(t, b, r.ID, "AAPL", 62, 110)

	later := b.add("AAPL", above)
	b.wait()
	if requests := b.outside.take(); len(requests) != 0 {
		t.Errorf("asked again without a new candle: %+v", requests)
	}
	b.live("AAPL", start.Add(63*time.Second), 90)
	checkOneIndicator(t, b, later.ID, "AAPL", 63, 110)
	for _, a := range b.all() {
		if a.RuleID == old {
			t.Errorf("reading history made the older rule cross: %+v", a)
		}
	}
}

func TestOlderRuleGoesOnWhileHistoryIsReadAgain(t *testing.T) {
	b, old := runningAverage(t, "gt")
	b.add("AAPL", compare(indicatorOperand("sma", "1min"), "gt", `{"value":500}`))
	request := takeHistory(t, b, "1min")
	b.live("AAPL", start.Add(119*time.Second), 180) // closes next, with the average still right for the older rule
	b.live("AAPL", start.Add(2*time.Minute), 90)    // (90 + 90 + 180) / 3
	checkOneIndicator(t, b, old, "AAPL", 120, 120)
	b.History(request, minuteHistory(90, 90, 90)) // read before that minute ended
	b.live("AAPL", start.Add(121*time.Second), 90)
	checkOneIndicator(t, b, old, "AAPL", 120, 120) // still true, so no second alert
}

func TestHistoryThatLagsBehindLeavesNoGap(t *testing.T) {
	b, _ := runningAverage(t, "gt")
	b.live("AAPL", start.Add(time.Minute), 120) // minutes close at 90, 120 and 150
	b.live("AAPL", start.Add(2*time.Minute), 150)
	b.live("AAPL", start.Add(3*time.Minute), 180)
	r := b.add("AAPL", compare(indicatorOperand("sma", "1min"), "gt", `{"value":80}`))
	b.History(takeHistory(t, b, "1min"), minuteHistory(90, 90, 90)) // ends with the minute of start
	b.live("AAPL", start.Add(181*time.Second), 180)
	checkOneIndicator(t, b, r.ID, "AAPL", 181, 120)
}

func TestShortHistoryTakesNothingAway(t *testing.T) {
	b, _ := runningAverage(t, "gt")
	r := b.add("AAPL", compare(indicatorOperand("sma", "1min"), "gt", `{"value":80}`))
	b.History(takeHistory(t, b, "1min"), minuteHistory(120)) // only the minute of start
	b.live("AAPL", start.Add(61*time.Second), 90)
	checkOneIndicator(t, b, r.ID, "AAPL", 61, 100) // (90 + 90 + 120) / 3
}

func TestEmptyHistoryKeepsARunningIndicator(t *testing.T) {
	b, _ := runningAverage(t, "gt")
	r := b.add("AAPL", compare(indicatorOperand("sma", "1min"), "gt", `{"value":80}`))
	b.History(takeHistory(t, b, "1min"), nil)
	b.live("AAPL", start.Add(61*time.Second), 90)
	checkOneIndicator(t, b, r.ID, "AAPL", 61, 90)
}

func TestOurOwnCandlesServeWhereTheProviderHasNone(t *testing.T) {
	b := newBench(t)
	b.add("AAPL", compare(indicatorOperand("sma", "1min"), "gt", `{"value":0}`))
	b.History(takeHistory(t, b, "1min"), nil)
	for i, p := range []float64{90, 100, 110, 120} {
		b.live("AAPL", start.Add(time.Duration(i)*time.Minute), p)
	}
	later := b.add("AAPL", compare(indicatorOperand("ema", "1min"), "gt", `{"value":0}`))
	b.History(takeHistory(t, b, "1min"), nil)
	b.live("AAPL", start.Add(181*time.Second), 120)
	checkOneIndicator(t, b, later.ID, "AAPL", 181, 100) // (90 + 100 + 110) / 3
}

func TestEvalSymbolsNeverAskForHistory(t *testing.T) {
	b := newBench(t)
	for i := range 4 {
		b.add("EVAL:A", compare(indicatorOperand("sma", "1min"), "gt", `{"value":100}`))
		b.feed("EVAL:A", start.Add(time.Duration(i)*time.Minute), 90)
	}
	b.wait()
	if requests := b.outside.take(); len(requests) != 0 {
		t.Errorf("asked for history of an eval symbol: %+v", requests)
	}
}

func TestProviderNeedsAMomentToCompleteACandle(t *testing.T) {
	for _, test := range []struct {
		interval market.Interval
		asked    time.Duration // after the candle's start
		want     bool
	}{
		{"1min", 59 * time.Second, false},
		{"1min", time.Minute, true}, // a minute is shown only when it is complete
		{"5min", 5 * time.Minute, false},
		{"5min", 6 * time.Minute, true},
		{"1h", time.Hour, false},
		{"1h", 61 * time.Minute, true},
	} {
		s := &series{interval: test.interval, asked: start.Add(test.asked)}
		if got := s.final(market.NewCandle(start, 1)); got != test.want {
			t.Errorf("%s candle asked for %s after its start: final = %t, want %t", test.interval, test.asked, got, test.want)
		}
	}
}

// The provider shows the last minute of an hour half a minute late. Until then the close is our own, so a rule made a minute later
// reads it again, and one made at once does not.
func TestOurOwnCloseIsReadAgainAMinuteLater(t *testing.T) {
	for _, interval := range []market.Interval{"5min", "1h"} {
		t.Run(string(interval), func(t *testing.T) {
			b := newBench(t)
			add := func() string {
				return b.add("AAPL", compare(indicatorOperand("sma", string(interval)), "gt", `{"value":0}`)).ID
			}
			until := func(end time.Time, prices ...float64) []market.Candle { // closed candles, the last of which ends at end
				candles := make([]market.Candle, len(prices))
				for i, p := range prices {
					candles[i] = market.NewCandle(end.Add(time.Duration(i-len(prices))*interval.Length()), p)
				}
				return candles
			}
			add()
			b.History(takeHistory(t, b, interval), until(start.Add(-interval.Length()), 90, 90, 90))
			b.live("AAPL", start.Add(-time.Minute), 90)
			b.live("AAPL", start, 90) // closes the candle that ends at start, at 90
			add()
			b.History(takeHistory(t, b, interval), until(start, 90, 90, 90, 80)) // still without its last minute
			add()
			b.wait()
			if requests := b.outside.take(); len(requests) != 0 {
				t.Errorf("asked twice in the same minute: %+v", requests)
			}
			b.live("AAPL", start.Add(time.Minute), 90)
			later := add()
			b.History(takeHistory(t, b, interval), until(start, 90, 90, 90, 150))
			b.live("AAPL", start.Add(61*time.Second), 90)
			checkOneIndicator(t, b, later, "AAPL", 61, 110)
		})
	}
}

func TestNewIndicatorsShareTheHistoryOnItsWay(t *testing.T) {
	b := newBench(t)
	average := func(period int) string {
		return compare(fmt.Sprintf(`{"indicator":{"name":"sma","interval":"1min","time_period":%d}}`, period), "gt", `{"value":0}`)
	}
	first := b.add("AAPL", average(1))
	request := takeHistory(t, b, "1min")
	for period := 2; period < leastHistory; period++ {
		b.add("AAPL", average(period))
	}
	b.wait()
	if requests := b.outside.take(); len(requests) != 0 {
		t.Fatalf("%d more requests while a long enough one was on its way", len(requests))
	}
	b.add("AAPL", average(leastHistory))
	longer := takeHistory(t, b, "1min")
	if longer.Candles <= leastHistory {
		t.Errorf("asked for %d candles, which is too short for an average of %d closed ones", longer.Candles, leastHistory)
	}
	b.History(request, minuteHistory(90, 90)) // no longer wanted: the new one brings more
	b.History(longer, minuteHistory(95, 95))
	b.live("AAPL", start, 95)
	checkOneIndicator(t, b, first.ID, "AAPL", 0, 95)
}

func TestNewRuleSeesACrossingRightAfterItsWait(t *testing.T) {
	b, old := runningAverage(t, "crosses_above")
	b.add("AAPL", compare(indicatorOperand("sma", "1min"), "gt", `{"value":500}`))
	request := takeHistory(t, b, "1min")
	joined := b.add("AAPL", compare(indicatorOperand("sma", "1min"), "crosses_above", `{"value":100}`))
	b.live("AAPL", start.Add(119*time.Second), 180) // the average is still 90, and both rules are there
	b.History(request, minuteHistory(90, 90, 90))
	b.live("AAPL", start.Add(2*time.Minute), 90) // (90 + 90 + 180) / 3
	checkOneIndicator(t, b, old, "AAPL", 120, 120)
	checkOneIndicator(t, b, joined.ID, "AAPL", 120, 120)
}
