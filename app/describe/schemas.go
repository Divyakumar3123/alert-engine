package describe

import (
	"maps"
	"slices"
	"strings"

	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

type obj = map[string]any

var (
	text      = obj{"type": "string"}
	number    = obj{"type": "number"}
	count     = obj{"type": "integer", "minimum": 0}
	boolean   = obj{"type": "boolean"}
	timestamp = obj{"type": "string", "format": "date-time"}
	maybeTime = obj{"type": []string{"string", "null"}, "format": "date-time"}
)

func ref(name string) obj { return obj{"$ref": "#/components/schemas/" + name} }
func array(item obj) obj  { return obj{"type": "array", "items": item} }

// Most responses always include every field, even when a value is null.
func object(properties obj, optional ...string) obj {
	schema := obj{"type": "object", "properties": properties, "additionalProperties": false}
	required := slices.DeleteFunc(slices.Sorted(maps.Keys(properties)), func(key string) bool {
		return slices.Contains(optional, key)
	})
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func schemas(cat catalog) obj {
	ruleFields := obj{
		"name": text, "condition": ref("Condition"),
		"symbols": obj{"type": "array", "minItems": 1, "items": obj{"type": "string", "minLength": 1}},
	}
	input := object(ruleFields, "name")
	input["description"] = "Each symbol fires once when the whole condition becomes true. It can fire again only after the condition becomes false, even across restarts. " +
		"Price alone and intraday indicators use live ticks. A company field, news or a daily indicator selects closed daily candles. Do not mix those with intraday indicators. " +
		"See /catalog for indicator parameters, output lines and live availability."
	saved := obj{
		"rule_id": text, "created_at": timestamp, "text": text,
		"kind": obj{"type": "string", "enum": []string{string(rule.Live), string(rule.Daily)}},
	}
	maps.Copy(saved, ruleFields)

	return obj{
		"Rule": input, "SavedRule": object(saved),
		"Condition": conditionSchema(), "Operand": operandSchema(), "Operator": operatorSchema(cat.Operators),
		"Error": object(obj{"error": obj{"type": "string", "description": "For invalid input, the path to fix followed by the reason."}}),
		"Tick": object(obj{
			"symbol": obj{"type": "string", "pattern": "^" + market.EvalPrefix + ".+", "maxLength": 64},
			"price":  number, "timestamp": timestamp,
		}),
		"Values": obj{"type": "object", "additionalProperties": number, "description": "What each operand of the rule was worth, by its name. One that does not exist for the symbol is left out."},
		"Alert": object(obj{
			"alert_id": text, "rule_id": text, "rule_name": text, "symbol": text,
			"triggered_at": timestamp, "detected_at": timestamp, "received_at": timestamp, "values": ref("Values"),
			"headline": obj{"type": "string", "description": "What the news said, when news made the rule fire."},
		}, "received_at", "headline"),
		"Backtest": object(obj{
			"alerts": array(object(obj{
				"symbol": text, "triggered_at": obj{"type": "string", "format": "date"}, "values": ref("Values"),
			})),
			"no_data": obj{"type": "array", "items": text, "description": "Symbols without daily candles."},
		}, "no_data"),
		"Catalog": catalogSchema(), "Overview": overviewSchema(), "Status": statusSchema(),
		"Symbols": object(obj{"symbols": obj{
			"type": "array", "maxItems": 8,
			"items": object(obj{"symbol": text, "name": text, "type": text, "exchange": text}),
		}}),
	}
}

func conditionSchema() obj {
	group := obj{"type": "array", "minItems": 1, "items": ref("Condition")}
	return obj{
		"description": "Nest all (every child true) and any (one or more true) freely. A missing value or an indicator that is still warming up makes that comparison false. A crossing also needs both previous values.",
		"oneOf": []obj{
			object(obj{"all": group}), object(obj{"any": group}),
			object(obj{"left": ref("Operand"), "op": ref("Operator"), "right": ref("Operand")}),
		},
	}
}

func operandSchema() obj {
	var choices []obj
	for _, operand := range rule.OperandDocs() {
		choice := object(obj{operand.Name: operand.Schema})
		choice["description"] = operand.Doc
		choices = append(choices, choice)
	}
	return obj{"oneOf": choices}
}

func operatorSchema(operators []rule.OperatorDoc) obj {
	var names, meanings []string
	for _, op := range operators {
		names = append(names, op.Name)
		meanings = append(meanings, op.Name+" means "+op.Doc+".")
	}
	return obj{"type": "string", "enum": names, "description": strings.Join(meanings, " ")}
}

func catalogSchema() obj {
	param := object(obj{
		"name": text, "type": text, "default": text, "min": number, "max": number, "choices": array(text),
	}, "min", "max", "choices")
	spec := object(obj{
		"name": text, "title": text, "params": array(param), "outputs": array(text),
		"live": boolean,
	})
	return object(obj{
		"operators":  array(object(obj{"name": text, "doc": text})),
		"indicators": array(spec), "intervals": array(text), "fields": array(text),
	})
}

func overviewSchema() obj {
	state := object(obj{
		"symbol": text, "price": obj{"type": []string{"number", "null"}}, "price_at": maybeTime,
		"status": obj{"type": "string", "enum": []string{"waiting", "watching", "true"}},
		"reason": text, "fired": count, "values": ref("Values"),
	})
	return object(obj{"rules": array(object(obj{"rule_id": text, "states": array(state)}))})
}

func statusSchema() obj {
	return object(obj{
		"feed":  object(obj{"connected": boolean, "symbols": count, "waiting": count, "last_tick_at": maybeTime}),
		"speed": object(obj{"p50_ms": number, "p99_ms": number, "max_ms": number}),
		"rules": count,
	})
}
