package describe

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/3123divyakumar/alert-engine/app/indicator"
	"github.com/3123divyakumar/alert-engine/app/market"
	"github.com/3123divyakumar/alert-engine/app/rule"
	"github.com/3123divyakumar/alert-engine/platform/web"
)

func readJSON(t *testing.T, path string, result any) {
	t.Helper()
	log := slog.Default()
	router := web.NewRouter(log)
	NewController(log).Register(router)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
	if res.Code != 200 || !strings.HasPrefix(res.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("GET %s: got %d %s", path, res.Code, res.Header().Get("Content-Type"))
	}
	if err := json.Unmarshal(res.Body.Bytes(), result); err != nil {
		t.Fatalf("GET %s: invalid JSON: %v", path, err)
	}
}

func TestCatalog(t *testing.T) {
	var cat catalog
	readJSON(t, "/catalog", &cat)
	if !slices.Equal(cat.Operators, rule.OperatorDocs()) || !slices.Equal(cat.Intervals, market.Intervals()) ||
		!slices.Equal(cat.Fields, rule.FieldEndpoints()) {
		t.Fatal("catalog differs from the rule or interval registries")
	}
	names, live := indicator.Names(), indicator.Live()
	if len(cat.Indicators) != len(names) {
		t.Fatalf("got %d indicators, want %d", len(cat.Indicators), len(names))
	}
	for i, item := range cat.Indicators {
		want, _ := indicator.Lookup(names[i])
		if want.Params == nil {
			want.Params = []indicator.Param{}
		}
		if !reflect.DeepEqual(item.Spec, want) || item.Live != slices.Contains(live, names[i]) {
			t.Errorf("catalog entry for %s differs from the indicator registry", names[i])
		}
	}
}

func TestRuleDocsAreSnapshots(t *testing.T) {
	ops, operands, fields := rule.OperatorDocs(), rule.OperandDocs(), rule.FieldEndpoints()
	ops[0].Name = "changed"
	operands[0].Schema[0] = '!'
	fields[0] = "changed"
	if rule.OperatorDocs()[0].Name == "changed" || !json.Valid(rule.OperandDocs()[0].Schema) || rule.FieldEndpoints()[0] == "changed" {
		t.Fatal("changing an API description changed the parser's registry")
	}
}
