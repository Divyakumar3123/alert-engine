package daily

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

type factsKey struct{ endpoint, symbol string }

// facts is a company endpoint's reply for one symbol. ready is closed when it is there, so many who ask at the same time wait for
// one call. The reply is kept as text, which is far smaller than the values in it.
type facts struct {
	ready chan struct{}
	got   rule.Facts
	until time.Time
}

const factsFor = 20 * time.Hour // the task allows a day

// old tells whether it must be read again. One that is still being read is not old.
func (f *facts) old(now time.Time) bool {
	select {
	case <-f.ready:
		return !now.Before(f.until)
	default:
		return false
	}
}

// Facts reads an endpoint that describes one company. Each symbol is one call.
func (w window) Facts(ctx context.Context, endpoint string, symbols []string) map[string]rule.Facts {
	candles := w.candles(ctx, symbols)
	found := make(map[string]rule.Facts, len(symbols))
	var mu sync.Mutex
	put := func(symbol string, got rule.Facts) {
		mu.Lock()
		defer mu.Unlock()
		found[symbol] = got
	}
	var all sync.WaitGroup
	for _, symbol := range symbols {
		if c := candles[symbol]; c == nil || endpoint == "earnings" && c.kind == "ETF" {
			// The task says a fund has no earnings, although the API returns rows for some of them.
			put(symbol, rule.Facts{})
			continue
		}
		all.Go(func() {
			put(symbol, w.company(ctx, endpoint, symbol))
		})
	}
	all.Wait()
	return found
}

func (d *Data) company(ctx context.Context, endpoint, symbol string) rule.Facts {
	key := factsKey{endpoint, symbol}
	d.mu.Lock()
	f := d.facts[key]
	if f == nil || f.old(d.now()) {
		f = &facts{ready: make(chan struct{})}
		d.facts[key] = f
		go d.fetch(context.WithoutCancel(ctx), key, f) // others may wait for it too
	}
	d.mu.Unlock()
	select {
	case <-f.ready:
		return f.got
	case <-ctx.Done():
		return rule.Facts{Err: ctx.Err()}
	}
}

func (d *Data) fetch(ctx context.Context, key factsKey, f *facts) {
	defer close(f.ready)
	reply, err := d.provider.Object(ctx, key.endpoint, url.Values{"symbol": {key.symbol}})
	if err == nil {
		f.got.Reply, err = json.Marshal(reply)
	}
	switch {
	case errors.Is(err, twelvedata.ErrNoData):
		f.until = d.now().Add(factsFor)
	case err != nil:
		f.got.Err, f.until = err, d.now().Add(failedFor)
	default:
		f.until = d.now().Add(factsFor)
	}
}
