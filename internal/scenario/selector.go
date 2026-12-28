package scenario

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// selector finds a value in a response: "$.data.items[0].id" in a JSON body, or
// "header Location" or "cookie csrf".
type selector struct {
	header string
	cookie string
	path   []any // string for a key, int for an index
}

var selectorPart = regexp.MustCompile(`^(?:\.([A-Za-z_][A-Za-z0-9_-]*)|\[(\d+)\]|\["([^"]*)"\])`)

func parseSelector(s string) (selector, error) {
	if name, ok := strings.CutPrefix(s, "header "); ok && strings.TrimSpace(name) != "" {
		return selector{header: strings.TrimSpace(name)}, nil
	}
	if name, ok := strings.CutPrefix(s, "cookie "); ok && strings.TrimSpace(name) != "" {
		return selector{cookie: strings.TrimSpace(name)}, nil
	}
	rest, ok := strings.CutPrefix(s, "$")
	bad := fmt.Errorf(`cannot read %q, expected something like "$.data[0].id", "header Location" or "cookie csrf"`, s)
	if !ok {
		return selector{}, bad
	}
	var sel selector
	for rest != "" {
		m := selectorPart.FindStringSubmatch(rest)
		if m == nil {
			return selector{}, bad
		}
		rest = rest[len(m[0]):]
		switch {
		case m[1] != "":
			sel.path = append(sel.path, m[1])
		case m[2] != "":
			i, err := strconv.Atoi(m[2])
			if err != nil {
				return selector{}, bad
			}
			sel.path = append(sel.path, i)
		default:
			sel.path = append(sel.path, m[3])
		}
	}
	return sel, nil
}

// Extract adds the values the step wants from the response to vars.
func (s *Step) Extract(header http.Header, body []byte, vars Vars) error {
	for name, from := range s.Save {
		sel, err := parseSelector(from)
		if err != nil {
			return err
		}
		v, err := sel.find(header, body)
		if err != nil {
			return fmt.Errorf("cannot save %q from %s: %w", name, from, err)
		}
		vars[name] = v
	}
	return nil
}

func (sel selector) find(header http.Header, body []byte) (any, error) {
	if sel.header != "" {
		if len(header.Values(sel.header)) == 0 {
			return nil, errors.New("the response has no such header")
		}
		return header.Get(sel.header), nil
	}
	if sel.cookie != "" {
		for _, c := range (&http.Response{Header: header}).Cookies() {
			if c.Name == sel.cookie {
				return c.Value, nil
			}
		}
		return nil, errors.New("the response sets no such cookie")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber() // ids can be larger than a float64 holds exactly
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, errors.New("the response is not JSON")
	}
	for _, part := range sel.path {
		switch part := part.(type) {
		case string:
			m, _ := v.(map[string]any)
			next, ok := m[part]
			if !ok {
				return nil, fmt.Errorf("the response has no %q there", part)
			}
			v = next
		case int:
			list, _ := v.([]any)
			if part >= len(list) {
				return nil, fmt.Errorf("the response has no element %d there", part)
			}
			v = list[part]
		}
	}
	return v, nil
}
