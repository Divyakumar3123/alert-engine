package rule

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

// Constant is a number written in the rule.
type Constant float64

// Key is the number itself.
func (c Constant) Key() string { return strconv.FormatFloat(float64(c), 'f', -1, 64) }

var valueOperand = operandKind{
	name:   "value",
	doc:    "a constant number",
	schema: map[string]any{"type": "number", "examples": []any{1.085}},
	parse: func(raw json.RawMessage, at path) (Operand, error) {
		var number float64
		if err := json.Unmarshal(raw, &number); err != nil || isNull(raw) {
			return nil, at.errorf("must be a number, got %s", short(raw))
		}
		return Constant(number), nil
	},
}

// Price is the latest tick in live rules and the close of the latest closed daily candle in daily rules.
type Price struct{}

// Key is the same for every symbol: whoever reads it knows the symbol.
func (Price) Key() string { return "price" }

// Follow reads the tick itself.
func (Price) Follow(LiveSymbol) func(market.Tick) Value {
	return func(t market.Tick) Value { return Known(t.Price) }
}

// Load reads the closes of daily candles.
func (Price) Load(ctx context.Context, data DailyData, symbols []string) map[string]Column {
	return data.Line(ctx, "time_series", nil, "close", symbols)
}

var priceOperand = operandKind{
	name:   "price",
	doc:    "the latest tick in live rules, the close of the latest closed daily candle in daily rules and backtests",
	schema: map[string]any{"type": "object", "additionalProperties": false},
	parse:  withoutSettings(Price{}),
}

// withoutSettings reads an operand that is written with nothing in it, such as {"price": {}}.
func withoutSettings(o Operand) func(json.RawMessage, path) (Operand, error) {
	return func(raw json.RawMessage, at path) (Operand, error) {
		parts, err := at.object(raw)
		if err != nil {
			return nil, err
		}
		for name := range parts {
			return nil, at.key(name).errorf("is not known; %s has no settings, write {%q: {}}", o.Key(), o.Key())
		}
		return o, nil
	}
}
