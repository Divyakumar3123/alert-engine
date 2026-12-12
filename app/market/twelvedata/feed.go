package twelvedata

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"sync"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/coder/websocket"
)

type Handlers struct {
	Connected func()
	Tick      func(market.Tick)
}

type Status struct {
	Connected  bool
	Since      time.Time
	Confirmed  []string
	Waiting    []string
	Refused    []string
	Reconnects uint64
	Ticks      uint64
	LastTick   time.Time
}

type Feed struct {
	cfg      Config
	handlers Handlers
	log      *slog.Logger

	mu         sync.Mutex
	status     Status
	wanted     []string
	wants      map[string]bool
	confirmed  map[string]bool
	pending    map[string]time.Time
	removing   map[string]time.Time
	refused    map[string]time.Time
	creditWait map[string]time.Time
	sent       []time.Time
}

func NewFeed(cfg Config, h Handlers, log *slog.Logger) *Feed {
	if cfg.WebSocketURL == "" {
		cfg.WebSocketURL = "wss://ws.twelvedata.com/v1/quotes/price"
	}
	if cfg.MaxSymbols <= 0 {
		cfg.MaxSymbols = 500
	}
	if log == nil {
		log = slog.Default()
	}
	return &Feed{
		cfg: cfg, handlers: h, log: log,
		wants:      make(map[string]bool),
		confirmed:  make(map[string]bool),
		pending:    make(map[string]time.Time),
		removing:   make(map[string]time.Time),
		refused:    make(map[string]time.Time),
		creditWait: make(map[string]time.Time),
	}
}

// Follow replaces the desired set without changing the priority of retained symbols.
func (f *Feed) Follow(symbols []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	desired := make(map[string]bool, len(symbols))
	for _, s := range symbols {
		if s != "" {
			desired[s] = true
		}
	}
	keep := f.wanted[:0]
	for _, s := range f.wanted {
		if desired[s] {
			keep = append(keep, s)
		}
	}
	for _, s := range symbols {
		if desired[s] && !f.wants[s] {
			keep = append(keep, s)
			f.wants[s] = true
		}
	}
	f.wanted = keep
	f.wants = desired
}

func (f *Feed) Status() Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	status := f.status
	for _, s := range f.wanted {
		switch {
		case f.confirmed[s]:
			status.Confirmed = append(status.Confirmed, s)
		case !f.refused[s].IsZero():
			status.Refused = append(status.Refused, s)
		default:
			status.Waiting = append(status.Waiting, s)
		}
	}
	return status
}

func (f *Feed) Run(ctx context.Context) {
	u, err := url.Parse(f.cfg.WebSocketURL)
	if err != nil {
		f.log.Error("invalid WebSocketURL")
		return
	}
	query := u.Query()
	query.Set("apikey", f.cfg.Key)
	u.RawQuery = query.Encode()
	delay := 500 * time.Millisecond
	connectedBefore := false
	for ctx.Err() == nil {
		dial, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, resp, err := websocket.Dial(dial, u.String(), nil)
		cancel()
		if err == nil {
			start := time.Now()
			f.mu.Lock()
			f.status.Connected = true
			f.status.Since = start
			if connectedBefore {
				f.status.Reconnects++
			}
			connectedBefore = true
			f.mu.Unlock()
			f.session(ctx, conn)
			f.mu.Lock()
			f.status.Connected = false
			f.status.Since = time.Time{}
			clear(f.confirmed)
			clear(f.pending)
			clear(f.removing)
			clear(f.creditWait)
			f.mu.Unlock()
			if time.Since(start) >= 10*time.Second {
				delay = 500 * time.Millisecond
			}
		} else if resp != nil {
			f.log.Warn("price feed handshake failed", "status", resp.StatusCode)
		}
		if ctx.Err() != nil {
			return
		}
		// Dial and close errors can contain the full authenticated URL.
		wait := min(3*time.Second, delay+rand.N(100*time.Millisecond))
		f.log.Warn("price feed disconnected", "retry_in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		delay = min(3*time.Second, 2*delay)
	}
}

func (f *Feed) session(parent context.Context, conn *websocket.Conn) {
	ctx, cancel := context.WithCancel(parent)
	conn.SetReadLimit(1 << 20)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		f.writeLoop(ctx, conn)
	}()
	if f.handlers.Connected != nil {
		f.handlers.Connected()
	}
	f.readLoop(ctx, conn)
	cancel()
	if err := conn.CloseNow(); err != nil && parent.Err() == nil {
		f.log.Debug("price feed socket already closed")
	}
	<-done
}
