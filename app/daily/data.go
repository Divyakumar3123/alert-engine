// Package daily checks rules on daily candles: live ones after every close, and any condition on the last days as a backtest.
// Both use the same candles and the same steps, so they cannot disagree.
package daily

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/indicator"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
	"github.com/Divyakumar3123/alert-engine/app/rule"
)

// Provider is what daily data needs from the market data API.
type Provider interface {
	Series(ctx context.Context, endpoint string, query url.Values, symbols []string) map[string]twelvedata.Series
	Object(ctx context.Context, endpoint string, query url.Values) (map[string]any, error)
}

// Data keeps daily candles, indicators on them and company numbers for everybody who asks, as long as they are the latest. So
// hundreds of rules on the same symbols cost the provider's credits once.
type Data struct {
	provider Provider
	now      func() time.Time

	mu     sync.Mutex
	series map[seriesKey]*series
	facts  map[factsKey]*facts
}

// NewData makes an empty store.
func NewData(provider Provider) *Data {
	return &Data{provider: provider, now: time.Now, series: make(map[seriesKey]*series), facts: make(map[factsKey]*facts)}
}

type seriesKey struct{ query, symbol string }

// series is one reply of the provider for one symbol, closed candles only.
type series struct {
	kind  string                  // the provider's word for the instrument, such as "ETF"
	dates []string                // oldest first
	lines map[string][]rule.Value // one value for each date
	until time.Time               // how long this is the latest
	err   error                   // not known now
}

const (
	missingFor = time.Hour        // how long we believe that the provider has nothing for a symbol
	failedFor  = 10 * time.Second // how long everybody shares one failure, so an outage does not eat the credits
	longRows   = 400              // longer series than this are big and rarely asked for twice,
	longFor    = time.Minute      // so they are not kept for long

	symbolsAtOnce = 960 // asked for together: as many calls as the client makes side by side
	rowsAtOnce    = 100_000
)

// read gives the latest rows of a daily series for each symbol. Only what is not here yet is asked for.
func (d *Data) read(ctx context.Context, endpoint string, params indicator.Params, rows int, symbols []string) map[string]*series {
	query := url.Values{"interval": {string(market.Day)}, "outputsize": {strconv.Itoa(rows)}}
	for name, value := range params {
		if value != "" {
			query.Set(name, value)
		}
	}
	key := endpoint + "?" + query.Encode()
	found := make(map[string]*series, len(symbols))
	var missing []string
	now := d.now()
	d.mu.Lock()
	for _, symbol := range symbols {
		if s := d.series[seriesKey{key, symbol}]; s != nil && now.Before(s.until) {
			found[symbol] = s
		} else if !market.IsEval(symbol) { // nobody has daily candles of those
			missing = append(missing, symbol)
		}
	}
	d.mu.Unlock()
	for part := range slices.Chunk(missing, max(1, min(symbolsAtOnce, rowsAtOnce/rows))) {
		replies := d.provider.Series(ctx, endpoint, query, part)
		read := make(map[string]*series, len(part))
		var dates []string
		for symbol, reply := range replies {
			read[symbol] = digest(reply, rows, d.now(), dates)
			dates = read[symbol].dates
		}
		d.mu.Lock()
		for symbol, s := range read {
			found[symbol] = s
			if ctx.Err() == nil {
				d.series[seriesKey{key, symbol}] = s
			}
		}
		d.mu.Unlock()
	}
	return found
}

// digest keeps the closed candles of a reply, oldest first. Most symbols have the same dates, so it uses the given ones when
// they fit: thousands of symbols then share one list.
func digest(reply twelvedata.Series, rows int, now time.Time, dates []string) *series {
	if errors.Is(reply.Err, twelvedata.ErrNoData) {
		return &series{until: now.Add(missingFor)}
	}
	days, err := calendarOf(reply.Timezone)
	if err = errors.Join(reply.Err, err); err != nil {
		return &series{until: now.Add(failedFor), err: err}
	}
	s := &series{kind: reply.Type, until: days.fresh(now), lines: make(map[string][]rule.Value)}
	if rows > longRows && s.until.After(now.Add(longFor)) {
		s.until = now.Add(longFor)
	}
	closed := slices.DeleteFunc(slices.Clone(reply.Rows), func(row twelvedata.Row) bool { return !days.closed(row.Time, now) })
	slices.Reverse(closed)
	for _, row := range closed {
		s.dates = append(s.dates, row.Time)
		for line := range row.Values {
			s.lines[line] = nil
		}
	}
	for line := range s.lines {
		values := make([]rule.Value, len(closed))
		for i, row := range closed {
			if v, ok := row.Values[line]; ok {
				values[i] = rule.Known(v)
			}
		}
		dropUnready(values, len(reply.Rows) < rows)
		s.lines[line] = values
	}
	if slices.Equal(s.dates, dates) {
		s.dates = dates
	}
	return s
}

// dropUnready removes the zeros the provider sends for candles before an indicator has its first value. Zeros are only those when
// the reply reaches back to the symbol's first candle, or when there is nothing else.
func dropUnready(values []rule.Value, fromStart bool) {
	first := slices.IndexFunc(values, func(v rule.Value) bool { return v.V != 0 })
	if first < 0 {
		first = len(values)
	}
	if fromStart || first == len(values) {
		clear(values[:first])
	}
}

// Sweep forgets what is out of date, so the memory holds only what is in use.
func (d *Data) Sweep() {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	for key, s := range d.series {
		if !now.Before(s.until) {
			delete(d.series, key)
		}
	}
	for key, f := range d.facts {
		if f.old(now) {
			delete(d.facts, key)
		}
	}
}

// window is the data as one question sees it: with as many candles as the question needs. It implements rule.DailyData.
type window struct {
	*Data
	rows int
}

// sizes are the numbers of candles we ask for. A few fixed ones let different questions share what was read.
var sizes = []int{40, 120, 400, 1500, 5000}

func (d *Data) window(candles int) window {
	const spare = 2 // today's open candle, and one more on the safe side
	size, _ := slices.BinarySearch(sizes, candles+spare)
	return window{Data: d, rows: sizes[min(size, len(sizes)-1)]}
}

// Line reads one line of a daily series.
func (w window) Line(ctx context.Context, endpoint string, params indicator.Params, line string, symbols []string) map[string]rule.Column {
	columns := make(map[string]rule.Column, len(symbols))
	for symbol, s := range w.read(ctx, endpoint, params, w.rows, symbols) {
		column := rule.Column{Err: s.err}
		if values, ok := s.lines[line]; ok {
			column.Dates, column.Values = s.dates, values
		}
		columns[symbol] = column
	}
	return columns
}

// candles reads the symbols' daily candles themselves: which dates count, and what kind of instrument it is.
func (w window) candles(ctx context.Context, symbols []string) map[string]*series {
	return w.read(ctx, "time_series", nil, w.rows, symbols)
}
