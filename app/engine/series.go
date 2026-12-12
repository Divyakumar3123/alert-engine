package engine

import (
	"fmt"
	"slices"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/indicator"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// series builds the candles of one interval from ticks and gives each closed one to the indicators on it.
type series struct {
	interval market.Interval
	offset   time.Duration   // where candles start within the interval: 30 minutes for hourly candles of US stocks
	open     *market.Candle  // the candle being built; nil before the first tick
	closed   []market.Candle // the latest one that a tick has closed; while history is on its way, all since then
	past     []market.Candle // what the indicators were computed from, in case the live feed corrects a close
	studies  []*study
	keep     bool // closed candles are saved, because nobody else has them

	number int       // of the latest history request
	read   int       // of the latest history that came
	asked  time.Time // the time of the symbol's latest tick when history was last asked for
	moved  bool      // a tick has closed a candle since then
}

// study is one indicator with one set of parameters, shared by all of its lines and all the rules that read them.
type study struct {
	name   string
	params indicator.Params
	users  int            // how many sources read it
	calc   indicator.Calc // nil while it waits for history
}

func (s *study) value(output string) rule.Value {
	v, ok := s.calc.Value(output)
	if !ok {
		return rule.Value{}
	}
	return rule.Known(v)
}

// start makes a fresh calculator and gives it closed candles, oldest first.
func (s *study) start(closed []market.Candle) {
	calc, err := indicator.New(s.name, s.params)
	if err != nil {
		panic(fmt.Errorf("rule was accepted with an indicator that cannot be computed: %w", err))
	}
	for _, candle := range closed {
		calc.Add(candle)
	}
	s.calc = calc
}

// add puts a tick in its candle. The first tick of a later candle closes the one before it: indicators move then, before the
// tick itself is checked. An interval without ticks has no candle.
func (s *series) add(t market.Tick) (closed market.Candle, ok bool) {
	start := s.startOf(t.Time)
	switch {
	case s.open == nil:
		candle := market.NewCandle(start, t.Price)
		s.open = &candle
	case start.After(s.open.Start):
		closed, ok = *s.open, true
		s.moved = true
		s.remember(closed)
		for _, study := range s.studies {
			if study.calc != nil {
				study.calc.Add(closed)
			}
		}
		candle := market.NewCandle(start, t.Price)
		s.open = &candle
	case start.Before(s.open.Start): // history already had the next candle
		s.correct(t)
	default:
		s.open.Add(t.Price)
	}
	return closed, ok
}

// remember keeps what history may miss, because it was read before these candles ended.
func (s *series) remember(closed market.Candle) {
	const enough = 300 // history that comes later than this many candles has the older ones itself
	if !s.waits() || len(s.closed) == enough {
		s.closed = s.closed[:0]
	}
	s.closed = append(s.closed, closed)
	if len(s.past) > 0 {
		if most := s.needs(); len(s.past) > 2*most {
			s.past = slices.Clone(s.past[len(s.past)-most:])
		}
		s.past = append(s.past, closed)
	}
}

// correct gives a closed candle another last price and computes the indicators again.
func (s *series) correct(t market.Tick) {
	start := s.startOf(t.Time)
	if s.startOf(t.Time.Add(time.Minute)).Equal(start) {
		return // a later minute has given the candle its close
	}
	for _, candles := range [][]market.Candle{s.closed, s.past} {
		for i, candle := range slices.Backward(candles) {
			if candle.Start.Equal(start) {
				candles[i].Add(t.Price)
			}
			if !candle.Start.After(start) {
				break
			}
		}
	}
	for _, study := range s.studies {
		if study.calc != nil && len(s.past) > 0 {
			study.start(s.past)
		}
	}
}

// needs is how many closed candles the indicators on the series need for exact values.
func (s *series) needs() int {
	candles := 0
	for _, study := range s.studies {
		candles = max(candles, indicator.Warmup(study.name, study.params))
	}
	return candles
}

func (s *series) startOf(t time.Time) time.Time {
	return t.UTC().Add(-s.offset).Truncate(s.interval.Length()).Add(s.offset)
}

// study finds the indicator behind an operand or adds it, waiting.
func (s *series) study(o rule.Indicator) (found *study, isNew bool) {
	for _, known := range s.studies {
		if known.name == o.Name && sameParams(known.params, o.Params) {
			known.users++
			return known, false
		}
	}
	added := &study{name: o.Name, params: o.Params, users: 1}
	s.studies = append(s.studies, added)
	return added, true
}

func sameParams(a, b indicator.Params) bool {
	for name, value := range a {
		if b[name] != value {
			return false
		}
	}
	return len(a) == len(b)
}

// drop gives a study back. Without users it is no longer computed.
func (s *series) drop(gone *study) {
	if gone.users--; gone.users == 0 {
		s.studies = slices.DeleteFunc(s.studies, func(other *study) bool { return other == gone })
	}
}

// waits tells whether history was asked for and has not come yet.
func (s *series) waits() bool { return s.read != s.number }

// request asks for enough candles for every indicator on the series. last is the time of the symbol's latest tick.
func (s *series) request(symbol string, last time.Time) HistoryRequest {
	s.number++
	s.asked, s.moved = last, false
	return HistoryRequest{Symbol: symbol, Interval: s.interval, Candles: s.needs() + 1, Number: s.number, series: s} // and the open one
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
	closed := s.past
	if len(history) > 0 || len(closed) == 0 {
		closed = s.join(history)
	}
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

// join gives all closed candles, oldest first: those of history, and those that ticks have closed since it was read.
func (s *series) join(history []market.Candle) []market.Candle {
	live := s.past // holds them too, unless this is the first history
	if len(live) == 0 {
		live = s.closed
	}
	closed := make([]market.Candle, 0, len(history)+len(s.closed))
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
				}
				live = live[1:]
			}
			closed = append(closed, candle)
		}
	}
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
