package rule

import "context"

// News is above zero at the moment a new piece of news about the symbol comes, and zero at any other time. So "news gt 0" gives
// one alert for each piece, alone or together with operands on daily candles.
type News struct{}

// Key is the same for every symbol.
func (News) Key() string { return "news" }

// Load gives zero on every candle: news comes between them, and the news worker brings it.
func (News) Load(_ context.Context, _ DailyData, symbols []string) map[string]Column {
	columns := make(map[string]Column, len(symbols))
	for _, symbol := range symbols {
		columns[symbol] = Column{Always: Known(0)}
	}
	return columns
}

var newsOperand = operandKind{
	name: "news",
	doc: "1 at the moment a new press release about the symbol appears in the API, 0 at any other time. " +
		`{"left": {"news": {}}, "op": "gt", "right": {"value": 0}} gives one alert for each new item, with its headline. ` +
		"Other operands in the same rule have their values on the latest closed daily candle. A backtest never fires on news.",
	schema: map[string]any{"type": "object", "additionalProperties": false},
	parse:  withoutSettings(News{}),
}
