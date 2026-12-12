package rule

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/Divyakumar3123/alert-engine/app/indicator"
	"github.com/Divyakumar3123/alert-engine/app/market"
)

// Operand is one side of a comparison. What else it can do says where it fits: a LiveOperand in live rules, a DailyOperand in
// daily rules and backtests, the price in both.
type Operand interface {
	// Key names what the operand reads, such as "price" or "rsi(5min,time_period=14)". Two operands with the same key
	// always have the same value, so each key is read once per symbol. The key is also the name in an alert's values.
	Key() string
}

// LiveOperand has a value after every tick.
type LiveOperand interface {
	Operand
	// Follow joins the operand to one symbol and returns the function that reads its value after a tick.
	Follow(s LiveSymbol) func(t market.Tick) Value
}

// LiveSymbol is what the engine offers a live operand.
type LiveSymbol interface {
	// Study computes an indicator on the symbol's candles, shared by every rule that reads it.
	Study(i Indicator) func(t market.Tick) Value
}

// DailyOperand has a value on every daily candle.
type DailyOperand interface {
	Operand
	// Load reads the operand for many symbols at once, because the provider answers many symbols in one call.
	Load(ctx context.Context, data DailyData, symbols []string) map[string]Column
}

// DailyData is what a daily operand can be read from.
type DailyData interface {
	// Line reads one line of a daily series, such as "close" of "time_series" or "rsi" of "rsi", on closed candles only.
	Line(ctx context.Context, endpoint string, params indicator.Params, line string, symbols []string) map[string]Column
	// Facts reads an endpoint that describes one company.
	Facts(ctx context.Context, endpoint string, symbols []string) map[string]Facts
}

// Column is what a daily operand is worth on one symbol: a value for each candle date, or one for all of them. Err means "not
// known now", which is never the same as false: it must be read again.
type Column struct {
	Dates  []string // such as "2026-12-11", oldest first
	Values []Value  // one for each date
	Always Value    // for every other date
	Err    error
}

// At is the value on one date.
func (c Column) At(date string) Value {
	if place, ok := slices.BinarySearch(c.Dates, date); ok {
		return c.Values[place]
	}
	return c.Always
}

// Facts is a company endpoint's reply for one symbol; Reply is empty when the provider has none. Err means "not known now".
type Facts struct {
	Reply json.RawMessage
	Err   error
}

// operandKind is one way to write an operand.
type operandKind struct {
	name   string         // its key in the JSON, such as "price"
	doc    string         // for the API description
	schema map[string]any // JSON schema of what follows the key
	parse  func(raw json.RawMessage, at path) (Operand, error)
}

// operandKinds is the only place an operand is made known. The parser and the API description read this list.
var operandKinds = []operandKind{
	valueOperand,
	priceOperand,
	indicatorOperand,
	fieldOperand,
	newsOperand,
}

func parseOperand(raw json.RawMessage, at path) (Operand, error) {
	if isNull(raw) {
		return nil, at.errorf("is required: an object with one of %s", operandNames())
	}
	parts, err := at.object(raw)
	if err != nil {
		return nil, err
	}
	if len(parts) != 1 {
		return nil, at.errorf("must have exactly one of %s, got %d keys", operandNames(), len(parts))
	}
	name := slices.Collect(maps.Keys(parts))[0]
	for _, kind := range operandKinds {
		if kind.name == name {
			return kind.parse(parts[name], at.key(name))
		}
	}
	return nil, at.errorf("%q is not an operand; use one of %s", name, operandNames())
}

func operandNames() string {
	names := make([]string, len(operandKinds))
	for i, kind := range operandKinds {
		names[i] = kind.name
	}
	return strings.Join(names, ", ")
}
