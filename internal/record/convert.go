package record

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Recording is a finished scenario.
type Recording struct {
	Scenario []byte
	// Secrets are the values of {{ env.NAME }}. They do not belong in the file.
	Secrets  map[string]string
	Statuses []int // of the recorded responses
	Notes    []string
}

// ErrEmpty means there was nothing worth keeping.
var ErrEmpty = errors.New("no request was recorded")

type step struct {
	Request string            `yaml:"request"`
	Headers map[string]string `yaml:"headers,omitempty"`
	Body    *yaml.Node        `yaml:"body,omitempty"`
	Form    map[string]string `yaml:"form,omitempty"`
	Text    string            `yaml:"text,omitempty"`
	Save    map[string]string `yaml:"save,omitempty"`
}

// Convert writes a scenario that repeats the exchanges. Values that came from
// a response are taken from the response again.
func Convert(name string, all []Exchange) (*Recording, error) {
	all = filter(all)
	if len(all) == 0 {
		return nil, ErrEmpty
	}
	c := converter{links: newLinks(len(all)), notes: map[string]bool{}, cookies: map[string]bool{}}
	steps := make([]step, len(all))
	r := &Recording{}
	for i, e := range all {
		steps[i] = c.step(e)
		c.remember(e)
		c.links.learn(i, e)
		r.Statuses = append(r.Statuses, e.Status)
	}
	for i := range steps {
		steps[i].Save = c.links.saves[i]
	}

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(struct {
		Name  string `yaml:"name"`
		Steps []step `yaml:"steps"`
	}{name, steps}); err != nil {
		return nil, err
	}
	r.Scenario, r.Secrets, r.Notes = out.Bytes(), c.links.secrets, slices.Sorted(maps.Keys(c.notes))
	return r, nil
}

type converter struct {
	links   *links
	notes   map[string]bool
	cookies map[string]bool // that a response has set
}

func (c *converter) note(format string, args ...any) { c.notes[fmt.Sprintf(format, args...)] = true }

// remember keeps what the client sent. When a later response repeats it, it is
// still the client's value.
func (c *converter) remember(e Exchange) {
	for _, seg := range strings.Split(e.URL.Path, "/") {
		c.links.known[seg] = true
	}
	for _, values := range e.URL.Query() {
		for _, v := range values {
			c.links.known[v] = true
		}
	}
	var doc yaml.Node
	if isJSON(e.RequestHeader) && yaml.Unmarshal(e.RequestBody, &doc) == nil {
		var walk func(n *yaml.Node)
		walk = func(n *yaml.Node) {
			if n.Kind == yaml.ScalarNode {
				c.links.known[n.Value] = true
			}
			for _, child := range n.Content {
				walk(child)
			}
		}
		walk(&doc)
	}
	for _, cookie := range (&http.Response{Header: e.ResponseHeader}).Cookies() {
		c.cookies[cookie.Name] = true
	}
}

func (c *converter) step(e Exchange) step {
	s := step{Request: e.Method + " " + c.path(e.URL), Headers: c.headers(e)}
	if len(e.RequestBody) == 0 {
		return s
	}
	switch t := mediaType(e.RequestHeader); {
	case isJSON(e.RequestHeader):
		// JSON is YAML, and this keeps the order of the fields and large numbers.
		var doc yaml.Node
		if err := yaml.Unmarshal(e.RequestBody, &doc); err != nil || len(doc.Content) == 0 {
			s.Text = string(e.RequestBody)
			break
		}
		c.body(doc.Content[0], "")
		s.Body = doc.Content[0]
	case t == "application/x-www-form-urlencoded":
		form, err := url.ParseQuery(string(e.RequestBody))
		if err != nil {
			s.Text = string(e.RequestBody)
			break
		}
		s.Form = map[string]string{}
		for name, values := range form {
			s.Form[name] = c.value(values[0], name, false)
			if len(values) > 1 {
				c.note("%s: the form field %s was sent several times, only the first value is kept", s.Request, name)
			}
		}
	case t == "multipart/form-data":
		c.note("%s: uploads are not recorded, add the file under \"files\"", s.Request)
	case utf8.Valid(e.RequestBody):
		s.Text = string(e.RequestBody)
	default:
		c.note("%s: the binary body is not recorded", s.Request)
	}
	return s
}

