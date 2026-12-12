package rule

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/Divyakumar3123/alert-engine/app/indicator"
	"github.com/Divyakumar3123/alert-engine/app/market"
)

// Indicator is one line of a technical indicator, computed on closed candles.
type Indicator struct {
	Name     string
	Interval market.Interval
	Params   indicator.Params // every setting, defaults filled in
	Output   string           // the line, named as in the API's reply: "macd_signal"
	key      string
}

// Key lists the settings in a fixed order, so the same indicator always has the same key.
func (i Indicator) Key() string { return i.key }

// intradayIndicator moves while ticks come: it fits live rules only.
type intradayIndicator struct{ Indicator }

// Follow computes the indicator on candles built from the symbol's ticks.
func (i intradayIndicator) Follow(s LiveSymbol) func(market.Tick) Value { return s.Study(i.Indicator) }

// dailyIndicator moves with the daily candle: it fits daily rules and backtests only.
type dailyIndicator struct{ Indicator }

// Load reads the API's own values, so they are the same numbers everybody else sees.
func (i dailyIndicator) Load(ctx context.Context, data DailyData, symbols []string) map[string]Column {
	return data.Line(ctx, i.Name, i.Params, i.Output, symbols)
}

var indicatorOperand = operandKind{
	name: "indicator",
	doc: "a technical indicator on closed candles, with the API's own parameter names. Live rules (intraday intervals) can use " +
		strings.Join(indicator.Live(), ", ") + "; daily rules (1day) can use every indicator of the API. " +
		"For an indicator with several lines, \"output\" names one as in the API's reply, such as macd_signal or lower_band. " +
		"Without it the rule uses the first line of the reply: macd for macd, upper_band for bbands.",
	schema: map[string]any{
		"type":     "object",
		"required": []string{"name", "interval"},
		"properties": map[string]any{
			"name":        map[string]any{"type": "string", "enum": indicator.Names()},
			"interval":    map[string]any{"type": "string", "enum": market.Intervals()},
			"time_period": map[string]any{"type": "integer", "minimum": 1, "maximum": 800},
			"output":      map[string]any{"type": "string"},
		},
		"additionalProperties": true,
	},
	parse: parseIndicator,
}

func parseIndicator(raw json.RawMessage, at path) (Operand, error) {
	parts, err := at.object(raw)
	if err != nil {
		return nil, err
	}
	name, err := at.required(parts, "name", `"rsi"`)
	if err != nil {
		return nil, err
	}
	spec, ok := indicator.Lookup(name)
	if !ok {
		return nil, at.key("name").errorf("%q is not an indicator of the API; live rules can use %s, daily rules every indicator listed in /openapi.json",
			name, strings.Join(indicator.Live(), ", "))
	}
	text, err := at.required(parts, "interval", `"5min" or "1day"`)
	if err != nil {
		return nil, err
	}
	interval, err := market.ParseInterval(text)
	if err != nil {
		return nil, at.key("interval").errorf("%s", err)
	}
	output, err := parseOutput(parts["output"], spec, at.key("output"))
	if err != nil {
		return nil, err
	}
	params, err := parseSettings(parts, spec, at)
	if err != nil {
		return nil, err
	}
	i := Indicator{Name: name, Interval: interval, Params: params, Output: output, key: indicatorKey(spec, interval, params, output)}
	if !interval.Intraday() {
		return dailyIndicator{i}, nil
	}
	if _, err := indicator.New(name, params); err != nil {
		return nil, at.errorf("%s", err)
	}
	return intradayIndicator{i}, nil
}

// parseOutput finds the line the rule means.
func parseOutput(raw json.RawMessage, spec indicator.Spec, at path) (string, error) {
	var line string
	if !isNull(raw) {
		var err error
		if line, err = at.text(raw); err != nil {
			return "", err
		}
	}
	output, err := spec.Output(line)
	if err != nil {
		return "", at.errorf("%s", err)
	}
	return output, nil
}

// parseSettings reads everything else in the indicator: the API's own parameters.
func parseSettings(parts map[string]json.RawMessage, spec indicator.Spec, at path) (indicator.Params, error) {
	settings := make(map[string]any, len(parts))
	for key, raw := range parts {
		if key == "name" || key == "interval" || key == "output" {
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var setting any
		if err := decoder.Decode(&setting); err != nil {
			return nil, at.key(key).errorf("cannot be read: %s", err)
		}
		settings[key] = setting
	}
	params, err := spec.Settings(settings)
	if err != nil {
		return nil, at.errorf("%s", err)
	}
	return params, nil
}

// indicatorKey writes the numeric settings always and the others only when they differ from the API's default:
// "rsi(5min,time_period=14)", "macd(1h,fast_period=12,signal_period=9,slow_period=26).macd_signal".
func indicatorKey(spec indicator.Spec, interval market.Interval, params indicator.Params, output string) string {
	parts := []string{string(interval)}
	for _, name := range slices.Sorted(maps.Keys(params)) {
		index := slices.IndexFunc(spec.Params, func(p indicator.Param) bool { return p.Name == name })
		if index >= 0 && spec.Params[index].Type != "int" && spec.Params[index].Type != "float" && params[name] == spec.Params[index].Default {
			continue
		}
		parts = append(parts, name+"="+params[name])
	}
	key := spec.Name + "(" + strings.Join(parts, ",") + ")"
	if output != spec.Outputs[0] {
		key += "." + output
	}
	return key
}
