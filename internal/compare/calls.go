package compare

import (
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/observe"
)

// remoteCall is what is sent to another service, in parts that can be compared.
type remoteCall struct {
	*observe.Call
	path []value // the parts of the path that look like ids
	args any     // the query, as if it were JSON
	body any
	json bool // the body could be read
}

// Parts of a path that stand for a record: numbers, UUIDs, long hex strings and
// prefixed ids such as "cus_9s6XKzkNRiz8i3".
var idInPath = regexp.MustCompile(`^(\d+|[0-9a-fA-F-]{16,}|[a-z]{2,8}_[0-9A-Za-z]*\d[0-9A-Za-z]*)$`)

// callShape is the call without its values, "POST payments /charges/{id}".
func callShape(source string, c *observe.Call) *shape {
	s, _ := splitCall(source, c)
	return s
}

func splitCall(source string, c *observe.Call) (s *shape, ids []value) {
	target := strings.TrimPrefix(source, "http.")
	path := "/"
	if u, err := url.Parse(c.URL); err == nil {
		if target == "" {
			target = u.Host
		}
		path = u.Path
	}
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if idInPath.MatchString(part) {
			ids = append(ids, value{name: "id", text: part})
			parts[i] = "{id}"
		}
	}
	return &shape{class: remote, verb: c.Method, text: c.Method + " " + target + " " + strings.Join(parts, "/")}, ids
}

func loadCall(source string, c *observe.Call) *query {
	s, ids := splitCall(source, c)
	q := &query{shape: s, call: c, values: slices.Clone(ids)}
	parts := q.parts(ids)
	// Flat, this is enough to tell whether two calls are equal.
	q.values = append(append(q.values, leaves("", parts.args)...), leaves("", parts.body)...)
	return q
}

// parts takes the call apart. ids are those in the path, nil to find them.
func (q *query) parts(ids []value) remoteCall {
	r := remoteCall{Call: q.call, path: ids}
	if ids == nil {
		_, r.path = splitCall("", q.call)
	}
	if u, err := url.Parse(q.call.URL); err == nil {
		r.args = formValues(u.Query())
	}
	r.body, r.json = parseJSON(q.call.Body)
	if !r.json {
		r.body = string(q.call.Body)
		if strings.HasPrefix(q.call.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			if form, err := url.ParseQuery(string(q.call.Body)); err == nil {
				r.body, r.json = formValues(form), true
			}
		}
	}
	return r
}

func formValues(form url.Values) any {
	out := map[string]any{}
	for name, values := range form {
		if len(values) == 1 {
			out[name] = values[0]
			continue
		}
		list := make([]any, len(values))
		for i, v := range values {
			list[i] = v
		}
		out[name] = list
	}
	return out
}

// leaves lists the values in a JSON document. The names of the fields are part
// of it, a renamed field is another value.
func leaves(name string, v any) (out []value) {
	switch v := v.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			out = append(out, value{text: "." + key})
			out = append(out, leaves(key, v[key])...)
		}
		return out
	case []any:
		for _, e := range v {
			out = append(out, leaves(name, e)...)
		}
		return append(out, value{text: strconv.Itoa(len(v))})
	case nil:
		return []value{{name: name, null: true}}
	}
	return []value{{name: name, text: leaf(v)}, {text: typeOf(v)}}
}

// isAbout reports whether the finding is about calls like q.
func isAbout(f finding.Finding, q *query) bool {
	return f.Subject == q.text || strings.HasPrefix(f.Subject, q.text+" ")
}

func compareCalls(base, again, head *step, learn, judge *pair, out *collector) {
	pairs, lost, added := match(judge, base.calls, head.calls)
	lost, added = settled(lost, added, base.calls, again.calls, head.calls)

	before, now := counts(base.calls), counts(head.calls)
	done := map[string]bool{}
	for _, q := range slices.Concat(lost, added) {
		if done[q.text] {
			continue
		}
		done[q.text] = true
		switch b, h := before[q.text], now[q.text]; {
		case h == 0:
			out.add(finding.CallLost, q.text, "", "", false)
		case b == 0:
			out.add(finding.CallNew, q.text, "", "", false)
		default:
			out.add(finding.CallCount, q.text, strconv.Itoa(b), strconv.Itoa(h), false)
		}
	}

	noises := callNoise(learn, base.calls, again.calls)
	for _, m := range pairs {
		if !slices.EqualFunc(m[0].values, m[1].values, judge.sameValue) || !slices.Equal(credentials(m[0]), credentials(m[1])) {
			diffCall(judge, noises[m[0].text], m[0], m[1], out)
		}
	}
	compareOutcomes(noises, pairs, out)
}

