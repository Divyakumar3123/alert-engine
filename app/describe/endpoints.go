package describe

import (
	"maps"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

const (
	userPath  = "/users/{user_id}"
	rulesPath = userPath + "/rules"
	rulePath  = rulesPath + "/{rule_id}"

	symbol = market.EvalPrefix + "A"
	first  = "2026-12-12T15:00:00.120Z"
	second = "2026-12-12T15:00:00.480Z"
)

func ruleEndpoints() []endpoint {
	input := obj{
		"name": "Above 1.085", "symbols": []string{symbol},
		"condition": obj{"left": obj{"price": obj{}}, "op": "crosses_above", "right": obj{"value": 1.085}},
	}
	saved := maps.Clone(input)
	maps.Copy(saved, obj{
		"rule_id": "r1", "kind": "live", "text": "price crosses_above 1.085", "created_at": "2026-12-12T14:59:00Z",
	})
	days := obj{
		"name": "days", "in": "query", "example": 30, "description": "Number of closed trading days per symbol.",
		"schema": obj{"type": "integer", "minimum": 1, "default": 30},
	}
	draft := obj{
		"symbols":   []string{"AAPL"},
		"condition": obj{"left": obj{"price": obj{}}, "op": "gt", "right": obj{"value": 350}},
	}
	apple := maps.Clone(draft)
	maps.Copy(apple, obj{
		"rule_id": "r2", "name": "Apple above 350", "kind": "live", "text": "price gt 350", "created_at": "2026-12-12T15:00:00Z",
	})
	history := obj{"alerts": []obj{{"symbol": "AAPL", "triggered_at": "2026-11-11", "values": obj{"price": 355.63}}}}
	const daily = "Use daily indicators or price alone. Fields use their current value on every date. Intraday indicators are invalid."
	return []endpoint{
		{method: "post", path: rulesPath, id: "createRule", description: "Start watching each symbol independently.",
			body: ref("Rule"), request: input, code: "201", response: ref("SavedRule"), example: saved, errors: []string{"400"}},
		{method: "get", path: rulesPath, id: "listRules", description: "List the user's saved rules.",
			code: "200", response: object(obj{"rules": array(ref("SavedRule"))}), example: obj{"rules": []obj{saved, apple}}, errors: []string{"400"}},
		{method: "delete", path: rulePath, id: "deleteRule", description: "Stop watching a saved rule.",
			code: "204", errors: []string{"400", "404"}},
		{method: "get", path: rulePath + "/backtest", id: "backtestRule", description: "Backtest a saved rule. " + daily,
			query: days, code: "200", response: ref("Backtest"), example: history, errors: []string{"400", "404", "503"}},
		{method: "post", path: userPath + "/backtest", id: "previewRule", description: "Backtest without saving a rule. " + daily,
			query: days, body: ref("Rule"), request: draft, code: "200", response: ref("Backtest"), example: history, errors: []string{"400", "503"}},
	}
}

func eventEndpoints() []endpoint {
	ticks := []obj{
		{"symbol": symbol, "price": 1.0849, "timestamp": first},
		{"symbol": symbol, "price": 1.0852, "timestamp": second},
	}
	since := obj{
		"name": "since", "in": "query", "schema": timestamp, "example": "2026-12-12T15:00:00Z",
		"description": "Inclusive lower bound on detected_at. Omit to get all alerts.",
	}
	firing := obj{
		"alert_id": "a1", "rule_id": "r1", "rule_name": "Above 1.085", "symbol": symbol,
		"triggered_at": second, "received_at": "2026-12-12T15:04:10.011Z",
		"detected_at": "2026-12-12T15:04:10.012Z", "values": obj{"price": 1.0852},
	}
	state := obj{"symbol": symbol, "price": 1.0852, "price_at": second, "status": "true", "reason": "", "fired": 1, "values": obj{"price": 1.0852}}
	status := obj{
		"feed":  obj{"connected": true, "symbols": 12, "waiting": 0, "last_tick_at": second},
		"speed": obj{"p50_ms": 1.2, "p99_ms": 6, "max_ms": 20}, "rules": 128,
	}
	return []endpoint{
		{method: "post", path: "/eval/ticks", id: "submitTicks",
			description: "Send ticks in nondecreasing time order per symbol. These symbols have no feed or historical warm-up. The first tick of a later interval closes the candle. A 400 applies no ticks. Success means all alerts are saved.",
			body:        object(obj{"ticks": array(ref("Tick"))}), request: obj{"ticks": ticks}, code: "200",
			response: object(obj{"accepted": count}), example: obj{"accepted": len(ticks)}, errors: []string{"400", "413"}},
		{method: "get", path: userPath + "/alerts", id: "listAlerts", query: since,
			description: "Oldest detection first. Deduplicate by alert_id when polling. triggered_at is the moment of the price (its arrival on the live feed, its timestamp in eval ticks), the candle date at midnight UTC, or the time the news was published.",
			code:        "200", response: object(obj{"alerts": array(ref("Alert"))}), example: obj{"alerts": []obj{firing}}, errors: []string{"400"}},
		{method: "get", path: userPath + "/overview", id: "getOverview",
			description: "See why a symbol is waiting, whether its rule is false (watching) or true, and how often it fired.",
			code:        "200", response: ref("Overview"), example: obj{"rules": []obj{{"rule_id": "r1", "states": []obj{state}}}}, errors: []string{"400"}},
		{method: "get", path: "/status", id: "getStatus", description: "Check feed connectivity, rule count and processing times in milliseconds.",
			code: "200", response: ref("Status"), example: status},
	}
}

func discoveryEndpoints(cat catalog) []endpoint {
	// A sample keeps the document small. The full lists are available at /catalog.
	cat.Operators = cat.Operators[:1]
	cat.Indicators = cat.Indicators[:1]
	cat.Fields = cat.Fields[:1]
	search := obj{"symbols": []obj{{"symbol": "AAPL", "name": "Apple Inc.", "type": "Common Stock", "exchange": "NASDAQ"}}}
	return []endpoint{
		{method: "get", path: "/catalog", id: "getCatalog",
			description: "Discover operators, intervals, indicators and company endpoints. Only indicators with live set to true work intraday. The example is abbreviated.",
			code:        "200", response: ref("Catalog"), example: cat},
		{method: "get", path: "/symbols", id: "searchSymbols",
			description: "Search by ticker or name. Exact matches precede prefixes, with US listings first within each group. Blank input returns an empty list.",
			query:       obj{"name": "q", "in": "query", "schema": text, "example": "app"},
			code:        "200", response: ref("Symbols"), example: search, errors: []string{"503"}},
		{method: "get", path: "/openapi.json", id: "getOpenAPI", description: "Read this OpenAPI document. The example is abbreviated.",
			code: "200", response: obj{"type": "object", "required": []string{"openapi", "info", "paths"}},
			example: obj{"openapi": version, "info": info, "paths": obj{}}},
	}
}
