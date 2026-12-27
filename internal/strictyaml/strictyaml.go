// Package strictyaml decodes YAML and points at the line of every mistake.
package strictyaml

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Error points at the line that has to change.
type Error struct {
	File string
	Line int
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("%s:%d: %s", e.File, e.Line, e.Msg) }

// Decode reads data into out and returns the document for LineOf. Keys without a
// field in out are errors.
func Decode(file string, data []byte, out any) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.NewDecoder(bytes.NewReader(data)).Decode(&doc); errors.Is(err, io.EOF) {
		return nil, &Error{file, 1, "the file is empty"}
	} else if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, &Error{file, root.Line, "expected keys with values at the top level"}
	}
	if errs := unknownKeys(file, root, reflect.TypeOf(out).Elem()); len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if err := root.Decode(out); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return root, nil
}

// unknownKeys compares the keys in node with the yaml tags of t.
func unknownKeys(file string, node *yaml.Node, t reflect.Type) []error {
	if t == reflect.TypeFor[yaml.Node]() {
		return nil // free-form content
	}
	var errs []error
	switch {
	case node.Kind == yaml.SequenceNode && t.Kind() == reflect.Slice:
		for _, item := range node.Content {
			errs = append(errs, unknownKeys(file, item, t.Elem())...)
		}
		return errs
	case node.Kind == yaml.MappingNode && t.Kind() == reflect.Map:
		for i := 1; i < len(node.Content); i += 2 {
			errs = append(errs, unknownKeys(file, node.Content[i], t.Elem())...)
		}
		return errs
	case node.Kind != yaml.MappingNode || t.Kind() != reflect.Struct:
		return nil
	}
	fields := map[string]reflect.Type{}
	var names []string
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if name == "-" {
			continue
		}
		fields[name] = f.Type
		names = append(names, name)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if ft, ok := fields[key.Value]; ok {
			errs = append(errs, unknownKeys(file, value, ft)...)
			continue
		}
		errs = append(errs, &Error{file, key.Line, fmt.Sprintf("unknown key %q%s", key.Value, Suggest(key.Value, names))})
	}
	return errs
}

// LineOf finds the line of a nested key, or of its closest existing parent.
func LineOf(node *yaml.Node, path ...string) int {
	line := max(node.Line, 1)
	for _, name := range path {
		found := false
		for i := 0; node.Kind == yaml.MappingNode && i+1 < len(node.Content); i += 2 {
			if node.Content[i].Value == name {
				line, node, found = node.Content[i].Line, node.Content[i+1], true
				break
			}
		}
		if !found {
			break
		}
	}
	return line
}

// Suggest ends an "unknown name" message with the closest known name.
func Suggest(got string, known []string) string {
	known = slices.Sorted(slices.Values(known))
	best, bestDistance := "", 3
	for _, k := range known {
		if d := distance(strings.ToLower(got), k); d < bestDistance {
			best, bestDistance = k, d
		}
	}
	if best != "" {
		return fmt.Sprintf(", did you mean %q?", best)
	}
	return ", expected one of: " + strings.Join(known, ", ")
}

// distance is the Levenshtein distance between a and b.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			cost := 1
			if a[i] == b[j] {
				cost = 0
			}
			diagonal, row[j+1] = row[j+1], min(row[j+1]+1, row[j]+1, diagonal+cost)
		}
	}
	return row[len(b)]
}
