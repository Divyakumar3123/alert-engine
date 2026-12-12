// Package live connects the engine to the provider: live prices go in as ticks, and history for indicators comes when the
// engine asks for it.
package live

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
)

// Worker keeps the live feed running and fetches history.
type Worker struct {
	ctx    context.Context // of the whole program: a request for history has no caller that waits
	engine *engine.Engine
	client *twelvedata.Client
	feed   *twelvedata.Feed
	log    *slog.Logger
}

// NewWorker joins the engine to the provider. ctx ends the fetching of history.
func NewWorker(ctx context.Context, cfg twelvedata.Config, client *twelvedata.Client, e *engine.Engine, log *slog.Logger) *Worker {
	feed := twelvedata.NewFeed(cfg, twelvedata.Handlers{Connected: e.Reconnected, Tick: e.Live}, log)
	return &Worker{ctx: ctx, engine: e, client: client, feed: feed, log: log}
}

// Run follows the live feed until ctx ends.
func (w *Worker) Run(ctx context.Context) { w.feed.Run(ctx) }

// Status tells how the live feed is doing.
func (w *Worker) Status() twelvedata.Status { return w.feed.Status() }

// Follow names every symbol to get live prices for.
func (w *Worker) Follow(symbols []string) { w.feed.Follow(symbols) }

// LoadHistory fetches candles and gives them to the engine. Requests that come together share one call to the provider.
func (w *Worker) LoadHistory(request engine.HistoryRequest) {
	go func() {
		for {
			candles, err := w.history(request)
			if err == nil {
				w.engine.History(request, candles)
				return
			}
			const pause = 5 * time.Second
			w.log.Warn("history not loaded, trying again", "symbol", request.Symbol, "interval", request.Interval, "error", err)
			select {
			case <-time.After(pause):
			case <-w.ctx.Done():
				return
			}
		}
	}()
}

// sizes are the numbers of candles we ask for. A few fixed ones let requests for different indicators share a call.
var sizes = []int{300, 1000, 2500, 5000}

func (w *Worker) history(request engine.HistoryRequest) ([]market.Candle, error) {
	size, _ := slices.BinarySearch(sizes, request.Candles)
	query := url.Values{
		"interval":   {string(request.Interval)},
		"outputsize": {strconv.Itoa(sizes[min(size, len(sizes)-1)])},
		"timezone":   {"UTC"},
	}
	series := w.client.Series(w.ctx, "time_series", query, []string{request.Symbol})[request.Symbol]
	if errors.Is(series.Err, twelvedata.ErrNoData) {
		return nil, nil // the indicators start with the first live candle
	}
	if series.Err != nil {
		return nil, series.Err
	}
	candles := make([]market.Candle, 0, len(series.Rows))
	for _, row := range slices.Backward(series.Rows) { // the provider sends the newest first
		start, err := time.Parse(time.DateTime, row.Time)
		if err != nil {
			return nil, fmt.Errorf("candle time %q: %w", row.Time, err)
		}
		candles = append(candles, market.Candle{
			Start: start, Open: row.Values["open"], High: row.Values["high"], Low: row.Values["low"], Close: row.Values["close"],
		})
	}
	return candles, nil
}
