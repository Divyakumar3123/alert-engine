// Package indicator knows every technical indicator of the API, with its parameters and output lines, and computes
// the price-based ones itself, one closed candle at a time, with the same numbers as the API.
package indicator

import "github.com/Divyakumar3123/alert-engine/app/market"

// Spec describes one indicator of the API.
type Spec struct {
	Name    string   `json:"name"`
	Title   string   `json:"title"`
	Params  []Param  `json:"params"`
	Outputs []string `json:"outputs"` // names of its lines, as in the API's reply
	Default string   `json:"default"` // the line a rule means when it names none; empty when it must name one
}

// Param is one setting of an indicator.
type Param struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"` // "int", "float", "string" or "bool"
	Default string   `json:"default"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Choices []string `json:"choices,omitempty"`
}

// Params are the settings of one indicator as text, with every default filled in, such as {"time_period": "14"}.
type Params map[string]string

// Calc computes one indicator. Add is called once for every closed candle, oldest first.
type Calc interface {
	Add(c market.Candle)
	// Value gives the named output line. ok is false until there have been enough candles.
	Value(output string) (v float64, ok bool)
}
