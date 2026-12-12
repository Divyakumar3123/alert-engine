package engine

import (
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

// The live feed names only the minute a price belongs to. One for an earlier minute corrects that minute's close.
func TestLatePriceIsACorrection(t *testing.T) {
	b := newBench(t)
	falls := b.add("AAPL", compare(price, "crosses_below", `{"value":100}`))
	average := b.add("AAPL", compare(indicatorOperand("sma", "1min"), "gt", `{"value":50}`))
	b.History(takeHistory(t, b, "1min"), minuteHistory(10, 20, 120))
	next := start.Add(time.Minute)
	b.live("AAPL", next, 130) // the minute of start has closed at 120, the average is 50
	b.live("AAPL", start, 90, 150)
	if got := b.fired(falls) + b.fired(average); got != "" {
		t.Fatalf("a correction was taken for a price: fired at %q", got)
	}
	b.live("AAPL", next.Add(time.Second), 135)
	checkOneIndicator(t, b, average.ID, "AAPL", 61, 60) // (10 + 20 + 150) / 3
	b.live("AAPL", next.Add(2*time.Second), 99)
	if got := b.fired(falls); got != "AAPL@62" {
		t.Errorf("the price rule fired at %q, want second 62", got)
	}
}

func TestCorrectedAverageDoesNotCrossOnTheNextTick(t *testing.T) {
	for _, test := range []string{"same minute", "after restart"} {
		t.Run(test, func(t *testing.T) {
			b := newBench(t)
			r := b.add("AAPL", compare(indicatorOperand("sma", "1min"), "crosses_above", `{"value":100}`))
			b.History(takeHistory(t, b, "1min"), minuteHistory(90, 90, 90, 90))
			b.live("AAPL", start, 90)
			b.live("AAPL", start.Add(-time.Minute), 130) // the corrected average is now above 100
			if test == "after restart" {
				b.restart()
				b.History(takeHistory(t, b, "1min"), minuteHistory(90, 90, 130, 90))
			}
			b.live("AAPL", start.Add(time.Second), 90)
			if got := b.fired(r); got != "" {
				t.Fatalf("a correction created a crossing at %q", got)
			}
		})
	}
}

func TestCorrectionOfALongerCandleCountsOnlyForItsLastMinute(t *testing.T) {
	b := newBench(t)
	r := b.add("AAPL", compare(indicatorOperand("sma", "5min"), "gt", `{"value":35}`))
	b.History(takeHistory(t, b, "5min"), []market.Candle{
		market.NewCandle(start.Add(-10*time.Minute), 10),
		market.NewCandle(start.Add(-5*time.Minute), 20),
		market.NewCandle(start, 50),
	})
	b.live("AAPL", start.Add(4*time.Minute), 70)
	b.live("AAPL", start.Add(5*time.Minute), 200) // closes at 70: the average is 33.3
	b.live("AAPL", start.Add(3*time.Minute), 999) // not the candle's last minute
	b.live("AAPL", start.Add(301*time.Second), 201)
	if got := b.fired(r); got != "" {
		t.Fatalf("fired at %q although the close is still 70", got)
	}
	b.live("AAPL", start.Add(4*time.Minute), 90)
	b.live("AAPL", start.Add(302*time.Second), 202)
	checkOneIndicator(t, b, r.ID, "AAPL", 302, 40) // (10 + 20 + 90) / 3
}

func TestLiveAlertIsTriggeredWhenThePriceArrives(t *testing.T) {
	b := newBench(t)
	b.add("AAPL", compare(price, "gt", `{"value":100}`))
	arrived := start.Add(34*time.Second + 567*time.Millisecond)
	b.Live(market.Tick{Symbol: "AAPL", Price: 101, Time: start, Arrived: arrived})
	b.wait()
	alerts := b.all()
	if len(alerts) != 1 || !alerts[0].Triggered.Equal(arrived) {
		t.Errorf("got %+v, want one alert triggered at %s", alerts, arrived)
	}
}
