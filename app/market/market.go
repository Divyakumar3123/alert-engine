// Package market holds the words every other package shares: a tick, a candle and an interval.
package market

import (
	"fmt"
	"strings"
	"time"
)

// EvalPrefix marks symbols whose ticks come only from POST /eval/ticks. They are never followed on the live feed and
// have no history at the provider.
const EvalPrefix = "EVAL:"

// IsEval tells whether a symbol gets its ticks only from POST /eval/ticks.
func IsEval(symbol string) bool { return strings.HasPrefix(symbol, EvalPrefix) }

// Tick is one price of one symbol.
type Tick struct {
	Symbol  string
	Price   float64
	Time    time.Time // as its source gave it, which decides its candle: the exact moment in eval ticks, only the minute on the live feed
	Arrived time.Time // when the live feed brought it; zero for eval ticks
}

// Moment is when the price came to be. The live feed does not say it, so there it is the moment of arrival.
func (t Tick) Moment() time.Time {
	if t.Arrived.IsZero() {
		return t.Time
	}
	return t.Arrived
}

// Candle is the price movement of one interval.
type Candle struct {
	Start time.Time `json:"start"`
	Open  float64   `json:"open"`
	High  float64   `json:"high"`
	Low   float64   `json:"low"`
	Close float64   `json:"close"`
}

// NewCandle starts a candle with its first price.
func NewCandle(start time.Time, price float64) Candle {
	return Candle{Start: start, Open: price, High: price, Low: price, Close: price}
}

// Add puts a later price into the candle.
func (c *Candle) Add(price float64) {
	c.High = max(c.High, price)
	c.Low = min(c.Low, price)
	c.Close = price
}

// Interval is the length of a candle, written the way the API writes it.
type Interval string

// Day is the interval of daily rules.
const Day Interval = "1day"

// intraday lists the intervals the engine builds from ticks. Each one divides the hour or is the hour itself, so its
// candles start at the same times as the provider's.
var intraday = []struct {
	interval Interval
	length   time.Duration
}{
	{"1min", time.Minute},
	{"5min", 5 * time.Minute},
	{"15min", 15 * time.Minute},
	{"30min", 30 * time.Minute},
	{"1h", time.Hour},
}

// ParseInterval accepts the intervals the engine supports. Its error says which ones exist.
func ParseInterval(s string) (Interval, error) {
	if Interval(s) == Day {
		return Day, nil
	}
	names := make([]string, 0, len(intraday))
	for _, known := range intraday {
		if string(known.interval) == s {
			return known.interval, nil
		}
		names = append(names, string(known.interval))
	}
	return "", fmt.Errorf("interval %q is not supported; use %s for live rules or %s for daily rules", s, strings.Join(names, ", "), Day)
}

// Intervals lists every supported interval, shortest first.
func Intervals() []Interval {
	all := make([]Interval, 0, len(intraday)+1)
	for _, known := range intraday {
		all = append(all, known.interval)
	}
	return append(all, Day)
}

// Intraday tells whether the interval's candles are built from ticks.
func (i Interval) Intraday() bool { return i != Day }

// Length is the duration of one candle.
func (i Interval) Length() time.Duration {
	for _, known := range intraday {
		if known.interval == i {
			return known.length
		}
	}
	return 24 * time.Hour
}
