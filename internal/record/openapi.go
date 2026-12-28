package record

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

type openAPI struct {
	OpenAPI  string
	Swagger  string
	BasePath string `yaml:"basePath"`
	Servers  []struct {
		URL string `yaml:"url"`
	}
	Paths      map[string]map[string]yaml.Node
	Parameters map[string]parameter
	Components struct{ Parameters map[string]parameter }
}

type parameter struct {
	Ref      string `yaml:"$ref"`
	Name     string
	In       string
	Required bool
	Example  any
	Examples map[string]struct{ Value any }
	Default  any
	Enum     []any
	Schema   struct {
		Example any
		Default any
		Enum    []any
	}
}

func (p parameter) example() (string, bool) {
	for _, m := range slices.Sorted(maps.Keys(p.Examples)) {
		return fmt.Sprint(p.Examples[m].Value), true
	}
	for _, v := range []any{p.Example, p.Schema.Example, p.Default, p.Schema.Default} {
		if v != nil {
			return fmt.Sprint(v), true
		}
	}
	for _, enum := range [][]any{p.Enum, p.Schema.Enum} {
		if len(enum) > 0 {
			return fmt.Sprint(enum[0]), true
		}
	}
	return "", false
}

// FromOpenAPI writes a scenario with the GET operations of an API description.
// It never writes data. skipped are operations without an example for a required
// parameter.
func FromOpenAPI(name string, data []byte) (scenario []byte, count int, skipped []string, err error) {
	var api openAPI
	if err := yaml.Unmarshal(data, &api); err != nil { // JSON is YAML
		return nil, 0, nil, fmt.Errorf("not an OpenAPI file: %w", err)
	}
	if api.OpenAPI == "" && api.Swagger == "" {
		return nil, 0, nil, errors.New(`not an OpenAPI file: neither "openapi" nor "swagger" is set`)
	}
	prefix := api.BasePath
	if len(api.Servers) > 0 {
		if u, err := url.Parse(api.Servers[0].URL); err == nil && !strings.Contains(u.Path, "{") {
			prefix = u.Path
		}
	}
	prefix = strings.TrimSuffix(prefix, "/")

	resolve := func(p parameter) parameter {
		key := p.Ref[strings.LastIndexByte(p.Ref, '/')+1:]
		if q, ok := api.Components.Parameters[key]; ok && p.Ref != "" {
			return q
		}
		if q, ok := api.Parameters[key]; ok && p.Ref != "" {
			return q
		}
		return p
	}
	var steps []step
	for _, path := range slices.Sorted(maps.Keys(api.Paths)) {
		get, ok := api.Paths[path]["get"]
		if !ok {
			continue
		}
		var operation struct{ Parameters []parameter }
		if err := get.Decode(&operation); err != nil {
			skipped = append(skipped, path)
			continue
		}
		var shared []parameter
		if node, ok := api.Paths[path]["parameters"]; ok {
			_ = node.Decode(&shared) // optional, and checked by the examples below
		}
		target, query, complete := path, url.Values{}, true
		for _, p := range append(shared, operation.Parameters...) {
			p = resolve(p)
			value, found := p.example()
			switch {
			case p.In == "path" && found:
				target = strings.ReplaceAll(target, "{"+p.Name+"}", url.PathEscape(value))
			case p.In == "query" && found && p.Required:
				query.Set(p.Name, value)
			case p.Required && !found:
				complete = false
			}
		}
		if !complete || strings.Contains(target, "{") {
			skipped = append(skipped, path)
			continue
		}
		request := "GET " + prefix + target
		if len(query) > 0 {
			request += "?" + query.Encode()
		}
		steps = append(steps, step{Request: request})
	}
	if len(steps) == 0 {
		return nil, 0, skipped, errors.New("no GET operation has all the examples it needs")
	}
	out, err := yaml.Marshal(struct {
		Name  string `yaml:"name"`
		Steps []step `yaml:"steps"`
	}{name, steps})
	return out, len(steps), skipped, err
}
