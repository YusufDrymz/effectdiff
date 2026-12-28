package scenario

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/YusufDrymz/effectdiff/internal/strictyaml"
)

// Vars are the values saved so far, as decoded from JSON with UseNumber.
type Vars map[string]any

var placeholder = regexp.MustCompile(`\{\{\s*(.*?)\s*\}\}`)

func (v Vars) text() map[string]string {
	out := make(map[string]string, len(v))
	for name, value := range v {
		if s, ok := value.(string); ok {
			out[name] = s
			continue
		}
		data, _ := json.Marshal(value) // came from JSON
		out[name] = string(data)
	}
	return out
}

// Text replaces the variables in s.
func (v Vars) Text(s string) (string, error) {
	return expand(s, v.text(), func(v string) string { return v })
}

// Path replaces the variables in a path with query and escapes them. A variable
// that stands alone is a whole address, as from a Location header.
func (v Vars) Path(s string) (string, error) {
	if m := placeholder.FindStringIndex(s); m != nil && m[0] == 0 && m[1] == len(s) {
		address, err := v.Text(s)
		if err != nil {
			return "", err
		}
		u, err := url.Parse(address)
		if err != nil || !strings.HasPrefix(u.Path, "/") {
			return "", fmt.Errorf("%q is not an address on this service", address)
		}
		return u.RequestURI(), nil
	}
	path, query := s, ""
	for i, c := range s {
		if c == '?' {
			path, query = s[:i], s[i:]
			break
		}
	}
	vars := v.text()
	path, err := expand(path, vars, url.PathEscape)
	if err != nil {
		return "", err
	}
	query, err = expand(query, vars, url.QueryEscape)
	return path + query, err
}

func expand(s string, vars map[string]string, escape func(string) string) (string, error) {
	var err error
	out := placeholder.ReplaceAllStringFunc(s, func(m string) string {
		name := placeholder.FindStringSubmatch(m)[1]
		value, ok := vars[name]
		if !ok && err == nil {
			err = unknown(name, vars)
		}
		return escape(value)
	})
	return out, err
}

func unknown[T any](name string, vars map[string]T) error {
	if len(vars) == 0 {
		return fmt.Errorf("unknown variable %q, no earlier step saves one", name)
	}
	return fmt.Errorf("unknown variable %q%s", name, strictyaml.Suggest(name, slices.Collect(maps.Keys(vars))))
}

// JSON turns YAML content into JSON with the variables replaced.
func (v Vars) JSON(node *yaml.Node) ([]byte, error) {
	out, err := value(node, v, 0)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

// value converts a node itself instead of letting the library decode it: that
// would turn dates into timestamps and 1.10 into 1.1.
func value(node *yaml.Node, vars Vars, depth int) (any, error) {
	fail := func(format string, args ...any) error {
		return &strictyaml.Error{Line: node.Line, Msg: fmt.Sprintf(format, args...)}
	}
	if depth > 100 {
		return nil, fail("nested too deeply")
	}
	switch node.Kind {
	case yaml.AliasNode:
		return value(node.Alias, vars, depth+1)
	case yaml.SequenceNode:
		out := make([]any, 0, len(node.Content))
		for _, item := range node.Content {
			v, err := value(item, vars, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.MappingNode:
		out := map[string]any{}
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i]
			if key.Kind != yaml.ScalarNode || key.Tag == "!!merge" {
				return nil, &strictyaml.Error{Line: key.Line, Msg: "keys have to be plain text"}
			}
			v, err := value(node.Content[i+1], vars, depth+1)
			if err != nil {
				return nil, err
			}
			out[key.Value] = v
		}
		return out, nil
	}

	switch node.ShortTag() {
	case "!!null":
		return nil, nil
	case "!!bool":
		var b bool
		err := node.Decode(&b)
		return b, err
	case "!!int", "!!float":
		if json.Valid([]byte(node.Value)) {
			return json.Number(node.Value), nil
		}
		var n any // 0x1F, 1_000, .5
		if err := node.Decode(&n); err != nil {
			return nil, fail("%v", err)
		}
		if _, err := json.Marshal(n); err != nil {
			return nil, fail("%s does not exist in JSON", node.Value)
		}
		return n, nil
	}
	// "{{ id }}" alone keeps the type of the variable.
	if m := placeholder.FindStringSubmatchIndex(node.Value); m != nil && m[0] == 0 && m[1] == len(node.Value) {
		name := node.Value[m[2]:m[3]]
		v, ok := vars[name]
		if !ok {
			return nil, fail("%v", unknown(name, vars))
		}
		return v, nil
	}
	s, err := vars.Text(node.Value)
	if err != nil {
		return nil, fail("%v", err)
	}
	return s, nil
}
