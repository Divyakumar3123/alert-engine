package market

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestIntervalLengths(t *testing.T) {
	intervals := []Interval{"1min", "5min", "15min", "30min", "1h", "1day"}
	if got := Intervals(); !slices.Equal(got, intervals) {
		t.Fatalf("intervals = %v, want %v", got, intervals)
	}
	for i, minutes := range []int{1, 5, 15, 30, 60, 1440} {
		name := intervals[i]
		got, err := ParseInterval(string(name))
		if err != nil || got != name {
			t.Fatalf("ParseInterval(%q) = %q, %v", name, got, err)
		}
		if want := time.Duration(minutes) * time.Minute; got.Length() != want || got.Intraday() != (name != "1day") {
			t.Errorf("%s has length %s and intraday=%t, want %s and intraday=%t", name, got.Length(), got.Intraday(), want, name != "1day")
		}
	}
}

func TestUnsupportedIntervalListsChoices(t *testing.T) {
	_, err := ParseInterval("2h")
	if err == nil || !strings.Contains(err.Error(), "2h") {
		t.Fatalf("want an error naming 2h, got %v", err)
	}
	// Match whole names so that 15min cannot stand in for 5min.
	words := strings.Fields(strings.ReplaceAll(err.Error(), ",", " "))
	for _, interval := range Intervals() {
		if !slices.Contains(words, string(interval)) {
			t.Errorf("%q missing from %q", interval, err)
		}
	}
}

func TestCandleKeepsOpenAndExtremes(t *testing.T) {
	start := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	c := NewCandle(start, 10)
	if want := (Candle{Start: start, Open: 10, High: 10, Low: 10, Close: 10}); c != want {
		t.Fatalf("first price gave %+v, want %+v", c, want)
	}
	for _, price := range []float64{12.5, 8, 11} {
		c.Add(price)
	}
	if want := (Candle{Start: start, Open: 10, High: 12.5, Low: 8, Close: 11}); c != want {
		t.Errorf("got %+v, want %+v", c, want)
	}
}
