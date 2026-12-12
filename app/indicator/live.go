package indicator

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

type step func(price float64, lines map[string]float64) bool
type liveSpec struct {
	build   func(Params) (step, error)
	history func(Params) int
}

var live = map[string]liveSpec{
	"sma":    {movingAverage, period},
	"bbands": {bands, period},
	"roc":    {rateOfChange, func(p Params) int { return period(p) + 1 }},
	"ema":    {exponentialAverage, smoothedHistory},
	"rsi":    {relativeStrength, smoothedHistory},
	"macd":   {convergence, smoothedHistory},
}

func Live() []string { return slices.Sorted(maps.Keys(live)) }

func period(p Params) int { return p.integer("time_period") }

func (p Params) integer(key string) int {
	n, err := strconv.Atoi(p[key])
	if err != nil {
		panic(fmt.Errorf("expected validated %s: %w", key, err))
	}
	return n
}

func smoothedHistory(p Params) int {
	n := 250
	for key := range p {
		if strings.HasSuffix(key, "_period") {
			n = max(n, 10*p.integer(key))
		}
	}
	return min(n, 4900)
}

func Warmup(name string, p Params) int {
	if spec, ok := live[name]; ok {
		return spec.history(p)
	}
	return 0
}

type calculator struct {
	series string
	update step
	lines  map[string]float64
	ready  bool
}

// New expects the complete parameters returned by Settings.
func New(name string, p Params) (Calc, error) {
	spec, ok := live[name]
	if !ok {
		return nil, fmt.Errorf("%s is not available on live rules; use %s", name, strings.Join(Live(), ", "))
	}
	update, err := spec.build(p)
	if err != nil {
		return nil, err
	}
	return &calculator{series: p["series_type"], update: update, lines: make(map[string]float64)}, nil
}

func (c *calculator) Add(bar market.Candle) {
	price := bar.Close
	switch c.series {
	case "open":
		price = bar.Open
	case "high":
		price = bar.High
	case "low":
		price = bar.Low
	}
	c.ready = c.update(price, c.lines)
}

func (c *calculator) Value(output string) (float64, bool) {
	if !c.ready {
		return 0, false
	}
	v, ok := c.lines[output]
	return v, ok
}
