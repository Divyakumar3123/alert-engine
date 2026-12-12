package engine

import (
	"context"
	"fmt"
	"maps"
	"math/rand"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

func TestRandomEvalBatchingAndRestarts(t *testing.T) {
	whole, cut, restarted := newBench(t), newBench(t), newBench(t)
	symbols := []string{"EVAL:A", "EVAL:B", "EVAL:C"}
	addRandomRules(t, symbols, whole, cut, restarted)
	ticks := randomTicks(symbols)
	if err := whole.Eval(context.Background(), ticks); err != nil {
		t.Fatal(err)
	}
	want := whole.all()
	if len(want) == 0 {
		t.Fatal("random rules never fired")
	}
	replayInBatches(t, cut, ticks, false)
	checkAlertOrder(t, "batches", cut.all(), want)
	replayInBatches(t, restarted, ticks, true)
	checkAlertOrder(t, "restarts", restarted.all(), want)
	t.Logf("%d ticks produced %d matching alerts in each run", len(ticks), len(want))
}

func addRandomRules(t *testing.T, symbols []string, runs ...*bench) {
	t.Helper()
	templates := newBench(t)
	rng := rand.New(rand.NewSource(123))
	ops := []string{"gt", "gte", "lt", "lte", "crosses_above", "crosses_below"}
	for i := range 24 {
		order := rng.Perm(len(symbols))
		names := symbols[order[0]]
		if rng.Intn(2) == 0 {
			names += " " + symbols[order[1]]
		}
		// Rotate the first operator so even the simple rules exercise all six.
		condition := randomComparison(rng, ops[i%len(ops)])
		if i >= len(ops) {
			outer, inner := "any", "all"
			if rng.Intn(2) == 0 {
				outer, inner = inner, outer
			}
			left := randomComparison(rng, ops[rng.Intn(len(ops))])
			right := randomComparison(rng, ops[rng.Intn(len(ops))])
			condition = fmt.Sprintf(`{%q:[%s,{%q:[%s,%s]}]}`, outer, condition, inner, left, right)
		}
		// Fixed IDs make the seed reproducible. Nonmonotonic IDs are covered separately.
		r := *templates.add(names, condition)
		r.ID = fmt.Sprintf("r_%016d", i)
		for _, b := range runs {
			if err := b.Add(context.Background(), &r); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestRestartPreservesOrderOfSimultaneousAlerts(t *testing.T) {
	templates, b := newBench(t), newBench(t)
	// Reproduce two rules whose IDs sort in the opposite order to their creation.
	for i, id := range []string{"r_0000000000000002", "r_0000000000000001"} {
		r := *templates.add("EVAL:A", compare(price, "gt", fmt.Sprintf(`{"value":%d}`, 10+i)))
		r.ID = id
		if err := b.Add(context.Background(), &r); err != nil {
			t.Fatal(err)
		}
	}
	b.feed("EVAL:A", start, 12, 9)
	b.restart()
	b.feed("EVAL:A", start.Add(time.Minute), 12)
	got := b.all()
	if len(got) != 4 || got[0].RuleID != got[2].RuleID || got[1].RuleID != got[3].RuleID {
		t.Fatalf("want the same two rules in the same order after restart, got %+v", got)
	}
}

func randomComparison(rng *rand.Rand, op string) string {
	left, right := price, fmt.Sprintf(`{"value":%d}`, 98+rng.Intn(5))
	if rng.Intn(3) != 0 {
		line := indicatorLines[rng.Intn(len(indicatorLines))]
		interval := []string{"1min", "5min", "1h"}[rng.Intn(3)]
		indicator := indicatorOperand(line, interval)
		switch line {
		case "rsi":
			left, right = indicator, `{"value":50}`
		case "roc", "macd", "macd_hist", "macd_signal":
			left, right = indicator, `{"value":0}`
		default:
			right = indicator
		}
	}
	if rng.Intn(4) == 0 {
		left, right = right, left
	}
	return compare(left, op, right)
}

func randomTicks(symbols []string) []market.Tick {
	rng := rand.New(rand.NewSource(456))
	gaps := []time.Duration{0, time.Millisecond, time.Second, 15 * time.Second, 59 * time.Second, 2 * time.Minute}
	at := start
	ticks := make([]market.Tick, 900)
	for i := range ticks {
		at = at.Add(gaps[rng.Intn(len(gaps))])
		ticks[i] = market.Tick{
			Symbol: symbols[rng.Intn(len(symbols))],
			Time:   at,
			Price:  96 + float64(rng.Intn(33))/4,
		}
	}
	return ticks
}

func replayInBatches(t *testing.T, b *bench, ticks []market.Tick, restart bool) {
	t.Helper()
	cuts := rand.New(rand.NewSource(789))
	for offset := 0; offset < len(ticks); {
		end := min(offset+1+cuts.Intn(75), len(ticks))
		if err := b.Eval(context.Background(), ticks[offset:end]); err != nil {
			t.Fatalf("ticks[%d:%d]: %v", offset, end, err)
		}
		if restart && end < len(ticks) {
			b.restart()
		}
		offset = end
	}
}

func checkAlertOrder(t *testing.T, run string, got, want []savedAlert) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got %d alerts, want %d", run, len(got), len(want))
	}
	for i, a := range got {
		w := want[i]
		if a.RuleID != w.RuleID || a.Symbol != w.Symbol || !a.Triggered.Equal(w.Triggered) || a.ID != w.ID || !maps.Equal(a.Values, w.Values) {
			t.Fatalf("%s: alert %d: got %+v, want %+v", run, i, a, w)
		}
	}
}
