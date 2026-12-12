// Package rule reads a trader's rule, checks every part of it, and keeps it. The condition becomes a tree that the live
// engine, the daily worker and the backtest all check in the same way.
package rule

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

// Kind says what moves a rule: ticks or daily candles.
type Kind string

// The two kinds of rules. A rule's kind follows from its operands, nobody has to name it.
const (
	Live  Kind = "live"
	Daily Kind = "daily"
)

// Rule is what a trader wants to be told about.
type Rule struct {
	ID        string          `json:"rule_id"`
	User      string          `json:"user"`
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Condition json.RawMessage `json:"condition"` // exactly as the trader sent it
	Created   time.Time       `json:"created_at"`
	Number    uint64          `json:"number"` // the engine counts rules, because two can be made in the same moment

	Kind Kind      `json:"-"`
	Tree Condition `json:"-"`
}

const (
	maxSymbols      = 5000
	maxSymbolLength = 64
	maxNameLength   = 500
)

// New reads a rule as a trader sends it. Any error is an InvalidError that names the part to fix.
func New(user string, body []byte, now time.Time) (*Rule, error) {
	if !json.Valid(body) {
		var ignored any
		return nil, &InvalidError{Path: "body", Reason: syntaxReason(json.Unmarshal(body, &ignored))}
	}
	parts, err := path("body").object(body)
	if err != nil {
		return nil, err
	}
	r := &Rule{ID: newID("r_", now), User: user, Condition: parts["condition"], Created: now.UTC()}
	if r.Symbols, err = parseSymbols(parts["symbols"]); err != nil {
		return nil, err
	}
	if err := r.compile(); err != nil {
		return nil, err
	}
	if r.Name, err = parseName(parts["name"]); err != nil {
		return nil, err
	}
	if r.Name == "" {
		r.Name = r.Tree.String()
	}
	return r, nil
}

// Decode reads a rule that was saved as JSON.
func Decode(saved []byte) (*Rule, error) {
	r := new(Rule)
	if err := json.Unmarshal(saved, r); err != nil {
		return nil, fmt.Errorf("read saved rule: %w", err)
	}
	if err := r.compile(); err != nil {
		return nil, fmt.Errorf("read saved rule %s: %w", r.ID, err)
	}
	return r, nil
}

func (r *Rule) encode() ([]byte, error) {
	saved, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("save rule %s: %w", r.ID, err)
	}
	return saved, nil
}

// compile turns the condition into a tree and finds out which kind of rule it is.
func (r *Rule) compile() error {
	tree, err := parseCondition(r.Condition, "condition")
	if err != nil {
		return err
	}
	r.Tree = tree
	var live, daily Operand // one that fits only this kind
	for _, operand := range Operands(tree) {
		_, fitsLive := operand.(LiveOperand)
		_, fitsDaily := operand.(DailyOperand)
		switch {
		case !fitsDaily:
			live = operand
		case !fitsLive:
			daily = operand
		}
	}
	switch {
	case live != nil && daily != nil:
		return path("condition").errorf("mixes %s, which moves with live ticks, with %s, which goes with daily candles; make two rules", live.Key(), daily.Key())
	case daily == nil:
		r.Kind = Live
		return nil
	}
	r.Kind = Daily
	for i, symbol := range r.Symbols {
		if market.IsEval(symbol) {
			return path("symbols").index(i).errorf("%s has no daily data, because its prices come only from /eval/ticks, and %s needs it", symbol, daily.Key())
		}
	}
	return nil
}

func parseName(raw json.RawMessage) (string, error) {
	if isNull(raw) {
		return "", nil
	}
	name, err := path("name").text(raw)
	if err != nil {
		return "", err
	}
	if len(name) > maxNameLength {
		return "", path("name").errorf("must be at most %d bytes long", maxNameLength)
	}
	return name, nil
}

func parseSymbols(raw json.RawMessage) ([]string, error) {
	at := path("symbols")
	if isNull(raw) {
		return nil, at.errorf("is required: a list such as [\"EUR/USD\", \"AAPL\"]")
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, at.errorf("must be a list such as [\"EUR/USD\", \"AAPL\"], got %s", short(raw))
	}
	if len(list) == 0 {
		return nil, at.errorf("must hold at least one symbol, such as [\"EUR/USD\"]")
	}
	if len(list) > maxSymbols {
		return nil, at.errorf("has %d symbols, at most %d fit in one rule", len(list), maxSymbols)
	}
	symbols := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))
	for i, item := range list {
		text, err := at.index(i).text(item)
		if err != nil {
			return nil, err
		}
		symbol := strings.TrimSpace(text)
		if symbol == "" || len(symbol) > maxSymbolLength || strings.ContainsFunc(symbol, unusable) {
			return nil, at.index(i).errorf("%q is not a symbol; write it as the API does, such as \"EUR/USD\" or \"AAPL\"", text)
		}
		if !market.IsEval(symbol) {
			symbol = strings.ToUpper(symbol) // the API's symbols are in capitals
		}
		if !seen[symbol] { // a symbol named twice would give every alert twice
			seen[symbol] = true
			symbols = append(symbols, symbol)
		}
	}
	return symbols, nil
}

// unusable finds characters that would break a list of symbols sent to the API.
func unusable(r rune) bool { return r == ',' || r < ' ' || r == 0x7f }

var idText = base32.HexEncoding.WithPadding(base32.NoPadding)

// newID makes a short id that sorts by time: milliseconds first, then random bits.
func newID(prefix string, now time.Time) string {
	var id [10]byte
	binary.BigEndian.PutUint64(id[:8], uint64(now.UnixMilli())<<16)
	_, _ = rand.Read(id[6:]) // never fails, says crypto/rand
	return prefix + strings.ToLower(idText.EncodeToString(id[:]))
}
