package daily

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/Divyakumar3123/alert-engine/app/rule"
)

const (
	// MaxDays is the longest backtest: the provider gives at most 5,000 candles in one reply.
	MaxDays = 4990
	// maxCandles is how many one backtest may read. They are all in memory for a moment, beside the live engine.
	maxCandles = 400_000
)

// Firing is one time a condition would have fired.
type Firing struct {
	Symbol string             `json:"symbol"`
	Date   string             `json:"triggered_at"` // of the candle
	Values map[string]float64 `json:"values"`
}

// Backtest is what a condition would have done.
type Backtest struct {
	Firings []Firing `json:"alerts"`            // oldest first
	NoData  []string `json:"no_data,omitempty"` // symbols without daily candles
}

// UnknownError means the market data cannot be read now, so any answer would be a guess.
type UnknownError struct {
	Symbol string
	Err    error
}

func (e *UnknownError) Error() string {
	return fmt.Sprintf("daily data of %s cannot be read now, try again: %s", e.Symbol, e.Err)
}

func (e *UnknownError) Unwrap() error { return e.Err }

// Service answers what a rule would have done.
type Service struct{ data *Data }

// NewService makes the service.
func NewService(data *Data) *Service { return &Service{data: data} }

// Backtest runs a rule's condition over the last closed daily candles of each symbol. It has its own state and never touches the
// live one.
func (s *Service) Backtest(ctx context.Context, r *rule.Rule, days int) (Backtest, error) {
	result := Backtest{Firings: []Firing{}}
	operands, err := rule.DailyOperands(r.Tree)
	if err != nil {
		return result, err
	}
	if days*len(r.Symbols) > maxCandles {
		return result, &rule.InvalidError{Path: "days", Reason: fmt.Sprintf("%d days of %d symbols is too much for one backtest; use at most %d days",
			days, len(r.Symbols), maxCandles/len(r.Symbols))}
	}
	check := r.Tree.Bind(rule.InOrder(operands))
	known := s.data.steps(ctx, operands, r.Symbols, days+1)
	for _, symbol := range r.Symbols {
		h := known[symbol]
		if h.err != nil {
			return result, &UnknownError{Symbol: symbol, Err: h.err}
		}
		if len(h.steps) == 0 {
			result.NoData = append(result.NoData, symbol)
		}
		var latch rule.Latch
		for place, step := range h.steps {
			// The candle before the window only tells whether the condition was already true when the window began.
			if fires := latch.Step(check(step.before, step.now)); !fires || len(h.steps)-place > days {
				continue
			}
			values := make(map[string]float64, len(operands))
			for i, operand := range operands {
				if v := step.now[i]; v.OK {
					values[operand.Key()] = v.V
				}
			}
			result.Firings = append(result.Firings, Firing{Symbol: symbol, Date: step.date, Values: values})
		}
	}
	slices.SortStableFunc(result.Firings, func(a, b Firing) int { return cmp.Compare(a.Date, b.Date) })
	return result, nil
}
