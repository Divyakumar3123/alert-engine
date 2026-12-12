package rule

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/Divyakumar3123/alert-engine/app/indicator"
)

// Exhaust all ordered pairs, including a missing left or right, equality,
// and adjacent representable prices on either side of a forex quote.
func TestMovingOperandsTruthTable(t *testing.T) {
	const q = 1.085
	choices := []Value{{}, Known(math.Nextafter(q, 0)), Known(q), Known(math.Nextafter(q, 2))}
	type pair struct{ left, right Value }
	var pairs []pair
	for _, x := range choices {
		for _, y := range choices {
			pairs = append(pairs, pair{x, y})
		}
	}
	for _, op := range []string{"gt", "gte", "lt", "lte", "crosses_above", "crosses_below"} {
		t.Run(op, func(t *testing.T) {
			tree, err := parse(t, wrap(`{"left":{"price":{}},"op":"`+op+`","right":{"indicator":{"name":"sma","interval":"5min"}}}`))
			if err != nil {
				t.Fatal(err)
			}
			check := tree.Tree.Bind(InOrder(Operands(tree.Tree)))
			for _, prev := range pairs {
				for _, cur := range pairs {
					l, r := cur.left.V, cur.right.V
					before := prev.left.OK && prev.right.OK
					want := map[string]bool{
						"gt": l > r, "gte": l >= r, "lt": l < r, "lte": l <= r,
						"crosses_above": before && prev.left.V <= prev.right.V && l > r,
						"crosses_below": before && prev.left.V >= prev.right.V && l < r,
					}[op] && cur.left.OK && cur.right.OK
					got := check(Frame{prev.left, prev.right}, Frame{cur.left, cur.right})
					if got != want {
						t.Fatalf("before %+v now %+v: got %v, want %v", prev, cur, got, want)
					}
				}
			}
		})
	}
}

func TestDeepTreeValidatesEvenHiddenBranches(t *testing.T) {
	const leaf = `{"left":{"price":{}},"op":"crosses_above","right":{"value":100}}`
	good, bad := leaf, strings.Replace(leaf, "crosses_above", "typo", 1)
	path := ".op"
	for i := range 64 {
		group, op := "all", "gte"
		if i%2 == 1 {
			group, op = "any", "lt"
		}
		// The first child is always true for all and always false for any.
		prefix := fmt.Sprintf(`{"%s":[{"left":{"value":1},"op":"%s","right":{"value":1}},`, group, op)
		good, bad = prefix+good+"]}", prefix+bad+"]}"
		path = "." + group + "[1]" + path
	}
	r, err := parse(t, wrap(good))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := r.encode()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := Decode(saved)
	if err != nil {
		t.Fatal(err)
	}
	for _, tree := range []Condition{r.Tree, restored.Tree} {
		check := tree.Bind(InOrder(Operands(tree)))
		if !check(Frame{Known(100)}, Frame{Known(101)}) || check(Frame{Known(101)}, Frame{Known(102)}) {
			t.Fatal("deep crossing changed meaning")
		}
	}
	// A true sibling would hide the entire invalid branch during evaluation.
	_, err = parse(t, wrap(`{"any":[{"left":{"value":1},"op":"gt","right":{"value":0}},`+bad+`]}`))
	var invalid *InvalidError
	if !errors.As(err, &invalid) || invalid.Path != "condition.any[1]"+path {
		t.Fatalf("want exact path to nested operator, got %v", err)
	}
}

func TestEveryDailyIndicatorOutputSurvivesSaving(t *testing.T) {
	for _, name := range indicator.Names() {
		t.Run(name, func(t *testing.T) {
			spec, ok := indicator.Lookup(name)
			if !ok || len(spec.Outputs) == 0 {
				t.Fatalf("%s has no outputs", name)
			}
			keys := make(map[string]bool)
			for _, line := range append([]string{""}, spec.Outputs...) {
				output := ""
				if line != "" {
					output = fmt.Sprintf(`,"output":%q`, line)
				}
				body := fmt.Sprintf(`{"left":{"indicator":{"interval":"1day","name":%q%s}},"op":"gt","right":{"value":0}}`, name, output)
				r, err := parse(t, wrap(body))
				if err != nil {
					t.Fatal(err)
				}
				encoded, err := r.encode()
				if err != nil {
					t.Fatal(err)
				}
				again, err := Decode(encoded)
				if err != nil {
					t.Fatal(err)
				}
				operands, err := DailyOperands(again.Tree)
				if err != nil || len(operands) != 1 || again.Kind != Daily {
					t.Fatalf("%s: %v, %v", line, operands, err)
				}
				got, ok := operands[0].(dailyIndicator)
				want := line
				if want == "" {
					want = spec.Outputs[0]
				}
				if !ok || got.Name != name || got.Output != want || got.Key() != Operands(r.Tree)[0].Key() {
					t.Fatalf("wanted %s.%s, got %+v", name, want, got)
				}
				if keys[got.Key()] != (line == spec.Outputs[0]) {
					t.Fatalf("ambiguous or inconsistent output key %s for %q", got.Key(), line)
				}
				keys[got.Key()] = true
			}
		})
	}
}

func FuzzRulePersistence(f *testing.F) {
	f.Add(wrap(`{"left":{"price":{}},"op":"gte","right":{"value":0}}`))
	f.Add(wrap(`{"any":[{"left":{"field":"earnings.earnings.1.eps_actual"},"op":"lt","right":{"value":-0.1}}]}`))
	f.Add(wrap(`{"left":{"indicator":{"name":"roc","time_period":3.00000000000000001,"interval":"1h"}},"op":"lt","right":{"value":0}}`))
	f.Add(`{"symbols":["EVAL:X"],"condition":null}`)
	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 8192 {
			return
		}
		r, err := parse(t, body)
		if err != nil {
			var invalid *InvalidError
			if !errors.As(err, &invalid) || invalid.Path == "" || invalid.Reason == "" {
				t.Fatalf("unhelpful error: %v", err)
			}
			return
		}
		saved, err := r.encode()
		if err != nil {
			t.Fatal(err)
		}
		again, err := Decode(saved)
		if err != nil {
			t.Fatal(err)
		}
		if again.Kind != r.Kind || again.Name != r.Name || again.Tree.String() != r.Tree.String() {
			t.Fatalf("rule changed while on disk: %s", saved)
		}
	})
}