type callVariation struct {
	args, body *noise
	path       map[int]bool
	text       bool // a body that is not JSON
	status     bool
	mediaType  bool
}

func newNoise() *noise {
	return &noise{value: map[string]bool{}, presence: map[string]bool{}, order: map[string]bool{}, random: map[string]bool{}}
}

// callNoise learns what varies between two runs of base, by shape.
func callNoise(learn *pair, base, again []*query) map[string]*callVariation {
	out := map[string]*callVariation{}
	for _, q := range base {
		if out[q.text] == nil {
			out[q.text] = &callVariation{args: newNoise(), body: newNoise(), path: map[int]bool{}}
		}
	}
	pairs, _, _ := match(learn, base, again)
	for _, m := range pairs {
		n, x, y := out[m[0].text], m[0].parts(nil), m[1].parts(nil)
		for i := range x.path {
			if !learn.sameValue(x.path[i], y.path[i]) {
				n.path[i] = true
			}
		}
		n.args.learn(learn, "?", "", x.args, y.args)
		n.body.learn(learn, "$", "", x.body, y.body)
		n.text = n.text || !x.json && x.body != y.body
		n.status = n.status || status(m[0].call) != status(m[1].call)
		n.mediaType = n.mediaType || mediaType(m[0].call) != mediaType(m[1].call)
	}
	return out
}

func diffCall(judge *pair, n *callVariation, b, h *query, out *collector) {
	x, y := b.parts(nil), h.parts(nil)
	for i := range x.path { // equal shapes have equally many
		if v, w := x.path[i], y.path[i]; !judge.sameValue(v, w) && !n.path[i] {
			out.add(finding.Identity, b.text, v.text, w.text, true)
		}
	}

	// The differences inside the documents are found like those in a response.
	// What they mean is another matter: nobody can say whether the other service
	// needs the field that is gone.
	inside := &collector{scenario: out.scenario, step: out.step, request: out.request, inner: true}
	(&jsonDiff{judge, n.args, inside}).diff("?", "", x.args, y.args)
	switch {
	case x.json && y.json:
		(&jsonDiff{judge, n.body, inside}).diff("$", "", x.body, y.body)
	case !n.text && !judge.same("", string(b.call.Body), string(h.call.Body)):
		was, is := firstDifference(string(b.call.Body), string(h.call.Body))
		inside.add(finding.Value, "body", was, is, false)
	}
	for _, f := range inside.findings {
		subject := b.text + " " + strings.Replace(f.Subject, "?.", "?", 1)
		switch f.Kind {
		case finding.ListOrder:
		case finding.Identity:
			out.add(finding.Identity, subject, f.Base, f.Head, true)
		case finding.ListLength:
			out.add(finding.CallValue, subject, f.Base+" elements", f.Head+" elements", false)
		default:
			// A value of which the finding says that it is volatile has no place in
			// the fingerprint, but which one that was is not known here.
			volatile := isTime(f.Base) || isTime(f.Head) || isUUID(strings.Trim(f.Base+f.Head, `"`))
			out.add(finding.CallValue, subject, orNothing(f.Base), orNothing(f.Head), volatile)
		}
	}

	was, is := credentials(b), credentials(h)
	for _, name := range was {
		if !slices.Contains(is, name) {
			out.add(finding.CallValue, b.text+" header "+name, present, nothing, false)
		}
	}
	for _, name := range is {
		if !slices.Contains(was, name) {
			out.add(finding.CallValue, b.text+" header "+name, nothing, present, false)
		}
	}
}

// What a finding says instead of a value.
const present, nothing = "sent", "nothing"

func orNothing(s string) string {
	if s == "" {
		return nothing
	}
	return s
}

// credentials lists the headers another service decides by. Whether they are
// sent matters, their value is secret or random. The rest is up to the client
// library.
func credentials(q *query) (out []string) {
	for _, name := range []string{"Authorization", "Idempotency-Key", "X-Api-Key"} {
		if q.call.Header.Get(name) != "" {
			out = append(out, name)
		}
	}
	return out
}
