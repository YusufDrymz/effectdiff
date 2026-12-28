package compare

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// identities says which value of one run stands for which value of the other.
// The only proof accepted is that the database or the service generated both at
// the same point.
type identities map[string]map[string]bool

func (ids identities) add(a, b string) {
	if ids[a] == nil {
		ids[a] = map[string]bool{}
	}
	ids[a][b] = true
}

func (ids identities) knows(a string) bool { return len(ids[a]) > 0 }

func findIdentities(a, b []loaded) identities {
	ids := identities{}
	for i := range min(len(a), len(b)) {
		for j := range min(len(a[i].steps), len(b[i].steps)) {
			p := &pair{a: a[i].steps[j], b: b[i].steps[j]}
			generatedKeys(ids, p)
			pairs, _, _ := match(p, p.a.writes, p.b.writes)
			for _, m := range pairs {
				if m[0].verb != "insert" && m[0].verb != "incr" {
					continue
				}
				for k := range min(len(m[0].returned), len(m[1].returned)) {
					// RETURNING * also gives back what the service has sent.
					if x, y := m[0].returned[k], m[1].returned[k]; !x.null && !y.null && !carries(m, x.text, y.text) {
						ids.add(x.text, y.text)
					}
				}
				// Ids made by the service. A later pair for a known id is a
				// reference, and whether that is right is what has to be checked.
				for k := range min(len(m[0].values), len(m[1].values)) {
					x, y := m[0].values[k].text, m[1].values[k].text
					if isUUID(x) && isUUID(y) && !ids.knows(x) {
						ids.add(x, y)
					}
				}
			}
		}
	}
	return ids
}

// carries reports whether both statements were sent these values in the same
// place. The database did not make them up then.
func carries(m [2]*query, x, y string) bool {
	for i := range min(len(m[0].values), len(m[1].values)) {
		if m[0].values[i].text == x && m[1].values[i].text == y {
			return true
		}
	}
	return false
}

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

func isUUID(s string) bool { return uuid.MatchString(s) }

// refersToRecord tells ids from other numbers. Without it a quantity of 4 would
// count as equal to 5 just because order 4 became order 5.
func refersToRecord(name, text string) bool {
	return isUUID(text) || name == "id" || strings.HasSuffix(name, "_id") || strings.HasSuffix(name, "Id") ||
		strings.HasSuffix(name, "ID") || strings.HasSuffix(name, "_ids") || strings.HasSuffix(name, "Ids")
}

// pair is a step of two runs, with what is needed to compare values.
type pair struct {
	a, b *step
	ids  identities
}

func (p *pair) sameValue(x, y value) bool {
	if x.null || y.null {
		return x.null == y.null
	}
	return p.same(x.name, x.text, y.text)
}

// same reports whether x in one run means the same as y in the other. An empty
// name stands for a value of unknown origin, which may be an id.
func (p *pair) same(name, x, y string) bool {
	switch {
	case x == y:
		return true
	case (name == "" || refersToRecord(name, x)) && p.ids[x][y]:
		return true
	case p.sameTime(x, y):
		return true
	}
	return p.sameLink(x, y) || p.sameToken(x, y)
}

// sameLink compares paths and URLs part by part, they often contain ids.
func (p *pair) sameLink(x, y string) bool {
	if !strings.Contains(x, "/") || !strings.Contains(y, "/") {
		return false
	}
	split := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune("/?&=#", r) })
	}
	a, b := split(x), split(y)
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && !p.ids[a[i]][b[i]] {
			return false
		}
	}
	return true
}

// Two runs do not take exactly the same time.
const clockTolerance = 3 * time.Second

// sameTime compares times relative to the request and to the creation of the
// test data. Two runs of base alone would not show that a value follows the
// clock when both happen within the same second.
func (p *pair) sameTime(x, y string) bool {
	a, ok := parseTime(x)
	if !ok {
		return false
	}
	b, ok := parseTime(y)
	if !ok {
		return false
	}
	for _, ref := range [][2]time.Time{{p.a.started, p.b.started}, {p.a.seeded, p.b.seeded}} {
		if d := a.Sub(ref[0]) - b.Sub(ref[1]); d.Abs() <= clockTolerance {
			return true
		}
	}
	return false
}

var timeLayouts = []string{
	time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999Z07",
	"2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999", time.RFC1123,
}

func parseTime(s string) (time.Time, bool) {
	if len(s) < 10 || len(s) > 40 {
		return time.Time{}, false
	}
	if n, err := strconv.ParseFloat(s, 64); err == nil {
		// Unix time in seconds or milliseconds, between 2001 and 2100.
		switch {
		case n >= 1e9 && n < 4.1e9:
			return time.UnixMilli(int64(n * 1000)), true
		case n >= 1e12 && n < 4.1e12:
			return time.UnixMilli(int64(n)), true
		}
		return time.Time{}, false
	}
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// sameToken looks into JSON Web Tokens. Issued within the same second they are
// equal in both runs of base, but not in head.
func (p *pair) sameToken(x, y string) bool {
	a, b := claims(x), claims(y)
	if a == nil || b == nil || len(a) != len(b) {
		return false
	}
	for name, v := range a {
		w, ok := b[name]
		if !ok {
			return false
		}
		if name == "jti" {
			continue // random by definition
		}
		s, _ := json.Marshal(v)
		t, _ := json.Marshal(w)
		if !p.same(name, strings.Trim(string(s), `"`), strings.Trim(string(t), `"`)) {
			return false
		}
	}
	return true
}

func claims(s string) map[string]any {
	parts := strings.Split(strings.TrimPrefix(s, "Bearer "), ".")
	if len(parts) != 3 || !strings.HasPrefix(parts[0], "eyJ") {
		return nil
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	var out map[string]any
	if dec.Decode(&out) != nil {
		return nil
	}
	return out
}
