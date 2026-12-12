package alert

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.etcd.io/bbolt"

	"github.com/Divyakumar3123/alert-engine/platform/store"
	"github.com/Divyakumar3123/alert-engine/platform/web"
)

func alertRouter(t *testing.T, alerts ...Alert) http.Handler {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "alerts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo, err := NewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bbolt.Tx) error {
		for _, a := range alerts {
			if err := repo.Save(tx, a); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	router := web.NewRouter(log)
	NewController(repo, log).Register(router)
	return router
}

func TestSinceIncludesTiesInSaveOrderForOneUser(t *testing.T) {
	at := time.Date(2026, 12, 12, 15, 0, 0, 123_000_001, time.UTC)
	// The same tick triggered all of these. Only detection time belongs in the cursor.
	tick := at.Add(-time.Second)
	router := alertRouter(t,
		Alert{User: "ann", ID: "later", Triggered: tick, Detected: at.Add(999 * time.Nanosecond)},
		Alert{User: "ann", ID: "z", Triggered: tick, Detected: at},
		Alert{User: "anna", ID: "other", Triggered: tick, Detected: at},
		Alert{User: "ann", ID: "earlier", Triggered: tick, Detected: at.Add(-time.Nanosecond)},
		Alert{User: "ann", ID: "a", Triggered: tick, Detected: at},
	)
	for _, tc := range []struct {
		path string
		want []string
	}{
		{"/users/ann/alerts", []string{"earlier", "z", "a", "later"}},
		{"/users/anna/alerts", []string{"other"}},
		{"/users/ann/alerts?since=2026-12-12T15:00:00.123000001Z", []string{"z", "a", "later"}},
		{"/users/ann/alerts?since=2026-12-12T20:30:00.123000002+05:30", []string{"later"}},
		{"/users/ann/alerts?since=2026-12-12T15:00:00.123001001Z", []string{}},
	} {
		answer := httptest.NewRecorder()
		router.ServeHTTP(answer, httptest.NewRequest("GET", tc.path, nil))
		var body struct {
			Alerts []struct {
				ID string `json:"alert_id"`
			}
		}
		if answer.Code != http.StatusOK || json.Unmarshal(answer.Body.Bytes(), &body) != nil || body.Alerts == nil {
			t.Fatalf("%s got %d %s, want an alerts array", tc.path, answer.Code, answer.Body)
		}
		var ids []string
		for _, a := range body.Alerts {
			ids = append(ids, a.ID)
		}
		if !slices.Equal(ids, tc.want) {
			t.Errorf("%s got %v, want %v", tc.path, ids, tc.want)
		}
	}
}

func TestBadSinceGivesAnExample(t *testing.T) {
	answer := httptest.NewRecorder()
	alertRouter(t).ServeHTTP(answer, httptest.NewRequest("GET", "/users/ann/alerts?since=yesterday", nil))
	var body struct{ Error string }
	if answer.Code != http.StatusBadRequest || json.Unmarshal(answer.Body.Bytes(), &body) != nil ||
		!strings.Contains(body.Error, "since") || !strings.Contains(body.Error, "2026-12-12T15:00:00Z") {
		t.Errorf("got %d %s, want 400 with a since example", answer.Code, answer.Body)
	}
}

func TestStampPreservesPrecisionInUTC(t *testing.T) {
	at := time.Date(2026, 12, 12, 20, 30, 0, 0, time.FixedZone("IST", 19800))
	for _, tc := range []struct {
		offset time.Duration
		want   string
	}{
		{0, "2026-12-12T15:00:00.000Z"},
		{120 * time.Millisecond, "2026-12-12T15:00:00.120Z"},
		{120_010 * time.Microsecond, "2026-12-12T15:00:00.120010Z"},
		{120_010_020 * time.Nanosecond, "2026-12-12T15:00:00.120010020Z"},
	} {
		if got := Stamp(at.Add(tc.offset)); got != tc.want {
			t.Errorf("offset %s gave %q, want %q", tc.offset, got, tc.want)
		}
	}
}