// value replaces a value of a request by a variable where that is needed.
func (c *converter) value(v, name string, inPath bool) string {
	if v == "" || strings.Contains(v, "{{") {
		return v
	}
	if variable, ok := c.links.find(v, name, inPath); ok {
		return "{{ " + variable + " }}"
	}
	for _, secret := range c.links.secrets {
		if secret == v {
			return "{{ " + c.links.secret(name, v) + " }}"
		}
	}
	if sensitive.MatchString(name) {
		return "{{ " + c.links.secret(name, v) + " }}"
	}
	return v
}

func (c *converter) path(u *url.URL) string {
	// Following a redirect. Only when the address cannot be put together from ids.
	if strings.Contains(u.Path, "/") && !c.links.known[u.RequestURI()] {
		if o := c.links.origins[u.RequestURI()]; len(o) > 0 && !c.linkable(u) {
			return "{{ " + c.links.variable(o[0]) + " }}"
		}
	}
	segments := strings.Split(u.EscapedPath(), "/")
	for i, seg := range segments {
		plain, err := url.PathUnescape(seg)
		if err != nil {
			continue
		}
		if v := c.value(plain, "", true); v != plain {
			segments[i] = v
		}
	}
	out := strings.Join(segments, "/")
	if u.RawQuery == "" {
		return out
	}
	parts := strings.Split(u.RawQuery, "&")
	for i, part := range parts {
		rawName, rawValue, ok := strings.Cut(part, "=")
		name, err1 := url.QueryUnescape(rawName)
		plain, err2 := url.QueryUnescape(rawValue)
		if !ok || err1 != nil || err2 != nil {
			continue
		}
		if v := c.value(plain, name, false); v != plain {
			parts[i] = rawName + "=" + v
		}
	}
	return out + "?" + strings.Join(parts, "&")
}

// linkable reports whether every id in the path is known from a response, or
// there is none.
func (c *converter) linkable(u *url.URL) bool {
	for _, seg := range strings.Split(u.Path, "/") {
		if (uuid.MatchString(seg) || digits.MatchString(seg)) && len(c.links.origins[seg]) == 0 {
			return false
		}
	}
	return true
}

func (c *converter) body(n *yaml.Node, name string) {
	switch n.Kind {
	case yaml.MappingNode:
		n.Style = 0
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i]
			if plainKey.MatchString(key.Value) {
				key.Style = 0
			}
			c.body(n.Content[i+1], key.Value)
		}
	case yaml.SequenceNode:
		n.Style = 0
		for _, item := range n.Content {
			c.body(item, name)
		}
	case yaml.ScalarNode:
		if n.Tag == "!!null" || n.Tag == "!!bool" {
			return
		}
		// A variable that stands alone keeps its type, so a number stays one.
		if v := c.value(n.Value, name, false); v != n.Value {
			n.Value, n.Tag, n.Style = v, "!!str", yaml.DoubleQuotedStyle
		}
	}
}

// plainKey needs no quotes in YAML, unlike "yes" or "1".
var plainKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{2,}$`)

// Headers a browser or client adds by itself, or that effectdiff sets.
var ordinary = []string{
	"Accept", "Accept-Encoding", "Accept-Language", "Cache-Control", "Connection", "Content-Length", "Cookie", "Dnt", "Host",
	"If-Modified-Since", "If-None-Match", "Origin", "Pragma", "Priority", "Referer", "Te", "Upgrade-Insecure-Requests", "User-Agent",
	"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Requested-With", "Purpose",
}

func (c *converter) headers(e Exchange) map[string]string {
	out := map[string]string{}
	for name := range e.RequestHeader {
		value := e.RequestHeader.Get(name)
		switch {
		case slices.Contains(ordinary, name) || strings.HasPrefix(name, "Sec-") || strings.HasPrefix(name, ":"):
			continue
		case name == "Content-Type":
			t := mediaType(e.RequestHeader)
			if t == "application/json" || t == "application/x-www-form-urlencoded" || t == "multipart/form-data" || len(e.RequestBody) == 0 {
				continue
			}
		case name == "Authorization":
			// "Bearer abc" and "Token abc" carry the token as their second word.
			if scheme, token, ok := strings.Cut(value, " "); ok {
				out[name] = scheme + " " + c.value(token, "authorization", false)
				continue
			}
		}
		out[name] = c.value(value, name, false)
	}
	for _, cookie := range (&http.Request{Header: e.RequestHeader}).Cookies() {
		if !c.cookies[cookie.Name] {
			c.note("the cookie %s was there before the recording started and is left out", cookie.Name)
		}
	}
	return out
}
