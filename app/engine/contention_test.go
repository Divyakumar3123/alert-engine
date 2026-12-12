package engine

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// Each request is a complete dip and recovery at the same feed timestamp.
// The execution order can vary, but every valid request earns one alert per
// rule, and no reader may see part of one request's fan-out.
func TestHundredsOfTradersOnOneSymbol(t *testing.T) {
	const traders, perTrader, bursts = 200, 10, 4
	b := newBench(t)
	owners := make(map[string]string)
	users := make([]string, traders)
	var writers sync.WaitGroup
	for i := range users {
		user := fmt.Sprintf("desk/%d", i)
		users[i] = user
		for j := range perTrader {
			made := start.Add(time.Duration(i*perTrader+j) * time.Millisecond)
			r, err := rule.New(user, []byte(`{"symbols":["EVAL:HOT","EVAL:HOT"],"condition":{"left":{"price":{}},"op":"crosses_above","right":{"value":100}}}`), made)
			if err != nil {
				t.Fatal(err)
			}
			owners[r.ID] = user
			writers.Go(func() {
				if err := b.Add(t.Context(), r); err != nil {
					t.Errorf("add: %v", err)
				}
			})
		}
	}
	writers.Wait()
	if len(owners) != traders*perTrader {
		t.Fatal("rule IDs collided")
	}
	cold := b.add("EVAL:COLD", compare(price, "gt", `{"value":0}`))
	raceBatchesAndPolls(t, b, users[:8], perTrader, bursts)
	if got := b.fired(cold); got != "" {
		t.Fatalf("unrelated symbol fired: %s", got)
	}
	before := checkFanout(t, b, users, owners, perTrader, bursts)
	b.restart()
	b.feed("EVAL:HOT", start, 110) // still above, no new crossing
	after := checkFanout(t, b, users, owners, perTrader, bursts)
	for id := range before {
		if !after[id] {
			t.Fatalf("lost or replaced alert %s after restart", id)
		}
	}
}

func raceBatchesAndPolls(t *testing.T, b *bench, readers []string, width, bursts int) {
	t.Helper()
	gate := make(chan struct{})
	var work sync.WaitGroup
	for i := range 2 * bursts {
		work.Go(func() {
			<-gate
			ticks := []market.Tick{
				{Symbol: "EVAL:HOT", Time: start, Price: 99},
				{Symbol: "EVAL:HOT", Time: start, Price: 101 + float64(i)},
			}
			bad := i >= bursts
			if bad {
				ticks = append(ticks, market.Tick{Symbol: "EVAL:HOT", Time: start.Add(-time.Nanosecond), Price: 98})
			}
			err := b.Eval(t.Context(), ticks)
			var order *OrderError
			if (!bad && err != nil) || (bad && (!errors.As(err, &order) || order.Index != 2)) {
				t.Errorf("batch %d (bad=%v): %v", i, bad, err)
			}
		})
	}
	for _, user := range readers {
		work.Go(func() {
			<-gate
			last := 0
			for range 10 {
				alerts, err := readAlerts(b.alerts, user)
				if err != nil || len(alerts) < last || len(alerts)%width != 0 || len(alerts) > width*bursts {
					t.Errorf("%s saw %d then %d alerts: %v", user, last, len(alerts), err)
					return
				}
				last = len(alerts)
			}
		})
	}
	close(gate)
	work.Wait()
}

func checkFanout(t *testing.T, b *bench, users []string, owners map[string]string, width, bursts int) map[string]bool {
	t.Helper()
	ids := make(map[string]bool)
	for _, user := range users {
		alerts, err := readAlerts(b.alerts, user)
		if err != nil || len(alerts) != width*bursts {
			t.Fatalf("%s got %d alerts, want %d: %v", user, len(alerts), width*bursts, err)
		}
		type firing struct {
			rule  string
			price float64
		}
		seen := make(map[firing]bool)
		for _, a := range alerts {
			key := firing{a.RuleID, a.Values["price"]}
			if a.ID == "" || ids[a.ID] || seen[key] || owners[a.RuleID] != user || a.Symbol != "EVAL:HOT" ||
				key.price < 101 || key.price >= 101+float64(bursts) || !a.Triggered.Equal(start) {
				t.Fatalf("duplicate, leaked, or unexpected alert for %s: %+v", user, a)
			}
			ids[a.ID], seen[key] = true, true
		}
	}
	return ids
}

// Competing writers advance different clocks in opposite directions. Either
// request may win, but the losing request must never partly advance a symbol.
func TestConcurrentBatchesHaveOneConsistentWinner(t *testing.T) {
	b := newBench(t)
	b.add("EVAL:A EVAL:B", compare(price, "gt", `{"value":0}`))
	gate := make(chan struct{})
	result := make(chan error, 2)
	for i := range 2 {
		go func() {
			<-gate
			result <- b.Eval(t.Context(), []market.Tick{
				{Symbol: "EVAL:A", Time: start.Add(time.Duration(i) * time.Second), Price: 10 + float64(i)},
				{Symbol: "EVAL:B", Time: start.Add(time.Duration(1-i) * time.Second), Price: 10 + float64(i)},
			})
		}()
	}
	close(gate)
	first, second := <-result, <-result
	var order *OrderError
	if (first == nil) == (second == nil) || !errors.As(errors.Join(first, second), &order) {
		t.Fatalf("want one commit and one out-of-order refusal, got %v and %v", first, second)
	}
	b.restart()
	got := b.all()
	if len(got) != 2 || got[0].Symbol != "EVAL:A" || got[1].Symbol != "EVAL:B" || got[0].Values["price"] != got[1].Values["price"] {
		t.Fatalf("torn batch: %+v", got)
	}
	for _, a := range got {
		b.feed(a.Symbol, a.Triggered, 0, 12) // a leaked later clock would reject this
	}
	if len(b.all()) != 4 {
		t.Fatal("each symbol should re-arm independently")
	}
}
