package schema

import (
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
)

// The schemas are written by hand, this keeps their keys in step with the code.
func TestKeysMatchTheCode(t *testing.T) {
	step := []string{"definitions", "step", "properties"}
	tests := []struct {
		file string
		path []string
		t    reflect.Type
	}{
		{"scenario.schema.json", []string{"properties"}, reflect.TypeFor[scenario.Scenario]()},
		{"scenario.schema.json", step, reflect.TypeFor[scenario.Step]()},
		{"scenario.schema.json", append(step, "graphql", "properties"), reflect.TypeFor[scenario.GraphQL]()},
		{"config.schema.json", []string{"properties"}, reflect.TypeFor[config.Config]()},
		{"config.schema.json", []string{"properties", "service", "properties"}, reflect.TypeFor[config.Service]()},
		{"config.schema.json", []string{"properties", "settle", "properties"}, reflect.TypeFor[config.Settle]()},
		{"config.schema.json", []string{"properties", "dependencies", "patternProperties", `^postgres\.[a-z][a-z0-9_]*$`, "properties"}, reflect.TypeFor[config.Dependency]()},
	}
	for _, tt := range tests {
		t.Run(tt.t.Name(), func(t *testing.T) {
			data, err := os.ReadFile(tt.file)
			if err != nil {
				t.Fatal(err)
			}
			var node map[string]any
			if err := json.Unmarshal(data, &node); err != nil {
				t.Fatal(err)
			}
			for _, key := range tt.path {
				node, _ = node[key].(map[string]any)
			}
			var want []string
			for f := range tt.t.Fields() {
				if name, _, _ := strings.Cut(f.Tag.Get("yaml"), ","); name != "-" {
					want = append(want, name)
				}
			}
			slices.Sort(want)
			if got := slices.Sorted(maps.Keys(node)); !slices.Equal(got, want) {
				t.Errorf("schema has %v, code has %v", got, want)
			}
		})
	}
}
