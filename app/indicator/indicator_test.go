package indicator

import (
	"encoding/json"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

func probe(t *testing.T, name string) []map[string]string {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]string
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func number(t *testing.T, s string) float64 {
	t.Helper()
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func build(t *testing.T, name string, given map[string]any) Calc {
	t.Helper()
	spec, ok := Lookup(name)
	if !ok {
		t.Fatal(name)
	}
	p, err := spec.Settings(given)
	if err != nil {
		t.Fatal(err)
	}
	calc, err := New(name, p)
	if err != nil {
		t.Fatal(err)
	}
	return calc
}

func TestProbes(t *testing.T) {
	prices := probe(t, "ts_aapl")
	slices.Reverse(prices)
	first := map[string]int{"sma": 9, "ema": 9, "rsi": 15, "roc": 10, "macd": 33, "bbands": 20}
	for _, name := range Live() {
		t.Run(name, func(t *testing.T) {
			calc := build(t, name, nil)
			spec, _ := Lookup(name)
			expected := map[string]map[string]string{}
			for _, row := range probe(t, name) {
				expected[row["datetime"]] = row
			}
			for i, price := range prices {
				date := price["datetime"]
				calc.Add(market.Candle{Close: number(t, price["close"])})
				for _, line := range spec.Outputs {
					got, ok := calc.Value(line)
					if ok != (i+1 >= first[name]) {
						t.Fatalf("%s ready=%v on candle %d", line, ok, i+1)
					}
					if row := expected[date]; row != nil {
						want := number(t, row[line])
						if math.IsNaN(got) || math.Abs(got-want) > 1e-6*math.Abs(want) {
							t.Errorf("%s %s got %.12g, want %.12g", date, line, got, want)
						}
					}
				}
				delete(expected, date)
			}
			if len(expected) != 0 {
				t.Fatalf("missing %d dates", len(expected))
			}
			replay := build(t, name, nil)
			saved := prices
			if name == "sma" || name == "bbands" || name == "roc" {
				saved = prices[len(prices)-first[name]:]
			}
			for _, price := range saved {
				replay.Add(market.Candle{Close: number(t, price["close"])})
			}
			for _, line := range spec.Outputs {
				got, ready := replay.Value(line)
				want, _ := calc.Value(line)
				if !ready || math.Float64bits(got) != math.Float64bits(want) {
					t.Errorf("%s replay changed bits", line)
				}
			}
		})
	}
}

func TestSeedsAndSeries(t *testing.T) {
	for key, want := range map[string]float64{"open": 1, "high": 4, "low": 0, "close": 2} {
		c := build(t, "sma", map[string]any{"series_type": key, "time_period": json.Number("1")})
		c.Add(market.Candle{Open: 1, High: 4, Low: 0, Close: 2})
		if got, ok := c.Value("sma"); !ok || got != want {
			t.Errorf("%s: %g, %v", key, got, ok)
		}
	}
	c := build(t, "macd", map[string]any{"fast_period": json.Number("2"), "slow_period": json.Number("3"), "signal_period": json.Number("3")})
	for _, x := range []float64{1, 2, 3, 4} {
		c.Add(market.Candle{Close: x})
	}
	for line, want := range map[string]float64{"macd": 0.5, "macd_signal": 0.25, "macd_hist": 0.25} {
		if got, ok := c.Value(line); !ok || got != want {
			t.Errorf("%s: %g, %v", line, got, ok)
		}
	}
	for _, name := range []string{"rsi", "roc"} {
		c := build(t, name, map[string]any{"time_period": json.Number("2")})
		for range 3 {
			c.Add(market.Candle{})
		}
		if v, ok := c.Value(name); v != 0 || ok != (name == "rsi") {
			t.Errorf("%s: %g, %v", name, v, ok)
		}
	}
}

func TestCatalog(t *testing.T) {
	if len(Names()) != 102 || !slices.IsSorted(Names()) || strings.Join(Live(), ",") != "bbands,ema,macd,roc,rsi,sma" {
		t.Fatal("unexpected catalog")
	}
	if _, ok := Lookup("acos"); ok {
		t.Fatal("disabled entry")
	}
	for _, name := range Names() {
		s, _ := Lookup(name)
		if _, err := s.Settings(nil); err != nil {
			t.Fatal(err)
		}
		if len(s.Outputs) == 0 {
			t.Errorf("%s has no line", name)
		}
	}
	for name, first := range map[string]string{"rsi": "rsi", "macd": "macd", "bbands": "upper_band", "stoch": "slow_k", "stochrsi": "k"} {
		s, _ := Lookup(name)
		if got, err := s.Output(""); got != first || err != nil {
			t.Errorf("%s without a line means %q, %v; want %q", name, got, err, first)
		}
	}
	if _, err := New("atr", nil); err == nil || !strings.Contains(err.Error(), "bbands, ema") {
		t.Fatal(err)
	}
	for name, want := range map[string]int{"rsi": 250, "ema": 250, "macd": 260, "roc": 10, "sma": 9, "bbands": 20} {
		spec, _ := Lookup(name)
		p, err := spec.Settings(nil)
		if err != nil || Warmup(name, p) != want {
			t.Errorf("%s: %v, %v", name, p, err)
		}
	}
	if Warmup("ema", Params{"time_period": "800"}) != 4900 {
		t.Fatal("warmup cap")
	}
}

func TestSettings(t *testing.T) {
	s, _ := Lookup("bbands")
	p, err := s.Settings(map[string]any{"series_type": "High", "time_period": json.Number("3.0"), "ma_type": "ema"})
	if err != nil || p["series_type"] != "high" || p["time_period"] != "3" || p["sd"] != "2" {
		t.Fatal(p, err)
	}
	if _, err := New("bbands", p); err == nil || err.Error() != "ma_type EMA is not available on live rules; use SMA" {
		t.Fatal(err)
	}
	for key, values := range map[string][]any{
		"time_period": {"14", nil, true, json.Number("1.1"), json.Number("0"), json.Number("801")},
		"sd":          {"2", json.Number("0"), json.Number("51"), json.Number("NaN"), json.Number("Inf")},
		"series_type": {"wrong", false}, "typo": {true},
	} {
		for _, v := range values {
			if _, err := s.Settings(map[string]any{key: v}); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s=%v: %v", key, v, err)
			}
		}
	}
	if _, err := s.Settings(map[string]any{"time_period": json.Number("0")}); err == nil || err.Error() != "time_period must be a whole number from 1 to 800, got 0" {
		t.Fatal(err)
	}
	if _, err := s.Output("bad"); err == nil || !strings.Contains(err.Error(), "middle_band") {
		t.Fatal(err)
	}
}
