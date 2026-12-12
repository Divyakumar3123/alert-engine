package twelvedata

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/coder/websocket"
)

type message struct {
	Event     string         `json:"event"`
	Symbol    string         `json:"symbol"`
	Timestamp *int64         `json:"timestamp"`
	Price     *float64       `json:"price"`
	Success   []subscription `json:"success"`
	Fails     []subscription `json:"fails"`
}

func (f *Feed) readLoop(ctx context.Context, conn *websocket.Conn) {
	var lastWarning time.Time
	for ctx.Err() == nil {
		read, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, data, err := conn.Read(read)
		cancel()
		if err != nil {
			return
		}
		var msg message
		if err := json.Unmarshal(data, &msg); err != nil || msg.Event == "" || (msg.Event == "price" && (msg.Symbol == "" || msg.Price == nil || msg.Timestamp == nil)) {
			if time.Since(lastWarning) >= time.Minute {
				f.log.Warn("skipping malformed price feed message")
				lastWarning = time.Now()
			}
			continue
		}
		switch msg.Event {
		case "subscribe-status", "unsubscribe-status":
			f.acknowledge(msg)
		case "price":
			tick := market.Tick{Symbol: msg.Symbol, Time: time.Unix(*msg.Timestamp, 0).UTC(), Price: *msg.Price}
			f.mu.Lock()
			wanted := f.wants[tick.Symbol]
			if wanted {
				f.status.Ticks++
				f.status.LastTick = tick.Time
				// A price is the best proof of a subscription, also when its answer was lost or said "already subscribed".
				f.confirmed[tick.Symbol] = true
				delete(f.pending, tick.Symbol)
				delete(f.creditWait, tick.Symbol)
			}
			f.mu.Unlock()
			if wanted && f.handlers.Tick != nil {
				f.handlers.Tick(tick)
			}
		}
	}
}
