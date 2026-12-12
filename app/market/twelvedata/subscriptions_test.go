package twelvedata

import (
	"testing"
	"time"
)

func checkCommand(t *testing.T, got []command, action, symbols string) {
	t.Helper()
	if len(got) != 1 || got[0].Action != action || got[0].Params["symbols"] != symbols {
		t.Fatalf("got %+v, want one %s for %s", got, action, symbols)
	}
}

func TestUnansweredSubscriptionReleasesDroppedSymbolAfter30Seconds(t *testing.T) {
	feed := NewFeed(Config{MaxSymbols: 2}, Handlers{}, nil)
	start := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	feed.Follow([]string{"BTC/USD", "AAPL"})
	checkCommand(t, feed.commands(start), "subscribe", "BTC/USD,AAPL")
	// Only BTC/USD is confirmed. AAPL is dropped while its reply is outstanding.
	feed.acknowledge(message{Event: "subscribe-status", Success: []subscription{{Symbol: "BTC/USD"}}})
	feed.Follow([]string{"BTC/USD", "ETH/USD"})
	if early := feed.commands(start.Add(29 * time.Second)); len(early) != 0 {
		t.Fatalf("released the slot too early: %+v", early)
	}
	checkCommand(t, feed.commands(start.Add(30*time.Second)), "subscribe", "ETH/USD")
}

func TestUnansweredChangesRetryAfter30Seconds(t *testing.T) {
	feed := NewFeed(Config{MaxSymbols: 1}, Handlers{}, nil)
	start := time.Now()
	feed.Follow([]string{"AAPL"})
	checkCommand(t, feed.commands(start), "subscribe", "AAPL")
	checkCommand(t, feed.commands(start.Add(30*time.Second)), "subscribe", "AAPL")
	if early := feed.commands(start.Add(31 * time.Second)); len(early) != 0 {
		t.Fatalf("retried again too early: %+v", early)
	}
	feed.acknowledge(message{Event: "subscribe-status", Success: []subscription{{Symbol: "AAPL"}}})
	feed.Follow([]string{"MSFT"})
	remove := start.Add(32 * time.Second)
	checkCommand(t, feed.commands(remove), "unsubscribe", "AAPL")
	if early := feed.commands(remove.Add(29 * time.Second)); len(early) != 0 {
		t.Fatalf("retried removal too early: %+v", early)
	}
	checkCommand(t, feed.commands(remove.Add(30*time.Second)), "unsubscribe", "AAPL")
	feed.acknowledge(message{Event: "unsubscribe-status", Success: []subscription{{Symbol: "AAPL"}}})
	checkCommand(t, feed.commands(remove.Add(31*time.Second)), "subscribe", "MSFT")
}

func TestRefusedRetry(t *testing.T) {
	f := NewFeed(Config{MaxSymbols: 1}, Handlers{}, nil)
	f.Follow([]string{"unknown", "next"})
	now := time.Now()
	checkCommand(t, f.commands(now), "subscribe", "unknown")
	f.acknowledge(message{Event: "subscribe-status", Fails: []subscription{{Symbol: "unknown"}}})
	checkCommand(t, f.commands(now.Add(time.Second)), "subscribe", "next")
	f.Follow([]string{"unknown"})
	f.acknowledge(message{Event: "subscribe-status", Fails: []subscription{{Symbol: "next", Exchange: "Test"}}})
	if early := f.commands(now.Add(9 * time.Minute)); len(early) != 0 {
		t.Fatal(early)
	}
	checkCommand(t, f.commands(now.Add(11*time.Minute)), "subscribe", "unknown")
}
