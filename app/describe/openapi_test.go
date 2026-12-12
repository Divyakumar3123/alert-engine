package describe

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Divyakumar3123/alert-engine/app/rule"
)

func TestOpenAPIReferences(t *testing.T) {
	var doc obj
	readJSON(t, "/openapi.json", &doc)
	if doc["openapi"] != "3.1.0" || doc["info"] == nil || doc["paths"] == nil {
		t.Fatal("expected an OpenAPI 3.1 document")
	}
	checkRefs(t, doc, doc)
}

func checkRefs(t *testing.T, doc obj, node any) {
	switch v := node.(type) {
	case obj:
		for key, child := range v {
			if key == "$ref" {
				path, ok := strings.CutPrefix(child.(string), "#/")
				if !ok {
					t.Fatalf("expected a local reference, got %q", child)
				}
				at(t, doc, strings.Split(path, "/")...)
			} else {
				checkRefs(t, doc, child)
			}
		}
	case []any:
		for _, child := range v {
			checkRefs(t, doc, child)
		}
	}
}

func at(t *testing.T, node obj, keys ...string) obj {
	t.Helper()
	for _, key := range keys {
		next, ok := node[key].(obj)
		if !ok {
			t.Fatalf("expected an object at %s in %v", key, keys)
		}
		node = next
	}
	return node
}

func TestRuleSchema(t *testing.T) {
	var doc obj
	readJSON(t, "/openapi.json", &doc)
	schemas := at(t, doc, "components", "schemas")
	ops := at(t, schemas, "Operator")["enum"].([]any)
	if len(ops) != len(rule.OperatorDocs()) {
		t.Fatal("operator count differs")
	}
	for i, want := range rule.OperatorDocs() {
		if ops[i] != want.Name {
			t.Errorf("operator %d is %q, want %q", i, ops[i], want.Name)
		}
	}
	choices := at(t, schemas, "Operand")["oneOf"].([]any)
	if len(choices) != len(rule.OperandDocs()) {
		t.Fatal("operand count differs")
	}
	for i, want := range rule.OperandDocs() {
		choice := choices[i].(obj)
		got := at(t, choice, "properties", want.Name)
		var schema obj
		if err := json.Unmarshal(want.Schema, &schema); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(schema, got) || choice["description"] != want.Doc ||
			!reflect.DeepEqual(choice["required"], []any{want.Name}) || choice["additionalProperties"] != false {
			t.Errorf("incomplete schema for %s", want.Name)
		}
	}
	nodes := at(t, schemas, "Condition")["oneOf"].([]any)
	for i, group := range []string{"all", "any"} {
		children := at(t, nodes[i].(obj), "properties", group)
		if children["minItems"] != float64(1) || at(t, children, "items")["$ref"] != "#/components/schemas/Condition" {
			t.Errorf("%s must be a nonempty list of conditions", group)
		}
	}
	comparison := at(t, nodes[2].(obj), "properties")
	for key, name := range map[string]string{"left": "Operand", "op": "Operator", "right": "Operand"} {
		if at(t, comparison, key)["$ref"] != "#/components/schemas/"+name {
			t.Errorf("invalid schema for %s", key)
		}
	}
}

func TestOperationExamples(t *testing.T) {
	var doc obj
	readJSON(t, "/openapi.json", &doc)
	paths := at(t, doc, "paths")
	for _, route := range []struct{ method, path, code string }{
		{"post", "/users/{user_id}/rules", "201"},
		{"get", "/users/{user_id}/rules", "200"},
		{"delete", "/users/{user_id}/rules/{rule_id}", "204"},
		{"get", "/users/{user_id}/alerts", "200"},
		{"get", "/users/{user_id}/rules/{rule_id}/backtest", "200"},
		{"post", "/users/{user_id}/backtest", "200"},
		{"post", "/eval/ticks", "200"},
		{"get", "/users/{user_id}/overview", "200"},
		{"get", "/status", "200"},
		{"get", "/symbols", "200"},
		{"get", "/catalog", "200"},
		{"get", "/openapi.json", "200"},
	} {
		op := at(t, paths, route.path, route.method)
		request, _ := op["x-example-request"].(string)
		if !strings.HasPrefix(request, strings.ToUpper(route.method)+" /") || strings.Contains(request, "{") {
			t.Errorf("invalid request example for %s", route.path)
		}
		if route.method == "post" {
			checkExample(t, at(t, op, "requestBody"))
		}
		responses := at(t, op, "responses")
		if at(t, responses, "default")["$ref"] != "#/components/responses/Error" {
			t.Errorf("missing error response for %s", route.path)
		}
		success := at(t, responses, route.code)
		if route.code != "204" {
			checkExample(t, success)
		} else if success["content"] != nil {
			t.Error("a 204 must not contain a body")
		}
	}
	checkExample(t, at(t, doc, "components", "responses", "Error"))
}

func checkExample(t *testing.T, part obj) {
	t.Helper()
	media := at(t, part, "content", "application/json")
	if media["example"] == nil || media["schema"] == nil {
		t.Error("expected a JSON schema and example")
	}
}
