package symbols

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/3123divyakumar/alert-engine/platform/web"
)

type fakeProvider func(context.Context, string, url.Values) (map[string]any, error)

func (f fakeProvider) Object(ctx context.Context, path string, params url.Values) (map[string]any, error) {
	return f(ctx, path, params)
}

func TestSearchRankingAndCache(t *testing.T) {
	calls := 0
	provider := fakeProvider(func(ctx context.Context, path string, params url.Values) (map[string]any, error) {
		calls++
		if path != "symbol_search" || params.Get("symbol") != "app" {
			t.Fatalf("unexpected lookup %s %v", path, params)
		}
		return map[string]any{"data": []any{
			map[string]any{"symbol": "OTHER", "country": "India"},
			map[string]any{"symbol": "APPL", "exchange": "BSE", "country": "India"},
			map[string]any{"symbol": "AAPL", "exchange": "NASDAQ"},
			map[string]any{"symbol": "APPX", "exchange": "BSE", "country": "India"},
			map[string]any{"symbol": "appx", "exchange": "OTC", "country": "United States",
				"instrument_name": "Company X", "instrument_type": "Common Stock"},
			map[string]any{"symbol": "APP", "exchange": "SET", "country": "Thailand"},
			nil, map[string]any{"symbol": ""},
		}}, nil
	})
	service := NewService(provider)
	want := []Symbol{
		{"APP", "", "", "SET"}, {"appx", "Company X", "Common Stock", "OTC"},
		{"APPL", "", "", "BSE"}, {"AAPL", "", "", "NASDAQ"}, {"OTHER", "", "", ""},
	}
	for _, q := range []string{" app ", "APP"} {
		got, err := service.Search(t.Context(), q)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("search(%q) got %+v, %v", q, got, err)
		}
		got[0].Symbol = "changed"
	}
	if calls != 1 {
		t.Fatalf("got %d calls, want 1", calls)
	}
}

func TestExpiryEvictionAndLimit(t *testing.T) {
	calls := 0
	service := NewService(fakeProvider(func(context.Context, string, url.Values) (map[string]any, error) {
		calls++
		data := []any{map[string]any{"symbol": "A0"}}
		for i := range 10 {
			data = append(data, map[string]any{"symbol": fmt.Sprintf("A%d", i)})
		}
		return map[string]any{"data": data}, nil
	}))
	before := time.Now()
	got, err := service.Search(t.Context(), "A")
	if err != nil || len(got) != 8 || got[7].Symbol != "A7" {
		t.Fatalf("got %+v, %v", got, err)
	}
	expires := service.cache["A"].expires
	if expires.Before(before.Add(24*time.Hour)) || expires.After(time.Now().Add(24*time.Hour)) {
		t.Fatalf("expected a day of caching, expiry %v", expires)
	}
	service.cache["A"].expires = before
	if _, err := service.Search(t.Context(), "A"); err != nil || calls != 2 {
		t.Fatalf("expired lookup made %d total calls, %v", calls, err)
	}
	service.cache["A"].expires = time.Now().Add(time.Hour)
	for i := range cacheSize {
		if _, err := service.Search(t.Context(), fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	if len(service.cache) != cacheSize || service.cache["A"] != nil {
		t.Fatalf("cache size %d, oldest still present: %t", len(service.cache), service.cache["A"] != nil)
	}
}

func TestSearchHTTP(t *testing.T) {
	calls := 0
	provider := fakeProvider(func(ctx context.Context, path string, params url.Values) (map[string]any, error) {
		calls++
		if params.Get("symbol") != "BTC/USD" {
			t.Fatalf("unexpected params %v", params)
		}
		switch calls {
		case 1:
			return nil, errors.New("provider offline")
		case 2:
			return map[string]any{}, nil
		case 3:
			return map[string]any{"data": []any{}}, nil
		default:
			t.Fatal("empty successful results should be cached")
			return nil, nil
		}
	})
	router := web.NewRouter(slog.Default())
	NewController(NewService(provider), slog.Default()).Register(router)
	check := func(query string, code int, want string) {
		t.Helper()
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/symbols"+query, nil))
		if res.Code != code || res.Body.String() != want {
			t.Errorf("got %d %s, want %d %s", res.Code, res.Body, code, want)
		}
	}
	check("", 200, `{"symbols":[]}`)
	check("?q=++", 200, `{"symbols":[]}`)
	check("?q=BTC%2FUSD", 503, `{"error":"symbol_search: provider offline"}`)
	check("?q=BTC%2FUSD", 503, `{"error":"symbol_search: expected a list of instruments in data"}`)
	check("?q=BTC%2FUSD", 200, `{"symbols":[]}`)
	check("?q=BTC%2FUSD", 200, `{"symbols":[]}`)
}

func TestSearchResultJSON(t *testing.T) {
	body, err := json.Marshal(Symbol{"AAPL", "Apple Inc.", "Common Stock", "NASDAQ"})
	if err != nil || string(body) != `{"symbol":"AAPL","name":"Apple Inc.","type":"Common Stock","exchange":"NASDAQ"}` {
		t.Fatalf("got %s, %v", body, err)
	}
}

func TestCancelSharedSearch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		service := NewService(fakeProvider(func(ctx context.Context, path string, params url.Values) (map[string]any, error) {
			calls++
			if calls == 1 {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return map[string]any{"data": []any{map[string]any{"symbol": "AAPL"}}}, nil
		}))
		search := func(ctx context.Context) <-chan error {
			done := make(chan error, 1)
			go func() {
				got, err := service.Search(ctx, "AAPL")
				if err == nil && (len(got) != 1 || got[0].Symbol != "AAPL") {
					t.Errorf("got %v", got)
				}
				done <- err
			}()
			synctest.Wait()
			return done
		}
		first, cancelFirst := context.WithCancel(t.Context())
		waiter, cancelWaiter := context.WithCancel(t.Context())
		defer cancelFirst()
		defer cancelWaiter()
		a, b, c := search(first), search(waiter), search(t.Context())
		if calls != 1 {
			t.Fatalf("expected one shared lookup, got %d", calls)
		}
		cancelWaiter()
		if <-b != context.Canceled {
			t.Error("waiter did not cancel independently")
		}
		cancelFirst()
		if <-a != context.Canceled || <-c != nil || calls != 2 {
			t.Fatal("remaining trader should retry exactly once")
		}
	})
}
