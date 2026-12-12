package twelvedata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/coder/websocket"
)

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for feed")
	}
	var zero T
	return zero
}

func startFeed(t *testing.T, h Handlers, symbols ...string) (*Feed, <-chan *websocket.Conn) {
	t.Helper()
	peers := make(chan *websocket.Conn, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apikey") != "feed-key" {
			t.Error("missing key")
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		peers <- conn
	}))
	t.Cleanup(srv.Close)
	f := NewFeed(Config{Key: "feed-key", WebSocketURL: "ws" + strings.TrimPrefix(srv.URL, "http")}, h, slog.New(slog.NewTextHandler(io.Discard, nil)))
	f.Follow(symbols)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan bool, 1)
	go func() { f.Run(ctx); done <- true }()
	t.Cleanup(func() { cancel(); receive(t, done) })
	return f, peers
}

func readChange(t *testing.T, conn *websocket.Conn, action string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var cmd command
	if err := json.Unmarshal(data, &cmd); err != nil {
		t.Fatal(err)
	}
	if cmd.Action != action {
		t.Fatalf("got %s want %s", cmd.Action, action)
	}
	symbols := strings.Split(cmd.Params["symbols"], ",")
	if len(symbols) > 400 {
		t.Fatal("too many in one command", len(symbols))
	}
	return symbols
}

func writeMessage(t *testing.T, conn *websocket.Conn, data string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, []byte(data)); err != nil {
		t.Fatal(err)
	}
}

func acknowledge(t *testing.T, conn *websocket.Conn, action string, symbols []string) {
	t.Helper()
	var success []subscription
	for _, s := range symbols {
		success = append(success, subscription{Symbol: s, Exchange: "Test"})
	}
	data, err := json.Marshal(message{Event: action + "-status", Success: success})
	if err != nil {
		t.Fatal(err)
	}
	writeMessage(t, conn, string(data))
}

func closePeer(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	if err := conn.CloseNow(); err != nil {
		t.Log("peer closed:", err)
	}
}

func TestFollowAndReconnect(t *testing.T) {
	events := make(chan string, 10)
	f, peers := startFeed(t, Handlers{
		Connected: func() { events <- "connected" },
		Tick: func(tick market.Tick) {
			if time.Since(tick.Arrived) > time.Minute {
				t.Errorf("arrived at %s", tick.Arrived)
			}
			events <- fmt.Sprintf("%s:%g:%d", tick.Symbol, tick.Price, tick.Time.Unix())
		},
	}, "A")
	peer := receive(t, peers)
	f.Follow([]string{"A", "temporary"})
	f.Follow([]string{"B", "A", "BAD", "B"})
	if got := readChange(t, peer, "subscribe"); !slices.Equal(got, []string{"A", "B", "BAD"}) {
		t.Fatal(got)
	}
	writeMessage(t, peer, `{"event":"subscribe-status","success":[{"symbol":"A"}],"fails":[{"symbol":"BAD"}]}`)
	writeMessage(t, peer, `{"event":"subscribe-status","success":[{"symbol":"B"}],"fails":[{"symbol":"A","exchange":"Test"}]}`)
	writeMessage(t, peer, `invalid`)
	writeMessage(t, peer, `{"event":"price","symbol":"A"}`)
	writeMessage(t, peer, `{"event":"unknown"}`)
	writeMessage(t, peer, `{"event":"price","symbol":"A","price":3.14,"timestamp":101}`)
	writeMessage(t, peer, `{"event":"price","symbol":"A","price":4,"timestamp":101}`)
	for _, want := range []string{"connected", "A:3.14:101", "A:4:101"} {
		if got := receive(t, events); got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	}
	status := f.Status()
	if !status.Connected || status.Since.IsZero() || status.Ticks != 2 || time.Since(status.LastTick) > time.Minute || !slices.Equal(status.Confirmed, []string{"A", "B"}) || !slices.Equal(status.Refused, []string{"BAD"}) {
		t.Fatal(status)
	}
	f.Follow([]string{"B", "BAD"})
	if got := readChange(t, peer, "unsubscribe"); !slices.Equal(got, []string{"A"}) {
		t.Fatal(got)
	}
	acknowledge(t, peer, "unsubscribe", []string{"A"})
	closePeer(t, peer)
	peer = receive(t, peers)
	defer closePeer(t, peer)
	if got := readChange(t, peer, "subscribe"); !slices.Equal(got, []string{"B"}) {
		t.Fatal(got)
	}
	acknowledge(t, peer, "subscribe", []string{"B"})
	writeMessage(t, peer, `{"event":"price","symbol":"B","price":2,"timestamp":102}`)
	if receive(t, events) != "connected" || receive(t, events) != "B:2:102" || f.Status().Reconnects != 1 {
		t.Fatal(f.Status())
	}
}

func TestFeedCapacity(t *testing.T) {
	symbols := make([]string, 502)
	for i := range symbols {
		symbols[i] = fmt.Sprintf("S%d", i)
	}
	f, peers := startFeed(t, Handlers{}, symbols...)
	conn := receive(t, peers)
	defer closePeer(t, conn)
	for _, want := range [][]string{symbols[:400], symbols[400:500]} {
		got := readChange(t, conn, "subscribe")
		if !slices.Equal(got, want) {
			t.Fatal(got)
		}
		acknowledge(t, conn, "subscribe", got)
	}
	eventually(t, func() bool { return len(f.Status().Confirmed) == 500 })
	if got := f.Status().Waiting; !slices.Equal(got, symbols[500:]) {
		t.Fatal(got)
	}
	next := slices.Clone(symbols[1:])
	slices.Reverse(next)
	f.Follow(next)
	got := readChange(t, conn, "unsubscribe")
	if !slices.Equal(got, symbols[:1]) {
		t.Fatal(got)
	}
	acknowledge(t, conn, "unsubscribe", got)
	added := readChange(t, conn, "subscribe")
	if !slices.Equal(added, symbols[500:501]) {
		t.Fatal(added)
	}
	acknowledge(t, conn, "subscribe", added)
	eventually(t, func() bool {
		return len(f.Status().Confirmed) == 500 && slices.Equal(f.Status().Waiting, symbols[501:])
	})
}

func TestRefusedRetry(t *testing.T) {
	f := NewFeed(Config{MaxSymbols: 1}, Handlers{}, nil)
	f.Follow([]string{"unknown", "next"})
	now := time.Now()
	first := f.commands(now)
	if len(first) != 1 || first[0].Params["symbols"] != "unknown" {
		t.Fatal(first)
	}
	f.acknowledge(message{Event: "subscribe-status", Fails: []subscription{{Symbol: "unknown"}}})
	next := f.commands(now.Add(time.Second))
	if len(next) != 1 || next[0].Params["symbols"] != "next" {
		t.Fatal(next)
	}
	f.Follow([]string{"unknown"})
	f.acknowledge(message{Event: "subscribe-status", Fails: []subscription{{Symbol: "next", Exchange: "Test"}}})
	if early := f.commands(now.Add(9 * time.Minute)); len(early) != 0 {
		t.Fatal(early)
	}
	retry := f.commands(now.Add(11 * time.Minute))
	if len(retry) != 1 || retry[0].Params["symbols"] != "unknown" {
		t.Fatal(retry)
	}
}
