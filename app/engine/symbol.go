package engine

import (
	"slices"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// symbol is all the engine knows about one symbol. The rules on it share it, so a price or an indicator is worked out once,
// however many rules read it.
type symbol struct {
	name    string
	number  int       // the order in which symbols were first wanted
	last    time.Time // the time of the latest tick; zero before the first one
	price   float64
	before  rule.Frame // every value at the tick before the latest one
	now     rule.Frame // every value at the latest tick
	sources []*source  // what gives each place in the frames its value; nil where a place is free
	series  []*series  // the candles being built, one for each interval
	watches []*watch
	saved   map[string]float64 // values from before a restart, until a source takes them over
}

// source gives one place in the frames its value.
type source struct {
	key   string
	users int
	read  func(t market.Tick) rule.Value // called on every tick, after the tick is in its candles
	uses  []usedStudy                    // the indicators behind it, none for the price
}

// usedStudy is an indicator and the candles it is computed on.
type usedStudy struct {
	series *series
	study  *study
}

func (s *source) waits() bool {
	return slices.ContainsFunc(s.uses, func(u usedStudy) bool { return u.study.calc == nil })
}

func newSymbol(name string, number int) *symbol {
	s := &symbol{name: name, number: number}
	if market.IsEval(name) {
		// Nobody else has the candles of an eval symbol, so the engine builds and keeps all of them from the first tick on,
		// for rules that come later.
		for _, interval := range market.Intervals() {
			if interval.Intraday() {
				s.series = append(s.series, &series{interval: interval, keep: true})
			}
		}
	}
	return s
}

// step puts a tick into the symbol: it remembers the values so far, closes the candles that end before this tick, and reads the
// new values. It returns the closed candles that must be kept.
func (s *symbol) step(t market.Tick) []keptCandle {
	copy(s.before, s.now)
	var kept []keptCandle
	for _, series := range s.series {
		if closed, ok := series.add(t); ok && series.keep {
			kept = append(kept, keptCandle{symbol: s.name, interval: series.interval, candle: closed})
		}
	}
	for place, source := range s.sources {
		// An indicator that waits for history keeps the value it had before: the rules on it are not checked until then, and
		// compare with that value afterwards.
		if source != nil && !source.waits() {
			s.now[place] = source.read(t)
		}
	}
	s.last, s.price = t.Time, t.Price
	return kept
}

// correct fixes an earlier close without changing the current price or checking rules. The next tick compares against
// the corrected indicators so the correction itself cannot cause a crossing.
func (s *symbol) correct(t market.Tick) {
	s.restate(func() {
		for _, series := range s.series {
			series.correct(t)
		}
	})
}

// restate runs a change that computes indicators again. Those that were running get their new values into the latest frame. So the
// next tick has them on both sides, and the change by itself makes nothing cross.
func (s *symbol) restate(change func()) {
	var running []int
	for place, source := range s.sources {
		if source != nil && len(source.uses) > 0 && !source.waits() {
			running = append(running, place)
		}
	}
	change()
	for _, place := range running {
		s.now[place] = s.sources[place].read(market.Tick{})
	}
}

// place finds where an operand's value is. use must have been called for it.
func (s *symbol) place(o rule.Operand) int {
	return slices.IndexFunc(s.sources, func(source *source) bool { return source != nil && source.key == o.Key() })
}

// use makes sure the operand has a place in the frames, shared by every rule that reads it. It returns requests for the history
// that its indicators need from outside. kept gives the candles the engine has kept itself.
func (s *symbol) use(o rule.LiveOperand, kept closedCandles) []HistoryRequest {
	if place := s.place(o); place >= 0 {
		s.sources[place].users++
		return s.refresh(s.sources[place])
	}
	source := &source{key: o.Key(), users: 1}
	place := slices.Index(s.sources, nil)
	if place < 0 {
		place = len(s.sources)
		s.sources = append(s.sources, nil)
		s.before = append(s.before, rule.Value{})
		s.now = append(s.now, rule.Value{})
	}
	s.sources[place] = source
	s.before[place], s.now[place] = rule.Value{}, rule.Value{}
	if v, ok := s.saved[source.key]; ok {
		s.now[place] = rule.Known(v)
		delete(s.saved, source.key)
	}

	joining := joint{symbol: s, source: source, kept: kept}
	source.read = o.Follow(&joining)
	return append(joining.requests, s.refresh(source)...)
}

// refresh asks for history again where closes are still our own, so that a new rule begins with the provider's exact values. Live
// times name only the minute, so a series is read at most once a minute, however many rules are made.
func (s *symbol) refresh(source *source) []HistoryRequest {
	var requests []HistoryRequest
	for _, used := range source.uses {
		if series := used.series; series.own && !series.keep && s.last.After(series.asked) {
			requests = append(requests, series.request(s.name, s.last))
		}
	}
	return requests
}

// release gives an operand back. When no rule reads it any more, its place is free and its indicator is dropped.
func (s *symbol) release(o rule.Operand) {
	place := s.place(o)
	if place < 0 {
		return
	}
	source := s.sources[place]
	if source.users--; source.users > 0 {
		return
	}
	s.sources[place] = nil
	s.before[place], s.now[place] = rule.Value{}, rule.Value{}
	for _, used := range source.uses {
		used.series.drop(used.study)
		if len(used.series.studies) == 0 && !used.series.keep {
			s.series = slices.DeleteFunc(s.series, func(other *series) bool { return other == used.series })
		}
	}
}

func (s *symbol) seriesFor(interval market.Interval) *series {
	for _, known := range s.series {
		if known.interval == interval {
			return known
		}
	}
	added := &series{interval: interval}
	s.series = append(s.series, added)
	return added
}

// waits tells whether history is on its way for any indicator of the symbol.
func (s *symbol) waits() bool { return slices.ContainsFunc(s.series, (*series).waits) }

// ready tells whether a watch can be checked: every indicator it reads has had its history. A new rule also waits for history that
// is on its way, which it may have asked for itself.
func (s *symbol) ready(w *watch) bool {
	for _, r := range w.reads {
		for _, used := range s.sources[r.place].uses {
			if used.study.calc == nil || !w.state.Seen && used.series.waits() {
				return false
			}
		}
	}
	return true
}

// warm starts the indicators of one interval from history.
func (s *symbol) warm(request HistoryRequest, candles []market.Candle) {
	for _, series := range s.series {
		if series == request.series && series.number == request.Number {
			s.restate(func() { series.warm(candles, s.last) })
		}
	}
}

// restart makes every indicator wait for new history and returns the requests for it.
func (s *symbol) restart() []HistoryRequest {
	var requests []HistoryRequest
	for _, series := range s.series {
		series.restart()
		requests = append(requests, series.request(s.name, s.last))
	}
	return requests
}
