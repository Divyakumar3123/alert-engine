package status

import (
	"time"

	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
)

type ruleStatus struct {
	ID     string        `json:"rule_id"`
	States []symbolState `json:"states"`
}

type symbolState struct {
	Symbol  string     `json:"symbol"`
	Price   *float64   `json:"price"`
	PriceAt *time.Time `json:"price_at"`
	Status  string     `json:"status"`
	Reason  string     `json:"reason"`
	Fired   uint64     `json:"fired"`
}

func describe(rules []engine.RuleView, feed twelvedata.Status) []ruleStatus {
	blocked := make(map[string]string, len(feed.Waiting)+len(feed.Refused))
	for _, symbol := range feed.Waiting {
		blocked[symbol] = "no place on the live feed"
	}
	for _, symbol := range feed.Refused {
		blocked[symbol] = "not on the live feed"
	}
	result := make([]ruleStatus, len(rules))
	for i, r := range rules {
		states := make([]symbolState, len(r.States))
		for j, s := range r.States {
			states[j] = describeSymbol(s, r.Live, blocked[s.Symbol])
		}
		result[i] = ruleStatus{ID: r.ID, States: states}
	}
	return result
}

func describeSymbol(s engine.SymbolView, live bool, blocked string) symbolState {
	state := symbolState{Symbol: s.Symbol, Fired: s.Fired, Status: "waiting"}
	if live && !s.PriceAt.IsZero() {
		state.Price, state.PriceAt = &s.Price, &s.PriceAt
	}
	// A reconnect keeps the last decision, but checks pause until the feed and history are ready.
	switch {
	case live && blocked != "":
		state.Reason = blocked
	case live && s.Loading:
		state.Reason = "loading history"
	case !live && !s.Seen:
		state.Reason = "waiting for the next daily candle"
	case !s.Seen:
		state.Reason = "no price yet"
	case s.Holds:
		state.Status = "true"
	default:
		state.Status = "watching"
	}
	return state
}
