package daily

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// step is one closed daily candle of one symbol: what every operand was worth on it and on the candle before.
type step struct {
	date        string
	before, now rule.Frame // before is nil on the symbol's first candle: nothing can cross there
}

// history is what is known of one symbol.
type history struct {
	steps []step    // oldest first; none when the provider has no candles
	until time.Time // how long these are the latest
	err   error     // not known now
}

// steps reads the operands of a condition and lines them up by candle: the last ones of each symbol, at most as many as asked for.
// Frames follow the order of the operands.
func (d *Data) steps(ctx context.Context, operands []rule.DailyOperand, symbols []string, candles int) map[string]history {
	data := d.window(candles + 1) // and the one before the first
	days := data.candles(ctx, symbols)
	columns := make([]map[string]rule.Column, len(operands))
	var all sync.WaitGroup
	for place, operand := range operands {
		all.Go(func() { columns[place] = operand.Load(ctx, data, symbols) })
	}
	all.Wait()

	found := make(map[string]history, len(symbols))
	for _, symbol := range symbols {
		candlesOf := days[symbol]
		if candlesOf == nil { // an eval symbol
			continue
		}
		own := make([]rule.Column, len(operands))
		err := candlesOf.err
		for place := range operands {
			own[place] = columns[place][symbol]
			err = errors.Join(err, own[place].Err)
		}
		h := history{until: candlesOf.until, err: err}
		if err == nil {
			h.steps = lineUp(candlesOf.dates, own, candles)
		}
		found[symbol] = h
	}
	return found
}

// Latest is what operands are worth on the latest closed candle of each symbol, for checks that come between candles. A symbol that
// has no candles has no values. One whose data cannot be read now is left out: ask again.
func (d *Data) Latest(ctx context.Context, operands []rule.DailyOperand, symbols []string) map[string]engine.Moment {
	latest := make(map[string]engine.Moment, len(symbols))
	for symbol, h := range d.steps(ctx, operands, symbols, 1) {
		moment := engine.Moment{Now: make(rule.Frame, len(operands))}
		if len(h.steps) > 0 {
			moment.Before, moment.Now = h.steps[0].before, h.steps[0].now
		}
		if h.err == nil {
			latest[symbol] = moment
		}
	}
	return latest
}

// lineUp makes the steps of the last candles.
func lineUp(dates []string, columns []rule.Column, candles int) []step {
	first := max(0, len(dates)-candles)
	steps := make([]step, 0, len(dates)-first)
	var before rule.Frame
	for place, date := range dates[max(0, first-1):] {
		now := make(rule.Frame, len(columns))
		for i, column := range columns {
			now[i] = column.At(date)
		}
		if place > 0 || first == 0 {
			steps = append(steps, step{date: date, before: before, now: now})
		}
		before = now
	}
	return slices.Clip(steps)
}
