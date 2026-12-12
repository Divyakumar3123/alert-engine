package engine

import (
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

// This file is how a series gets the candles from before its first tick, and how the provider's candles and our own become one line.

// leastHistory is how many candles are asked for at least: a shorter answer costs the same, and this one serves most indicators.
const leastHistory = 300

// waits tells whether history was asked for and has not come yet.
func (s *series) waits() bool { return s.read != s.number }

// expects tells whether the history on its way is long enough for every indicator, also for one that has just joined.
func (s *series) expects() bool { return s.waits() && s.length > s.needs() }

// request asks for enough candles for every indicator on the series. last is the time of the symbol's latest tick.
func (s *series) request(symbol string, last time.Time) HistoryRequest {
	s.number++
	s.length = max(leastHistory, s.needs()+1) // and the open one
	s.asked, s.own = last, false
	return HistoryRequest{Symbol: symbol, Interval: s.interval, Candles: s.length, Number: s.number, series: s}
}

// restart forgets the candles and makes every indicator wait.
func (s *series) restart() {
	s.open, s.closed, s.past = nil, nil, nil
	for _, study := range s.studies {
		study.calc = nil
	}
}

// warm starts the indicators from history: candles, oldest first, of which the last may still be open. last is the time of the
// symbol's latest tick. Those of a live symbol that were running start again too: the live feed leaves out prices, so the closes
// of our own candles drift away from the provider's.
func (s *series) warm(history []market.Candle, last time.Time) {
	s.read = s.number
	if n := len(history); n > 0 {
		s.align(history[n-1].Start, last)
		if s.open == nil {
			s.open = &history[n-1] // the next tick continues it or closes it
		}
	}
	closed := s.join(history)
	if !s.keep { // nobody corrects the ticks of an eval symbol
		s.past = closed
	}
	for _, study := range s.studies {
		if study.calc == nil || len(history) > 0 && !s.keep {
			study.start(closed)
		}
	}
}

// align takes over where the provider's candles start within the interval. Candles that ticks have closed before that was known
// ended at the wrong moment, so they are dropped.
func (s *series) align(start, last time.Time) {
	offset := start.Sub(start.Truncate(s.interval.Length()))
	if offset == s.offset {
		return
	}
	s.offset, s.closed = offset, nil
	if s.open != nil {
		s.open.Start = s.startOf(last)
	}
}

// join gives all closed candles, oldest first: those of history, and those that ticks have closed since it was read. It notes
// whether a close is still our own.
func (s *series) join(history []market.Candle) []market.Candle {
	live := s.past // holds them too, unless this is the first history
	if len(live) == 0 {
		live = s.closed
	}
	closed := make([]market.Candle, 0, len(history)+len(live))
	for len(live) > 0 && len(history) > 0 && live[0].Start.Before(history[0].Start) {
		closed, live = append(closed, live[0]), live[1:] // a short answer must not take away what we have
	}
	for _, candle := range history {
		for len(live) > 0 && live[0].Start.Before(candle.Start) {
			live = live[1:] // history has it, or had no trade in it
		}
		switch {
		case candle.Start.Equal(s.open.Start): // its part from before our first tick
			s.open.Open = candle.Open
			s.open.High, s.open.Low = max(s.open.High, candle.High), min(s.open.Low, candle.Low)
		case candle.Start.Before(s.open.Start):
			if len(live) > 0 && live[0].Start.Equal(candle.Start) {
				if !s.final(candle) { // its last ticks may be missing
					candle.Close = live[0].Close
					candle.High, candle.Low = max(candle.High, live[0].High), min(candle.Low, live[0].Low)
					s.own = true
				}
				live = live[1:]
			}
			closed = append(closed, candle)
		}
	}
	s.own = s.own || len(live) > 0
	return append(closed, live...)
}

// final tells whether the provider had all of a candle when history was asked for. It shows a minute up to 40 seconds after its end
// and not before (measured on 12 Dec), so a longer candle is complete one minute after its end.
func (s *series) final(candle market.Candle) bool {
	end := candle.Start.Add(s.interval.Length())
	if s.interval.Length() > time.Minute {
		end = end.Add(time.Minute)
	}
	return !end.After(s.asked)
}
