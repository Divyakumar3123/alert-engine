package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Divyakumar3123/alert-engine/app/alert"
	"github.com/Divyakumar3123/alert-engine/app/daily"
	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/eval"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
	"github.com/Divyakumar3123/alert-engine/app/rule"
	"github.com/Divyakumar3123/alert-engine/platform/store"
	"github.com/Divyakumar3123/alert-engine/platform/web"
)

// Only the upstream is fake. Use the HTTP handlers, queue, transaction and
// alert reader together, with no sockets, credentials or background polls.
type testMarket struct{ t *testing.T }

func (p testMarket) Follow(names []string) {
	for _, name := range names {
		if market.IsEval(name) {
			p.t.Errorf("subscribed to %s", name)
		}
	}
}

func (p testMarket) LoadHistory(r engine.HistoryRequest) {
	if market.IsEval(r.Symbol) {
		p.t.Errorf("requested history of %s", r.Symbol)
	}
}

func (p testMarket) Object(context.Context, string, url.Values) (map[string]any, error) {
	return nil, twelvedata.ErrNoData
}

func (p testMarket) Series(_ context.Context, endpoint string, _ url.Values, names []string) map[string]twelvedata.Series {
	out := make(map[string]twelvedata.Series)
	for _, name := range names {
		if market.IsEval(name) {
			p.t.Errorf("daily request for %s", name)
		}
		if name == "OFFLINE" {
			out[name] = twelvedata.Series{Err: errors.New("market unavailable")}
			continue
		}
		if endpoint != "time_series" {
			p.t.Errorf("unexpected endpoint %q", endpoint)
		}
		out[name] = twelvedata.Series{Rows: []twelvedata.Row{
			{Time: "2024-01-08", Values: map[string]float64{"close": 102}},
			{Time: "2024-01-05", Values: map[string]float64{"close": 99}},
			{Time: "2024-01-04", Values: map[string]float64{"close": 101}},
			{Time: "2024-01-03", Values: map[string]float64{"close": 100}},
		}}
	}
	return out
}

type traderAPI struct {
	t       *testing.T
	handler http.Handler
}

func newTraderAPI(t *testing.T) traderAPI {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "traders.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	rules, err := rule.NewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	alerts, err := alert.NewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	worker, err := engine.New(db, rules, alerts, log)
	if err != nil {
		t.Fatal(err)
	}
	p := testMarket{t}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx, p) }()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	router := web.NewRouter(log)
	rule.NewController(rule.NewService(rules, worker, func(*rule.Rule) {}), log).Register(router)
	daily.NewController(daily.NewService(daily.NewData(p)), rules, log).Register(router)
	alert.NewController(alerts, log).Register(router)
	eval.NewController(worker, log).Register(router)
	return traderAPI{t, router}
}

type apiRule struct {
	ID        string          `json:"rule_id"`
	Symbols   []string        `json:"symbols"`
	Condition json.RawMessage `json:"condition"`
}

type apiAlert struct {
	ID        string             `json:"alert_id"`
	Rule      string             `json:"rule_id"`
	Symbol    string             `json:"symbol"`
	Triggered string             `json:"triggered_at"`
	Detected  string             `json:"detected_at"`
	Values    map[string]float64 `json:"values"`
}

type apiReply struct {
	apiRule
	Rules    []apiRule  `json:"rules"`
	Alerts   []apiAlert `json:"alerts"`
	Accepted *int       `json:"accepted"`
	Error    string     `json:"error"`
}

func (a traderAPI) call(method, path, body string, want int) apiReply {
	a.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.handler.ServeHTTP(w, r)
	if w.Code != want {
		a.t.Fatalf("%s %s: status %d, want %d: %s", method, path, w.Code, want, w.Body)
	}
	var got apiReply
	if want == 204 {
		if w.Body.Len() != 0 {
			a.t.Fatalf("204 with body: %s", w.Body)
		}
		return got
	}
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		a.t.Fatalf("%s %s: expected JSON", method, path)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		a.t.Fatal(err)
	}
	if want >= 400 && strings.TrimSpace(got.Error) == "" {
		a.t.Fatalf("no explanation: %s", w.Body)
	}
	if want == 201 && got.ID == "" {
		a.t.Fatalf("no rule_id: %s", w.Body)
	}
	return got
}

func (a traderAPI) ticks(body string, n int) {
	a.t.Helper()
	got := a.call("POST", "/eval/ticks", body, 200)
	if got.Accepted == nil || *got.Accepted != n {
		a.t.Fatalf("want accepted=%d, got %+v", n, got)
	}
}
