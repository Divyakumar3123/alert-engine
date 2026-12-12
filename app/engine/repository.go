package engine

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"go.etcd.io/bbolt"

	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/platform/store"
)

// repository keeps the states of rules and symbols, and the candles of eval symbols.
type repository struct {
	db            *bbolt.DB
	watchBucket   []byte // rule id, symbol -> watchState
	symbolBucket  []byte // symbol -> savedSymbol
	candlesBucket []byte // symbol, interval, start -> candle
}

// savedSymbol is what a symbol needs to go on after a restart.
type savedSymbol struct {
	Last   time.Time                         `json:"last"`
	Price  float64                           `json:"price"`
	Values map[string]float64                `json:"values"`
	Open   map[market.Interval]market.Candle `json:"open,omitempty"` // only for symbols whose candles nobody else has
}

func newRepository(db *bbolt.DB) (*repository, error) {
	r := &repository{db: db}
	for name, bucket := range map[string]*[]byte{"watches": &r.watchBucket, "symbols": &r.symbolBucket, "candles": &r.candlesBucket} {
		made, err := store.Bucket(db, name)
		if err != nil {
			return nil, err
		}
		*bucket = made
	}
	return r, nil
}

func (r *repository) saveWatch(tx *bbolt.Tx, w *watch) error {
	saved, err := json.Marshal(w.state)
	if err != nil {
		return fmt.Errorf("save state of rule %s: %w", w.rule.ID, err)
	}
	return tx.Bucket(r.watchBucket).Put(store.Key(w.rule.ID, w.symbol), saved)
}

func (r *repository) deleteWatches(tx *bbolt.Tx, ruleID string) error {
	bucket, prefix := tx.Bucket(r.watchBucket), store.Prefix(ruleID)
	var gone [][]byte // collected first: deleting while the cursor moves skips keys
	cursor := bucket.Cursor()
	for key, _ := cursor.Seek(prefix); bytes.HasPrefix(key, prefix); key, _ = cursor.Next() {
		gone = append(gone, key)
	}
	for _, key := range gone {
		if err := bucket.Delete(key); err != nil {
			return fmt.Errorf("delete state of rule %s: %w", ruleID, err)
		}
	}
	return nil
}

// watches returns every saved state by rule id and symbol.
func (r *repository) watches() (map[string]map[string]watchState, error) {
	states := make(map[string]map[string]watchState)
	err := r.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(r.watchBucket).ForEach(func(key, saved []byte) error {
			var state watchState
			if err := json.Unmarshal(saved, &state); err != nil {
				return fmt.Errorf("state %q: %w", key, err)
			}
			ruleID, symbol, _ := strings.Cut(string(key), "\x00")
			if states[ruleID] == nil {
				states[ruleID] = make(map[string]watchState)
			}
			states[ruleID][symbol] = state
			return nil
		})
	})
	return states, err
}

func (r *repository) saveSymbol(tx *bbolt.Tx, s *symbol) error {
	kept := savedSymbol{Last: s.last, Price: s.price, Values: make(map[string]float64, len(s.sources))}
	for place, source := range s.sources {
		if source != nil && s.now[place].OK {
			kept.Values[source.key] = s.now[place].V
		}
	}
	for _, series := range s.series {
		if series.keep && series.open != nil {
			if kept.Open == nil {
				kept.Open = make(map[market.Interval]market.Candle, len(s.series))
			}
			kept.Open[series.interval] = *series.open
		}
	}
	saved, err := json.Marshal(kept)
	if err != nil {
		return fmt.Errorf("save symbol %s: %w", s.name, err)
	}
	return tx.Bucket(r.symbolBucket).Put([]byte(s.name), saved)
}

func (r *repository) deleteSymbol(tx *bbolt.Tx, name string) error {
	return tx.Bucket(r.symbolBucket).Delete([]byte(name))
}

func (r *repository) symbols() (map[string]savedSymbol, error) {
	symbols := make(map[string]savedSymbol)
	err := r.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(r.symbolBucket).ForEach(func(name, saved []byte) error {
			var s savedSymbol
			if err := json.Unmarshal(saved, &s); err != nil {
				return fmt.Errorf("symbol %s: %w", name, err)
			}
			symbols[string(name)] = s
			return nil
		})
	})
	return symbols, err
}

// restore continues a symbol from its saved state.
func (s *symbol) restore(saved savedSymbol) {
	s.last, s.price, s.saved = saved.Last, saved.Price, saved.Values
	for _, series := range s.series {
		if open, ok := saved.Open[series.interval]; ok {
			series.open = &open
		}
	}
}

// keptCandles is how many candles of each interval are kept for a symbol. It is more than any indicator needs.
const keptCandles = 5000

func (r *repository) saveCandle(tx *bbolt.Tx, k keptCandle) error {
	bucket, prefix := tx.Bucket(r.candlesBucket), store.Prefix(k.symbol, string(k.interval))
	oldest := candleKey(prefix, k.candle.Start.Add(-keptCandles*k.interval.Length()))
	if key, _ := bucket.Cursor().Seek(prefix); bytes.HasPrefix(key, prefix) && bytes.Compare(key, oldest) < 0 {
		if err := bucket.Delete(key); err != nil {
			return fmt.Errorf("drop old candle of %s: %w", k.symbol, err)
		}
	}
	saved := make([]byte, 0, 32)
	for _, price := range []float64{k.candle.Open, k.candle.High, k.candle.Low, k.candle.Close} {
		saved = binary.BigEndian.AppendUint64(saved, math.Float64bits(price))
	}
	return bucket.Put(candleKey(prefix, k.candle.Start), saved)
}

func candleKey(prefix []byte, start time.Time) []byte {
	// The sign bit is turned so that times before 1970 sort first.
	return binary.BigEndian.AppendUint64(bytes.Clone(prefix), uint64(start.Unix())^(1<<63))
}

func (r *repository) candles(symbol string, interval market.Interval) ([]market.Candle, error) {
	var candles []market.Candle
	prefix := store.Prefix(symbol, string(interval))
	err := r.db.View(func(tx *bbolt.Tx) error {
		cursor := tx.Bucket(r.candlesBucket).Cursor()
		for key, saved := cursor.Seek(prefix); bytes.HasPrefix(key, prefix); key, saved = cursor.Next() {
			if len(saved) != 32 {
				return fmt.Errorf("candle %q has %d bytes, want 32", key, len(saved))
			}
			price := func(i int) float64 { return math.Float64frombits(binary.BigEndian.Uint64(saved[8*i:])) }
			start := int64(binary.BigEndian.Uint64(key[len(prefix):]) ^ (1 << 63))
			candles = append(candles, market.Candle{
				Start: time.Unix(start, 0).UTC(), Open: price(0), High: price(1), Low: price(2), Close: price(3),
			})
		}
		return nil
	})
	return candles, err
}
