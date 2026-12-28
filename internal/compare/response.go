package compare

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/finding"
)

// noise is what differs between two runs of base, by path. Elements of a list
// share a path.
type noise struct {
	value    map[string]bool // the value changes, type and presence still count
	presence map[string]bool // not always there, or of another type
	order    map[string]bool // elements come in any order
	// random values that are not references to a known record
	random map[string]bool
	// chance is set when something meaningful is random, not just a token
	chance bool
}

// compareResponse reports whether the response of base depends on chance.
func compareResponse(base, again, head driver.Response, learn, judge *pair, out *collector) (chance bool) {
	if base.Err != nil || again.Err != nil {
		return false // nothing reliable to compare with
	}
	if head.Err != nil {
		out.add(finding.NoAnswer, "", strconv.Itoa(base.Status), head.Err.Error(), true)
		return false
	}
	if base.Status != again.Status {
		return true
	}
	if base.Status != head.Status {
		kind := finding.Status
		if base.Status >= http.StatusBadRequest && head.Status < http.StatusBadRequest {
			kind = finding.Succeeds
		}
		out.add(kind, "", strconv.Itoa(base.Status), strconv.Itoa(head.Status), false)
		return false // another answer altogether, its fields say nothing new
	}
	compareHeaders(base.Header, again.Header, head.Header, judge, out)
	if base.TooLarge || again.TooLarge || head.TooLarge {
		return false // Incomplete says so
	}

	b, okBase := parseJSON(base.Body)
	a, okAgain := parseJSON(again.Body)
	h, okHead := parseJSON(head.Body)
	if !okBase || !okAgain || !okHead {
		if bytes.Equal(base.Body, again.Body) && !bytes.Equal(base.Body, head.Body) {
			x, y := firstDifference(string(base.Body), string(head.Body))
			out.add(finding.Body, "", x, y, false)
		}
		return false
	}
	n := &noise{value: map[string]bool{}, presence: map[string]bool{}, order: map[string]bool{}, random: map[string]bool{}}
	n.learn(learn, "$", "", b, a)
	(&jsonDiff{judge, n, out}).diff("$", "", b, h)
	return n.chance || len(n.presence) > 0
}

func parseJSON(body []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	_, err := dec.Token()
	return v, err == io.EOF
}

// firstDifference returns the first line that is not the same.
func firstDifference(a, b string) (x, y string) {
	la, lb := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := range max(len(la), len(lb)) {
		x, y = "", ""
		if i < len(la) {
			x = strings.TrimSpace(la[i])
		}
		if i < len(lb) {
			y = strings.TrimSpace(lb[i])
		}
		if x != y {
			break
		}
	}
	return x, y
}

func (n *noise) learn(p *pair, path, name string, x, y any) {
	if typeOf(x) != typeOf(y) {
		n.presence[path] = true
		return
	}
	switch x := x.(type) {
	case map[string]any:
		y := y.(map[string]any)
		for key, v := range x {
			if w, ok := y[key]; ok {
				n.learn(p, path+"."+key, key, v, w)
			} else {
				n.presence[path+"."+key] = true
			}
		}
		for key := range y {
			if _, ok := x[key]; !ok {
				n.presence[path+"."+key] = true
			}
		}
	case []any:
		y := y.([]any)
		if len(x) != len(y) {
			n.presence[path+"[]"] = true
		}
		d := &jsonDiff{p, n, nil}
		pairs, restX, restY := d.elements(path+"[]", name, x, y)
		if len(restX) == 0 && len(restY) == 0 && !slices.IsSorted(pairs) {
			n.order[path] = true
			return
		}
		for i := range min(len(x), len(y)) {
			n.learn(p, path+"[]", name, x[i], y[i])
		}
	default:
		if s, t := leaf(x), leaf(y); !p.same(name, s, t) {
			n.value[path], n.random[path] = true, true
			n.chance = n.chance || !isNonce(s)
		} else if s != t && p.ids[s][t] {
			n.value[path] = true
		}
	}
}

type jsonDiff struct {
	*pair
	noise *noise
	out   *collector
}

func (d *jsonDiff) diff(path, name string, x, y any) {
	if d.noise.presence[path] {
		return
	}
	volatile := d.noise.value[path]
	if tx, ty := typeOf(x), typeOf(y); tx != ty {
		switch {
		case ty == "null":
			d.out.add(finding.FieldNull, path, show(x), "null", volatile || isTime(x))
		case tx == "null":
			d.out.add(finding.Value, path, "null", show(y), volatile || isTime(y))
		default:
			d.out.add(finding.FieldType, path, tx+" "+show(x), ty+" "+show(y), true)
		}
		return
	}
	switch x := x.(type) {
	case map[string]any:
		y := y.(map[string]any)
		for _, key := range slices.Sorted(maps.Keys(x)) {
			at := path + "." + key
			if w, ok := y[key]; ok {
				d.diff(at, key, x[key], w)
			} else if !d.noise.presence[at] {
				d.out.add(finding.FieldMissing, at, show(x[key]), "", true)
			}
		}
		for _, key := range slices.Sorted(maps.Keys(y)) {
			at := path + "." + key
			if _, ok := x[key]; !ok && !d.noise.presence[at] {
				d.out.add(finding.FieldNew, at, "", show(y[key]), true)
			}
		}
	case []any:
		d.list(path, name, x, y.([]any))
	default:
		s, t := leaf(x), leaf(y)
		if d.same(name, s, t) || d.noise.random[path] {
			return
		}
		if refersToRecord(name, s) && d.ids.knows(s) {
			d.out.add(finding.Identity, path, s, t, true)
		} else {
			d.out.add(finding.Value, path, show(x), show(y), volatile)
		}
	}
}

