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
	length int       // how many candles the latest request asked for
	asked  time.Time // the time of the symbol's latest tick then
	own    bool      // some closes come from our ticks alone, so the provider may know them better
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
		s.own = true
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
	if !s.waits() || len(s.closed) == leastHistory { // history that comes even later has the older ones itself
		s.closed = s.closed[:0]
	}
	s.closed = append(s.closed, closed)
	if s.past != nil { // history has come, though it may have been empty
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
