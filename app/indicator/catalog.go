package indicator

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

//go:embed catalog.json
var catalogJSON []byte

var catalog = loadCatalog()

func loadCatalog() map[string]Spec {
	var specs []Spec
	if err := json.Unmarshal(catalogJSON, &specs); err != nil {
		panic(fmt.Errorf("invalid embedded indicator catalog: %w", err))
	}
	byName := make(map[string]Spec, len(specs))
	for _, s := range specs {
		byName[s.Name] = s
	}
	return byName
}

// Lookup returns a read-only catalog entry by its exact API name.
func Lookup(name string) (Spec, bool) {
	s, ok := catalog[name]
	return s, ok
}

func Names() []string { return slices.Sorted(maps.Keys(catalog)) }

// Output finds the line a rule means. Naming none means the first.
func (s Spec) Output(name string) (string, error) {
	switch {
	case name == "":
		return s.Outputs[0], nil
	case slices.Contains(s.Outputs, name):
		return name, nil
	}
	return "", fmt.Errorf("output must be one of %s, got %q", strings.Join(s.Outputs, ", "), name)
}
