package eval

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/platform/web"
)

// fakeEngine remembers the ticks it was given and answers with a fixed error.
type fakeEngine struct {
	ticks []market.Tick
	err   error
}

func (f *fakeEngine) Eval(_ context.Context, ticks []market.Tick) error {
	f.ticks = ticks
	return f.err
}

func post(t *testing.T, e *fakeEngine, body string) (int, string) {
	t.Helper()
	router := web.NewRouter(slog.New(slog.DiscardHandler))
	NewController(e, slog.New(slog.DiscardHandler)).Register(router)
	answer := httptest.NewRecorder()
	router.ServeHTTP(answer, httptest.NewRequest(http.MethodPost, "/eval/ticks", strings.NewReader(body)))
	return answer.Code, answer.Body.String()
}

func TestTicksAreAcceptedWithoutAToken(t *testing.T) {
	e := &fakeEngine{}
	status, body := post(t, e, `{"ticks": [
		{"symbol": "EVAL:A", "price": 1.0849, "timestamp": "2026-12-12T15:00:00.120Z"},
		{"symbol": "EVAL:A", "price": 0, "timestamp": "2026-12-12T19:00:00.480+04:00"}]}`)
	if status != http.StatusOK || body != `{"accepted":2}` {
		t.Fatalf("got %d %s", status, body)
	}
	want := time.Date(2026, 12, 12, 15, 0, 0, 480_000_000, time.UTC)
	if len(e.ticks) != 2 || e.ticks[0].Price != 1.0849 || !e.ticks[1].Time.Equal(want) {
		t.Errorf("engine got %+v", e.ticks)
	}
	if status, body := post(t, e, `{"ticks": []}`); status != http.StatusOK || body != `{"accepted":0}` {
		t.Errorf("empty list: got %d %s", status, body)
	}
}

func TestWrongTicksSayWhatToFix(t *testing.T) {
	const good = `{"symbol": "EVAL:A", "price": 1, "timestamp": "2026-12-12T15:00:00Z"}`
	cases := map[string]struct{ body, reason string }{
		"broken JSON":    {`{"ticks": [`, "body: is not valid JSON"},
		"no ticks":       {`{}`, "ticks: is required"},
		"live symbol":    {`{"ticks": [` + good + `, {"symbol": "BTC/USD", "price": 1, "timestamp": "2026-12-12T15:00:00Z"}]}`, "ticks[1].symbol: \\\"BTC/USD\\\" must start with EVAL:"},
		"no price":       {`{"ticks": [{"symbol": "EVAL:A", "timestamp": "2026-12-12T15:00:00Z"}]}`, "ticks[0].price: is required"},
		"price as text":  {`{"ticks": [{"symbol": "EVAL:A", "price": "1", "timestamp": "2026-12-12T15:00:00Z"}]}`, "price must be a number, got a string"},
		"no timestamp":   {`{"ticks": [{"symbol": "EVAL:A", "price": 1}]}`, "ticks[0].timestamp"},
		"timestamp text": {`{"ticks": [{"symbol": "EVAL:A", "price": 1, "timestamp": "yesterday"}]}`, "is not a time"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := &fakeEngine{}
			status, body := post(t, e, c.body)
			if status != http.StatusBadRequest || !strings.Contains(body, c.reason) || !strings.HasPrefix(body, `{"error":`) {
				t.Errorf("got %d %s, want a reason with %q", status, body, c.reason)
			}
			if e.ticks != nil {
				t.Error("the engine got ticks from a refused request")
			}
		})
	}
	order := &engine.OrderError{Index: 3, Tick: market.Tick{Symbol: "EVAL:A", Time: time.Date(2026, 12, 12, 15, 0, 0, 100_000_000, time.UTC)}}
	status, body := post(t, &fakeEngine{err: order}, `{"ticks": [`+good+`]}`)
	if want := `{"error":"ticks[3]: EVAL:A timestamp 2026-12-12T15:00:00.100Z is before the previous tick"}`; status != http.StatusBadRequest || body != want {
		t.Errorf("got %d %s, want %s", status, body, want)
	}
}
