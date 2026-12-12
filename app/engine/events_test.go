package engine

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/rule"
)

const newsCame = `{"left": {"news": {}}, "op": "gt", "right": {"value": 0}}`

// news is an event with the values of the rule's operands, in their order.
func news(id string, at time.Time, now ...float64) Event {
	return Event{ID: id, Headline: "about " + id, Moment: Moment{At: at, Before: frame(now...), Now: frame(now...)}}
}

func frame(values ...float64) rule.Frame {
	var f rule.Frame
	for _, v := range values {
		f = append(f, rule.Known(v))
	}
	return f
}

func (b *bench) happened(r *rule.Rule, symbol string, events ...Event) {
	b.t.Helper()
	if err := b.Happened(b.t.Context(), r.ID, map[string][]Event{symbol: events}); err != nil {
		b.t.Fatal(err)
	}
}

// reasons lists the trader's alerts as "symbol: headline", or the date when no news made them fire.
func (b *bench) reasons() []string {
	var list []string
	for _, a := range b.all() {
		reason := a.Headline
		if reason == "" {
			reason = a.Triggered.Format(time.DateOnly)
		}
		list = append(list, a.Symbol+": "+reason)
	}
	return list
}

func TestFirstListFiresOnlyForNewsAfterRuleCreation(t *testing.T) {
	b := newBench(t)
	r := b.add("AAPL", newsCame)
	for range 2 {
		b.happened(r, "AAPL", news("old", r.Created.Add(-time.Minute), 1),
			news("at creation", r.Created, 1), news("new", r.Created.Add(time.Minute), 1))
	}
	if got := b.reasons(); !slices.Equal(got, []string{"AAPL: about new"}) {
		t.Fatalf("want just the new headline once, got %q", got)
	}
}

func TestEachPieceOfNewsFiresOnce(t *testing.T) {
	b := newBench(t)
	r := b.add("AAPL MSFT", newsCame)
	now := r.Created
	b.happened(r, "AAPL", news("old", now, 1)) // what is there when the rule is made
	b.happened(r, "MSFT")                      // nothing yet
	for range 2 {                              // the same list comes again
		b.happened(r, "AAPL", news("old", now, 1), news("a", now, 1), news("b", now, 1)) // two in the same second
	}
	b.happened(r, "MSFT", news("a", now, 1))
	b.restart()
	b.happened(r, "AAPL", news("ancient", now.AddDate(0, 0, -9), 1), news("a", now, 1), news("b", now, 1), news("c", now, 1))

	want := []string{"AAPL: about a", "AAPL: about b", "MSFT: about a", "AAPL: about c"}
	if got := b.reasons(); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestNewsWithOtherConditions(t *testing.T) {
	b := newBench(t)
	r := b.add("AAPL", `{"all": [`+newsCame+`, {"left": {"price": {}}, "op": "gt", "right": {"value": 100}}]}`)
	now := time.Now()
	b.happened(r, "AAPL")
	b.happened(r, "AAPL", news("low", now, 1, 99))
	b.happened(r, "AAPL", news("low", now, 1, 101), news("high", now, 1, 101))
	if got, want := b.reasons(), []string{"AAPL: about high"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q: news counts only at the moment it comes", got, want)
	}
	if got := fmt.Sprint(b.all()[0].Values); got != "map[news:1 price:101]" {
		t.Errorf("values are %s", got)
	}
}

// A rule can wait for news and for a price. Neither may hide the other.
func TestNewsLeavesTheStateOfCandles(t *testing.T) {
	b := newBench(t)
	r := b.add("AAPL", `{"any": [`+newsCame+`, {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 100}}]}`)
	now := time.Now()
	candles := func(firstDay int, closes ...float64) {
		var moments []Moment
		for i := 1; i < len(closes); i++ {
			at := time.Date(2026, 12, firstDay+i-1, 0, 0, 0, 0, time.UTC)
			moments = append(moments, Moment{At: at, Before: frame(0, closes[i-1]), Now: frame(0, closes[i])})
		}
		if err := b.Advance(t.Context(), r.ID, map[string][]Moment{"AAPL": moments}); err != nil {
			t.Fatal(err)
		}
	}
	b.happened(r, "AAPL")
	b.happened(r, "AAPL", news("a", now, 1, 102))
	candles(8, 99, 101, 102) // crossed on the 8th, before the rule was made
	candles(10, 102, 99)
	b.happened(r, "AAPL", news("a", now, 1, 99), news("b", now, 1, 99))
	candles(11, 99, 101)

	want := []string{"AAPL: about a", "AAPL: about b", "AAPL: 2026-12-11"}
	if got := b.reasons(); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
