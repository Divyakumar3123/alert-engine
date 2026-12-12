package status

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
	"github.com/Divyakumar3123/alert-engine/platform/web"
)

var _ Engine = (*engine.Engine)(nil)

type fakeEngine struct {
	user  string
	views []engine.RuleView
	count int
	queue int
	speed engine.SpeedReport
	err   error
}

func (e *fakeEngine) Look(_ context.Context, user string) ([]engine.RuleView, error) {
	e.user = user
	return e.views, e.err
}

func (e *fakeEngine) RuleCount(context.Context) (int, error) {
	e.queue = 0 // the commands ahead of the count request have run
	return e.count, e.err
}

func (e *fakeEngine) Waiting() int              { return e.queue }
func (e *fakeEngine) Speed() engine.SpeedReport { return e.speed }

type fakeFeed struct{ report twelvedata.Status }

func (f fakeFeed) Status() twelvedata.Status { return f.report }

func checkGet(t *testing.T, e Engine, feed twelvedata.Status, path string, code int, want string) {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	router := web.NewRouter(log)
	NewController(e, fakeFeed{feed}, log).Register(router)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	var got, expected any
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || response.Code != code || !reflect.DeepEqual(got, expected) {
		t.Fatalf("GET %s = %d %s, want %d %s", path, response.Code, response.Body.String(), code, want)
	}
}

func TestOverview(t *testing.T) {
	at := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)
	e := &fakeEngine{views: []engine.RuleView{
		{ID: "r1", Live: true, States: []engine.SymbolView{
			{Symbol: "A", Seen: true, Holds: true, Fired: 3, Price: 338.65, PriceAt: at, Values: map[string]float64{"price": 338.65}},
			{Symbol: "B", Seen: true, Fired: 1, Price: 0, PriceAt: at},
			{Symbol: "C"},
			{Symbol: "D", Seen: true, Holds: true, Fired: 1, Loading: true, Price: 42, PriceAt: at},
			{Symbol: "E"},
			{Symbol: "F"},
		}},
		{ID: "r2", States: []engine.SymbolView{
			{Symbol: "E"}, {Symbol: "F", Seen: true}, {Symbol: "A", Seen: true, Holds: true, Fired: 1},
		}},
	}}
	feed := twelvedata.Status{Connected: true, Waiting: []string{"E"}, Refused: []string{"F"}}
	checkGet(t, e, feed, "/users/desk%2Fone/overview", 200, `{"rules":[
		{"rule_id":"r1","states":[
			{"symbol":"A","price":338.65,"price_at":"2026-12-12T11:00:00Z","status":"true","reason":"","fired":3,"values":{"price":338.65}},
			{"symbol":"B","price":0,"price_at":"2026-12-12T11:00:00Z","status":"watching","reason":"","fired":1,"values":null},
			{"symbol":"C","price":null,"price_at":null,"status":"waiting","reason":"no price yet","fired":0,"values":null},
			{"symbol":"D","price":42,"price_at":"2026-12-12T11:00:00Z","status":"waiting","reason":"loading history","fired":1,"values":null},
			{"symbol":"E","price":null,"price_at":null,"status":"waiting","reason":"waiting for the live feed","fired":0,"values":null},
			{"symbol":"F","price":null,"price_at":null,"status":"waiting","reason":"not on the live feed","fired":0,"values":null}
		]},
		{"rule_id":"r2","states":[
			{"symbol":"E","price":null,"price_at":null,"status":"waiting","reason":"waiting for the next daily candle","fired":0,"values":null},
			{"symbol":"F","price":null,"price_at":null,"status":"watching","reason":"","fired":0,"values":null},
			{"symbol":"A","price":null,"price_at":null,"status":"true","reason":"","fired":1,"values":null}
		]}
	]}`)
	if e.user != "desk/one" {
		t.Fatalf("Look received user %q", e.user)
	}
}

func TestStatus(t *testing.T) {
	e := &fakeEngine{count: 128, queue: 4, speed: engine.SpeedReport{Half: 1.2, Slowest: 6, Worst: 20}}
	feed := twelvedata.Status{
		Connected: true, Confirmed: []string{"A", "B"}, Waiting: []string{"C"}, Refused: []string{"D"},
		LastTick: time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC),
	}
	checkGet(t, e, feed, "/status", 200, `{
		"feed":{"connected":true,"symbols":2,"waiting":1,"last_tick_at":"2026-12-12T11:00:00Z"},
		"speed":{"p50_ms":1.2,"p99_ms":6,"max_ms":20},"rules":128,"queue":4
	}`)
}

func TestEmptyStatusAndOverview(t *testing.T) {
	checkGet(t, &fakeEngine{}, twelvedata.Status{}, "/users/new/overview", 200, `{"rules":[]}`)
	checkGet(t, &fakeEngine{}, twelvedata.Status{}, "/status", 200, `{
		"feed":{"connected":false,"symbols":0,"waiting":0,"last_tick_at":null},
		"speed":{"p50_ms":0,"p99_ms":0,"max_ms":0},"rules":0,"queue":0
	}`)
}

func TestRequestErrors(t *testing.T) {
	e := &fakeEngine{err: context.DeadlineExceeded}
	feed := twelvedata.Status{}
	checkGet(t, e, feed, "/users/"+strings.Repeat("x", 201)+"/overview", 400, `{"error":"user_id: must be 1 to 200 bytes long"}`)
	if e.user != "" {
		t.Fatal("invalid user reached the engine")
	}
	checkGet(t, e, feed, "/users/one/overview", 503, `{"error":"the engine is busy, try again"}`)
	e.err = engine.ErrStopped
	checkGet(t, e, feed, "/status", 500, `{"error":"internal error"}`)
}
