package rule

import "math"

// Value is what an operand is worth at one moment. OK is false when it does not exist: too few candles yet, or no such
// field for this symbol. Every comparison with a value that does not exist is false.
type Value struct {
	V  float64 `json:"v"`
	OK bool    `json:"ok"`
}

// Known treats non-finite results as missing so they cannot break JSON persistence.
func Known(v float64) Value {
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return Value{}
	}
	return Value{V: v, OK: true}
}

// Frame holds the values of several operands at one moment. Whoever binds a condition decides which operand has which
// place. An operand whose place is outside the frame does not exist, so a nil frame means "nothing is known yet".
type Frame []Value

func (f Frame) at(slot int) Value {
	if slot < len(f) {
		return f[slot]
	}
	return Value{}
}
