package live

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
)

func historyWorker(t *testing.T, serve http.HandlerFunc) *Worker {
	t.Helper()
	server := httptest.NewServer(serve)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	log := slog.New(slog.DiscardHandler)
	cfg := twelvedata.Config{RESTURL: server.URL, Key: "test-key"}
	return &Worker{ctx: ctx, client: twelvedata.NewClient(cfg, log), log: log}
}

func TestHistoryForEngineIsOldestFirst(t *testing.T) {
	w := historyWorker(t, func(out http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/time_series" || q.Get("symbol") != "BTC/USD" || q.Get("interval") != "5min" ||
			q.Get("timezone") != "UTC" || q.Get("outputsize") != "1000" {
			t.Errorf("unexpected history request %s", r.URL)
		}
		_, _ = io.WriteString(out, `{"values":[
			{"datetime":"2026-12-12 15:05:00","open":"11","high":"14","low":"9","close":"13"},
			{"datetime":"2026-12-12 15:00:00","open":"10","high":"12","low":"8","close":"11"}
		]}`)
	})
	got, err := w.history(engine.HistoryRequest{Symbol: "BTC/USD", Interval: "5min", Candles: 301})
	start := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	want := []market.Candle{
		{Start: start, Open: 10, High: 12, Low: 8, Close: 11},
		{Start: start.Add(5 * time.Minute), Open: 11, High: 14, Low: 9, Close: 13},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("history = %+v, %v, want %+v", got, err, want)
	}
}

func TestUnknownSymbolEndsHistoryWithNoCandles(t *testing.T) {
	w := historyWorker(t, func(out http.ResponseWriter, r *http.Request) {
		out.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(out, `{"status":"error","code":404,"message":"missing BAD"}`)
	})
	got, err := w.history(engine.HistoryRequest{Symbol: "BAD", Interval: "1min", Candles: 10})
	if err != nil || len(got) != 0 || w.client.Credits().Total != 1 {
		t.Fatalf("got %v, %v after %d calls, want empty history without retry", got, err, w.client.Credits().Total)
	}
}

func TestLoadHistoryRetriesAfterFailure(t *testing.T) {
	calls := make(chan string, 2)
	w := historyWorker(t, func(out http.ResponseWriter, r *http.Request) {
		calls <- r.URL.Query().Get("symbol")
		// A bad candle in a successful response forces the worker itself to retry.
		_, _ = io.WriteString(out, `{"values":[{"datetime":"bad time","close":"10"}]}`)
	})
	w.LoadHistory(engine.HistoryRequest{Symbol: "ABC", Interval: "1min", Candles: 10})
	for attempt := 1; attempt <= 2; attempt++ {
		select {
		case symbol := <-calls:
			if symbol != "ABC" {
				t.Fatalf("attempt %d requested %q, want ABC", attempt, symbol)
			}
		case <-w.ctx.Done():
			t.Fatalf("missing history attempt %d", attempt)
		}
	}
}

func TestConcurrentHistorySharesOneCall(t *testing.T) {
	w := historyWorker(t, func(out http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("symbol") != "A,B" || q.Get("outputsize") != "300" {
			t.Errorf("want one batch for A and B, got %s", r.URL)
		}
		_, _ = io.WriteString(out, `{
			"A":{"values":[{"datetime":"2026-12-12 15:00:00","close":"10"}]},
			"B":{"values":[{"datetime":"2026-12-12 15:00:00","close":"20"}]}
		}`)
	})
	start := make(chan struct{})
	var group sync.WaitGroup
	for _, tc := range []struct {
		symbol  string
		candles int
		close   float64
	}{{"A", 14, 10}, {"B", 300, 20}} {
		group.Go(func() {
			<-start
			got, err := w.history(engine.HistoryRequest{Symbol: tc.symbol, Interval: "1min", Candles: tc.candles})
			if err != nil || len(got) != 1 || got[0].Close != tc.close {
				t.Errorf("%s got %v, %v, want one close of %g", tc.symbol, got, err, tc.close)
			}
		})
	}
	close(start)
	group.Wait()
	if got := w.client.Credits().Total; got != 1 {
		t.Fatalf("got %d calls, want 1", got)
	}
}
