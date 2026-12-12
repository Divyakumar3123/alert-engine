package symbols

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Provider reads one JSON object using the shared market data budget.
type Provider interface {
	Object(ctx context.Context, endpoint string, query url.Values) (map[string]any, error)
}

// Symbol describes one choice in the search results.
type Symbol struct {
	Symbol   string `json:"symbol"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Exchange string `json:"exchange"`
}

const (
	maxResults = 8
	cacheSize  = 256
)

type entry struct {
	expires time.Time
	ready   chan struct{}
	results []Symbol
	err     error
}

type Service struct {
	provider Provider
	mu       sync.Mutex
	cache    map[string]*entry
}

func NewService(provider Provider) *Service {
	return &Service{provider: provider, cache: make(map[string]*entry)}
}

// Search shares a request between traders typing the same text. A slow search
// never holds the lock while another trader is looking for a different symbol.
func (s *Service) Search(ctx context.Context, text string) ([]Symbol, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return []Symbol{}, nil
	}
	key := strings.ToUpper(text)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e, owner := s.acquire(key)
		if owner {
			e.results, e.err = s.lookup(ctx, text)
			s.mu.Lock()
			if e.err != nil && s.cache[key] == e {
				delete(s.cache, key)
			}
			close(e.ready)
			s.mu.Unlock()
			return slices.Clone(e.results), e.err
		}
		select {
		case <-e.ready:
			// The first trader may have typed another letter and canceled.
			// Remaining traders still need their own answer.
			if errors.Is(e.err, context.Canceled) || errors.Is(e.err, context.DeadlineExceeded) {
				continue
			}
			return slices.Clone(e.results), e.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// acquire reports whether this caller needs to fetch the answer.
func (s *Service) acquire(key string) (*entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if hit := s.cache[key]; hit != nil && time.Now().Before(hit.expires) {
		return hit, false
	}
	if len(s.cache) >= cacheSize {
		s.evictOldest()
	}
	e := &entry{expires: time.Now().Add(24 * time.Hour), ready: make(chan struct{})}
	s.cache[key] = e
	return e, true
}

// At this size a scan on a miss costs less bookkeeping than an expiry queue.
func (s *Service) evictOldest() {
	var oldest string
	for key, e := range s.cache {
		if oldest == "" || e.expires.Before(s.cache[oldest].expires) {
			oldest = key
		}
	}
	delete(s.cache, oldest)
}

func (s *Service) lookup(ctx context.Context, text string) ([]Symbol, error) {
	reply, err := s.provider.Object(ctx, "symbol_search", url.Values{"symbol": {text}})
	if err != nil {
		return nil, err
	}
	rows, ok := reply["data"].([]any)
	if !ok {
		return nil, errors.New("expected a list of instruments in data")
	}
	return rank(rows, strings.ToUpper(text)), nil
}

// Keep the provider's order within each group. Choose the listing before
// removing duplicates so a US listing can win even if it came second.
func rank(rows []any, query string) []Symbol {
	var groups [6][]Symbol
	for _, row := range rows {
		item, _ := row.(map[string]any)
		ticker, _ := item["symbol"].(string)
		key := strings.ToUpper(strings.TrimSpace(ticker))
		if key == "" {
			continue
		}
		name, _ := item["instrument_name"].(string)
		kind, _ := item["instrument_type"].(string)
		exchange, _ := item["exchange"].(string)
		country, _ := item["country"].(string)
		group := 4 // a name or substring match
		if key == query {
			group = 0
		} else if strings.HasPrefix(key, query) {
			group = 2
		}
		if !usListing(country, exchange) {
			group++
		}
		groups[group] = append(groups[group], Symbol{strings.TrimSpace(ticker), name, kind, exchange})
	}

	results := make([]Symbol, 0, maxResults)
	seen := make(map[string]bool)
	for _, group := range groups {
		for _, item := range group {
			key := strings.ToUpper(item.Symbol)
			if !seen[key] {
				seen[key] = true
				results = append(results, item)
				if len(results) == maxResults {
					return results
				}
			}
		}
	}
	return results
}

func usListing(country, exchange string) bool {
	switch country {
	case "United States", "US", "USA":
		return true
	case "":
		return slices.Contains([]string{"NASDAQ", "NYSE", "NYSE Arca", "AMEX", "OTC", "CBOE"}, exchange)
	}
	return false
}
