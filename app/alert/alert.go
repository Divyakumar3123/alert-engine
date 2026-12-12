// Package alert keeps what has fired and shows it to the trader it belongs to.
package alert

import (
	"encoding/json"
	"time"
)

// Alert is one firing of one rule on one symbol.
type Alert struct {
	ID        string
	User      string
	RuleID    string
	RuleName  string
	Symbol    string
	Triggered time.Time          // the time of the tick or candle
	Detected  time.Time          // when the engine found it
	Received  time.Time          // when the tick reached the engine; zero for daily rules
	Values    map[string]float64 // what each operand was worth
	Headline  string             // what the news said, when news made it fire
}

// MarshalJSON writes the alert the way the API shows it.
func (a Alert) MarshalJSON() ([]byte, error) {
	shown := struct {
		ID        string             `json:"alert_id"`
		RuleID    string             `json:"rule_id"`
		RuleName  string             `json:"rule_name"`
		Symbol    string             `json:"symbol"`
		Triggered string             `json:"triggered_at"`
		Detected  string             `json:"detected_at"`
		Received  string             `json:"received_at,omitempty"`
		Values    map[string]float64 `json:"values"`
		Headline  string             `json:"headline,omitempty"`
	}{a.ID, a.RuleID, a.RuleName, a.Symbol, Stamp(a.Triggered), Stamp(a.Detected), "", a.Values, a.Headline}
	if !a.Received.IsZero() {
		shown.Received = Stamp(a.Received)
	}
	return json.Marshal(shown)
}

// Stamp writes a time as RFC 3339 in UTC with 3 decimals, or 6 or 9 when it is finer than that. Some readers (Python before
// 3.11) cannot read any other number of decimals.
func Stamp(t time.Time) string {
	layout := "2006-01-02T15:04:05.000Z"
	switch t = t.UTC(); {
	case t.Nanosecond()%1_000 != 0:
		layout = "2006-01-02T15:04:05.000000000Z"
	case t.Nanosecond()%1_000_000 != 0:
		layout = "2006-01-02T15:04:05.000000Z"
	}
	return t.Format(layout)
}
