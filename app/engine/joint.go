package engine

import (
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// closedCandles gives the closed candles of a symbol that only the engine has, oldest first.
type closedCandles func(symbol string, interval market.Interval) []market.Candle

// joint is what a live operand sees of a symbol while it joins it. It implements rule.LiveSymbol and notes what the operand uses,
// so the symbol knows what to wait for and what to drop when no rule reads the operand any more.
type joint struct {
	symbol   *symbol
	source   *source
	kept     closedCandles
	requests []HistoryRequest
}

// Study gives the operand an indicator on the symbol's candles. A new one starts from candles the engine has kept, or waits for
// history from outside: the one on its way, when that is long enough.
func (j *joint) Study(i rule.Indicator) func(market.Tick) rule.Value {
	s := j.symbol
	series := s.seriesFor(i.Interval)
	study, isNew := series.study(i)
	j.source.uses = append(j.source.uses, usedStudy{series: series, study: study})
	switch {
	case isNew && series.keep:
		history := j.kept(s.name, i.Interval)
		if series.open != nil {
			history = append(history, *series.open)
		}
		series.warm(history, s.last)
	case isNew && !series.expects():
		j.requests = append(j.requests, series.request(s.name, s.last))
	}
	return func(market.Tick) rule.Value { return study.value(i.Output) }
}
