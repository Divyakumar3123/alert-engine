package twelvedata

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	perMessage = 400
	// Leave room for heartbeats within the 100 messages per minute limit.
	changesPerMinute = 93
)

type command struct {
	Action string            `json:"action"`
	Params map[string]string `json:"params,omitempty"`
}

func (f *Feed) writeLoop(ctx context.Context, conn *websocket.Conn) {
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	changes := time.NewTicker(250 * time.Millisecond)
	defer changes.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if !send(ctx, conn, command{Action: "heartbeat"}) {
				return
			}
		case <-changes.C:
			for _, cmd := range f.commands(time.Now()) {
				if !send(ctx, conn, cmd) {
					return
				}
			}
		}
	}
}

func send(ctx context.Context, conn *websocket.Conn, cmd command) bool {
	data, err := json.Marshal(cmd)
	if err != nil {
		return false
	}
	write, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return conn.Write(write, websocket.MessageText, data) == nil
}

// Reserve places before writing. A confirmed symbol keeps its place until removal is acknowledged.
func (f *Feed) commands(now time.Time) []command {
	f.mu.Lock()
	defer f.mu.Unlock()
	expired := func(_ string, sent time.Time) bool { return now.Sub(sent) >= 30*time.Second }
	maps.DeleteFunc(f.pending, expired)
	maps.DeleteFunc(f.removing, expired)
	for len(f.sent) > 0 && now.Sub(f.sent[0]) >= time.Minute {
		f.sent = f.sent[1:]
	}
	if len(f.sent) >= changesPerMinute {
		return nil
	}
	var commands []command
	queue := func(action string, symbols []string, inFlight map[string]time.Time) {
		for len(symbols) > 0 && len(f.sent) < changesPerMinute {
			n := min(len(symbols), perMessage)
			for _, s := range symbols[:n] {
				inFlight[s] = now
			}
			params := map[string]string{"symbols": strings.Join(symbols[:n], ",")}
			commands = append(commands, command{Action: action, Params: params})
			f.sent = append(f.sent, now)
			symbols = symbols[n:]
		}
	}
	var remove, add []string
	for s := range f.confirmed {
		if _, removing := f.removing[s]; !f.wants[s] && !removing {
			remove = append(remove, s)
		}
	}
	slices.Sort(remove)
	queue("unsubscribe", remove, f.removing)
	free := f.cfg.MaxSymbols - len(f.confirmed) - len(f.pending)
	for s, until := range f.refused {
		if !now.Before(until) {
			delete(f.refused, s)
		}
	}
	for _, s := range f.wanted {
		if len(add) >= free {
			break
		}
		_, pending := f.pending[s]
		if f.confirmed[s] || pending || now.Before(f.refused[s]) || now.Before(f.creditWait[s]) {
			continue
		}
		add = append(add, s)
	}
	queue("subscribe", add, f.pending)
	return commands
}

type subscription struct {
	Symbol   string `json:"symbol"`
	Exchange string `json:"exchange"`
}

func (f *Feed) acknowledge(msg message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if msg.Event == "unsubscribe-status" {
		for _, item := range msg.Success {
			delete(f.confirmed, item.Symbol)
			delete(f.removing, item.Symbol)
			clear(f.creditWait)
		}
		for _, item := range msg.Fails {
			delete(f.removing, item.Symbol)
		}
		return
	}
	for _, item := range msg.Success {
		s := item.Symbol
		if _, pending := f.pending[s]; pending {
			delete(f.pending, s)
			f.confirmed[s] = true
			delete(f.refused, s)
			delete(f.creditWait, s)
		}
	}
	for _, item := range msg.Fails {
		s := item.Symbol
		if _, pending := f.pending[s]; f.confirmed[s] || !pending {
			continue
		}
		delete(f.pending, s)
		if item.Exchange == "" {
			f.refused[s] = time.Now().Add(10 * time.Minute)
		} else {
			f.creditWait[s] = time.Now().Add(time.Minute)
		}
	}
}
