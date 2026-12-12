package cmd

import (
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	levelRule = `{"symbols":["EVAL:X","EVAL:X"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":100}}}`
	highTick  = `{"symbol":"EVAL:X","price":101,"timestamp":"2024-01-08T05:30:00.123456789+05:30"}`
	lowTick   = `{"symbol":"EVAL:X","price":100,"timestamp":"2024-01-08T00:00:00.123456789Z"}`
)

func TestTradersWithSimilarIDsSharePricesOnly(t *testing.T) {
	api := newTraderAPI(t)
	users := []string{"desk", "desk/α +1", "desk%2Fα +1", "Desk", "desk/α  1"}
	ids := make([]string, len(users))
	path := func(i int) string { return "/users/" + url.PathEscape(users[i]) }
	for i := range users {
		base := path(i)
		if r := api.call("GET", base+"/rules", "", 200).Rules; r == nil || len(r) != 0 {
			t.Fatalf("%s: want [] rules, got %#v", base, r)
		}
		if a := api.call("GET", base+"/alerts", "", 200).Alerts; a == nil || len(a) != 0 {
			t.Fatalf("%s: want [] alerts, got %#v", base, a)
		}
		ids[i] = api.call("POST", base+"/rules", levelRule, 201).ID
	}
	api.ticks(`{"ticks":[`+highTick+`,`+lowTick+`,`+highTick+`]}`, 3)
	seen := map[string]bool{}
	for i, id := range ids {
		base := path(i)
		rules := api.call("GET", base+"/rules", "", 200).Rules
		if len(rules) != 1 || rules[0].ID != id || !slices.Equal(rules[0].Symbols, []string{"EVAL:X"}) || len(rules[0].Condition) == 0 {
			t.Fatalf("%s leaked or changed a rule: %+v", base, rules)
		}
		alerts := api.call("GET", base+"/alerts", "", 200).Alerts
		if len(alerts) != 2 {
			t.Fatalf("%s: immediately after 200 got %+v", base, alerts)
		}
		for _, a := range alerts {
			if a.ID == "" || seen[a.ID] || a.Rule != id || a.Symbol != "EVAL:X" || a.Values["price"] != 101 || a.Triggered != "2024-01-08T00:00:00.123456789Z" {
				t.Fatalf("%s: leak, duplicate or changed firing: %+v", base, a)
			}
			seen[a.ID] = true
		}
		checkCursor(t, api, base, alerts)
		other := path((i+1)%len(ids)) + "/rules/" + id
		api.call("DELETE", other, "", 404)
		api.call("GET", other+"/backtest?days=1", "", 404)
	}
	api.call("DELETE", path(0)+"/rules/"+ids[0], "", 204)
	api.ticks(`{"ticks":[`+lowTick+`,`+highTick+`]}`, 2)
	for i := range users {
		want := 3
		if i == 0 {
			want = 2
		}
		if got := api.call("GET", path(i)+"/alerts", "", 200).Alerts; len(got) != want {
			t.Errorf("%s got %d after deletion, want %d", path(i), len(got), want)
		}
	}
}

func checkCursor(t *testing.T, api traderAPI, base string, alerts []apiAlert) {
	t.Helper()
	var prev time.Time
	for _, a := range alerts {
		at, err := time.Parse(time.RFC3339Nano, a.Detected)
		if err != nil || !strings.HasSuffix(a.Detected, "Z") || at.Before(prev) {
			t.Fatalf("bad detection time: %q", a.Detected)
		}
		prev = at
		for _, since := range []time.Time{at, at.Add(time.Nanosecond)} {
			query := since.In(time.FixedZone("IST", 19800)).Format(time.RFC3339Nano)
			got := api.call("GET", base+"/alerts?since="+url.QueryEscape(query), "", 200).Alerts
			want := []apiAlert{}
			for _, candidate := range alerts {
				when, err := time.Parse(time.RFC3339Nano, candidate.Detected)
				if err != nil {
					t.Fatal(err)
				}
				if !when.Before(since) {
					want = append(want, candidate)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("since %s: got %+v, want %+v", query, got, want)
			}
		}
	}
}

func TestBadLastTickNeverCommitsAPrefix(t *testing.T) {
	api := newTraderAPI(t)
	api.call("POST", "/users/u/rules", levelRule, 201)
	api.ticks(`{"ticks":[]}`, 0)
	for _, tc := range []struct{ name, tick, reason string }{
		{"real symbol", strings.Replace(highTick, "EVAL:X", "BTC/USD", 1), "symbol"},
		{"no price", strings.Replace(highTick, "101", "null", 1), "price"},
		{"overflow", strings.Replace(highTick, "101", "1e400", 1), "price"},
		{"bad date", strings.Replace(highTick, "01-08", "02-30", 1), "timestamp"},
		{"one nanosecond late", strings.Replace(lowTick, "789Z", "788Z", 1), "ticks[1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := traderAPI{t, api.handler}
			err := api.call("POST", "/eval/ticks", `{"ticks":[`+highTick+`,`+tc.tick+`]}`, 400).Error
			if !strings.Contains(err, tc.reason) {
				t.Fatalf("no %q in %s", tc.reason, err)
			}
			if got := api.call("GET", "/users/u/alerts", "", 200).Alerts; len(got) != 0 {
				t.Fatalf("prefix fired: %+v", got)
			}
		})
	}
	earlier := strings.Replace(lowTick, "789Z", "787Z", 1)
	api.ticks(`{"ticks":[`+earlier+`,`+highTick+`]}`, 2)
	if got := api.call("GET", "/users/u/alerts", "", 200).Alerts; len(got) != 1 {
		t.Fatalf("retry: %+v", got)
	}
}

func TestPreviewAndBacktestCannotChangeLiveState(t *testing.T) {
	api := newTraderAPI(t)
	const base = "/users/u"
	body := strings.ReplaceAll(levelRule, "EVAL:X", "XYZ")
	for _, days := range []string{"", "0", "-1", "1.2", "4991", "99999999999999999999999999"} {
		got := api.call("POST", base+"/backtest?days="+days, body, 400)
		if !strings.Contains(got.Error, "days") {
			t.Errorf("days=%s: %s", days, got.Error)
		}
	}
	offline := strings.Replace(body, `"XYZ","XYZ"`, `"XYZ","OFFLINE"`, 1)
	failed := api.call("POST", base+"/backtest", offline, 503)
	if !strings.Contains(failed.Error, "OFFLINE") || len(failed.Alerts) != 0 {
		t.Fatalf("partial result: %+v", failed)
	}
	draft := api.call("POST", base+"/backtest?days=3", body, 200).Alerts
	if len(draft) != 2 || draft[0].Triggered != "2024-01-04" || draft[1].Triggered != "2024-01-08" {
		t.Fatalf("unexpected preview: %+v", draft)
	}
	if len(api.call("GET", base+"/rules", "", 200).Rules) != 0 {
		t.Fatal("preview saved a rule")
	}
	id := api.call("POST", base+"/rules", body, 201).ID
	saved := base + "/rules/" + id + "/backtest"
	for range 2 {
		if got := api.call("GET", saved+"?days=3", "", 200).Alerts; !reflect.DeepEqual(got, draft) {
			t.Fatalf("saved vs preview: %+v / %+v", got, draft)
		}
		if got := api.call("GET", saved+"?days=1", "", 200).Alerts; !reflect.DeepEqual(got, draft[1:]) {
			t.Fatalf("last trading day: %+v", got)
		}
	}
	if got := api.call("GET", base+"/alerts", "", 200).Alerts; len(got) != 0 {
		t.Fatalf("backtest sent real alerts: %+v", got)
	}
}
