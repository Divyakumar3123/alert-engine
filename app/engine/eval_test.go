package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestOnlyEvalSymbolsWithTicksSurviveTheirLastRule(t *testing.T) {
	b := newBench(t)
	symbols := make([]string, 100)
	for i := range symbols {
		symbols[i] = fmt.Sprintf("EVAL:X%d", i)
	}
	r := b.add(strings.Join(symbols, " "), compare(price, "gt", `{"value":1}`))
	b.feed(symbols[0], start, 1)
	if err := b.Remove(t.Context(), "trader", r.ID); err != nil {
		t.Fatal(err)
	}
	if len(b.symbols) != 1 || b.symbols[symbols[0]] == nil {
		t.Fatalf("want only %s after deletion, kept %d symbols", symbols[0], len(b.symbols))
	}
}

func TestAResultTooLargeForANumberDoesNotExist(t *testing.T) {
	b := newBench(t)
	average := `{"indicator":{"name":"sma","interval":"1min","time_period":2}}`
	r := b.add("EVAL:SMA", compare(average, "gt", `{"value":0}`))
	for i := range 3 {
		b.feed("EVAL:SMA", start.Add(time.Duration(i)*time.Minute), 1e308) // two of them add up to infinity
	}
	if got := b.fired(r); got != "" {
		t.Fatalf("an average that is not a number fired at %q", got)
	}
}