func (d *jsonDiff) list(path, name string, x, y []any) {
	at := path + "[]"
	pairs, restX, restY := d.elements(at, name, x, y)
	if len(x) != len(y) {
		if !d.noise.presence[at] {
			d.out.add(finding.ListLength, path, strconv.Itoa(len(x)), strconv.Itoa(len(y)), false)
		}
	} else if len(restX) == 0 && !slices.IsSorted(pairs) && !d.noise.order[path] {
		d.out.add(finding.ListOrder, path, "", "", false)
	}
	for i := range min(len(restX), len(restY)) {
		d.diff(at, name, x[restX[i]], y[restY[i]])
	}
}

// elements pairs equal elements wherever they are. pairs holds, in the order of
// x, the position in y. The rest has no equal on the other side.
func (d *jsonDiff) elements(path, name string, x, y []any) (pairs, restX, restY []int) {
	byText := map[string][]int{}
	for i, v := range y {
		text := d.canonical(path, name, v, false)
		byText[text] = append(byText[text], i)
	}
	for i, v := range x {
		text := d.canonical(path, name, v, true)
		if at := byText[text]; len(at) > 0 {
			pairs = append(pairs, at[0])
			byText[text] = at[1:]
		} else {
			restX = append(restX, i)
		}
	}
	for _, at := range byText {
		restY = append(restY, at...)
	}
	slices.Sort(restY)
	return pairs, restX, restY
}

// canonical is equal for elements that mean the same. It may be different for
// some that do, those are then compared one by one.
func (d *jsonDiff) canonical(path, name string, v any, first bool) string {
	switch v := v.(type) {
	case map[string]any:
		var b strings.Builder
		for _, key := range slices.Sorted(maps.Keys(v)) {
			at := path + "." + key
			if !d.noise.presence[at] {
				fmt.Fprintf(&b, "%q:%s,", key, d.canonical(at, key, v[key], first))
			}
		}
		return "{" + b.String() + "}"
	case []any:
		parts := make([]string, len(v))
		for i, e := range v {
			parts[i] = d.canonical(path+"[]", name, e, first)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	text := leaf(v)
	if d.noise.random[path] {
		return typeOf(v)
	}
	if first && refersToRecord(name, text) && len(d.ids[text]) == 1 {
		for other := range d.ids[text] {
			text = other
		}
	}
	return typeOf(v) + strconv.Quote(text)
}

// isNonce recognizes tokens and short codes. They are random by design and
// nothing depends on their value.
func isNonce(s string) bool {
	if len(s) < 8 || strings.ContainsAny(s, " \t\n") {
		return false
	}
	has := func(from, to byte) bool {
		return strings.IndexFunc(s, func(r rune) bool { return r >= rune(from) && r <= rune(to) }) >= 0
	}
	lower, upper, digit := has('a', 'z'), has('A', 'Z'), has('0', '9')
	return digit && (lower || upper) || lower && upper && !strings.ContainsAny(s, "-_./")
}

func typeOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case json.Number:
		return "number"
	case []any:
		return "list"
	}
	return "object"
}

func leaf(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		// 1.0 and 1 are the same number.
		if f, err := v.Float64(); err == nil && strings.ContainsAny(v.String(), ".eE") {
			return strconv.FormatFloat(f, 'f', -1, 64)
		}
		return v.String()
	}
	return fmt.Sprint(v)
}

func isTime(v any) bool {
	_, ok := parseTime(leaf(v))
	return ok
}

func show(v any) string {
	data, _ := json.Marshal(v) // came from JSON
	return string(data)
}

// Headers that say nothing about behaviour, or only repeat what the body says.
var quietHeaders = []string{"Date", "Content-Length", "Connection", "Keep-Alive", "Transfer-Encoding", "Etag", "Last-Modified", "Server-Timing"}

func compareHeaders(base, again, head http.Header, judge *pair, out *collector) {
	b, a, h := headerValues(base), headerValues(again), headerValues(head)
	for _, name := range slices.Sorted(maps.Keys(b)) {
		other, stable := a[name]
		now, ok := h[name]
		switch {
		case !stable:
		case !ok:
			out.add(finding.HeaderMissing, name, b[name], "", true)
		case b[name] == other && !judge.same("", b[name], now):
			out.add(finding.Header, name, b[name], now, false)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(h)) {
		_, inBase := b[name]
		if _, inAgain := a[name]; !inBase && !inAgain {
			out.add(finding.HeaderNew, name, "", h[name], true)
		}
	}
}

// headerValues lists the headers. A cookie counts as one header for its value
// and one for its attributes.
func headerValues(h http.Header) map[string]string {
	out := map[string]string{}
	for name, values := range h {
		if name == "Set-Cookie" || slices.Contains(quietHeaders, name) {
			continue
		}
		out[name] = strings.Join(values, ", ")
	}
	for _, c := range (&http.Response{Header: h}).Cookies() {
		out["Set-Cookie "+c.Name] = c.Value
		c.Value = ""
		if !c.Expires.IsZero() {
			out["Set-Cookie "+c.Name+" expires"] = c.Expires.UTC().Format("2006-01-02T15:04:05Z")
		}
		c.Expires, c.RawExpires = time.Time{}, ""
		_, attributes, _ := strings.Cut(c.String(), ";")
		out["Set-Cookie "+c.Name+" attributes"] = strings.TrimSpace(attributes)
	}
	return out
}
