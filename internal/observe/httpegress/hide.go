package httpegress

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const hidden = "(hidden)"

var (
	secretParts = []string{"password", "passwd", "passphrase", "secret", "apikey", "credential", "session",
		"token", "authorization", "cookie", "privatekey", "signature", "authkey", "accesskey"}
	// Names that contain one of those words and are no secret. Hiding them
	// would break a service that replays the answer.
	harmlessEnds = []string{"type", "expiresin", "expiresat", "expiry", "count", "limit", "url", "uri", "endpoint"}
)

func normal(name string) string {
	return strings.NewReplacer("-", "", "_", "", " ", "", ".", "", "[", "", "]", "").Replace(strings.ToLower(name))
}

// secretName reports whether a field or header of this name holds a secret.
func secretName(name string) bool {
	n := normal(name)
	if n == "auth" || n == "pwd" {
		return true
	}
	for _, end := range harmlessEnds {
		if strings.HasSuffix(n, end) {
			return false
		}
	}
	return slices.ContainsFunc(secretParts, func(p string) bool { return strings.Contains(n, p) })
}

// secretParam is secretName for query and form, where short names are used.
func secretParam(name string) bool {
	switch normal(name) {
	case "key", "sig":
		return true
	}
	return secretName(name)
}

// hider replaces secrets and remembers them, to find copies of them in places
// that have no telling name, such as an error message that quotes the key.
type hider struct{ seen []string }

func (h *hider) hide(value string) string {
	// Short values would match all over the place.
	if len(value) >= 8 && value != hidden {
		h.seen = append(h.seen, value)
		if _, token, ok := strings.Cut(value, " "); ok && len(token) >= 8 {
			h.seen = append(h.seen, token) // "Bearer <token>"
		}
	}
	return hidden
}

func (h *hider) scrub(s string) string {
	for _, v := range h.seen {
		s = strings.ReplaceAll(s, v, hidden)
	}
	return s
}

// scrubHeader removes from all values what was hidden anywhere else.
func (h *hider) scrubHeader(header http.Header) {
	for _, values := range header {
		for i := range values {
			values[i] = h.scrub(values[i])
		}
	}
}

func (h *hider) header(in http.Header) http.Header {
	out := http.Header{}
	for name, values := range in {
		for _, v := range values {
			switch {
			case secretName(name) && !isCount(name, v):
				v = h.hide(v)
			default:
				v = h.urlText(v)
			}
			out[name] = append(out[name], v)
		}
	}
	return out
}

// query hides secrets in an encoded query or form and sorts it by key.
func (h *hider) query(raw string) string {
	// What does not parse is left out rather than kept unread.
	q, _ := url.ParseQuery(raw)
	for name, values := range q {
		for i := range values {
			if secretParam(name) {
				values[i] = h.hide(values[i])
			} else {
				values[i] = h.scrub(values[i])
			}
		}
	}
	return q.Encode()
}

// urlText hides secrets in a value that is a URL.
func (h *hider) urlText(s string) string {
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") && !strings.HasPrefix(s, "/") {
		return s
	}
	u, err := url.Parse(s)
	if err != nil || u.User == nil && u.RawQuery == "" {
		return s
	}
	q, _ := url.ParseQuery(u.RawQuery)
	found := u.User != nil
	for name, values := range q {
		if secretParam(name) {
			found = true
			for i := range values {
				values[i] = h.hide(values[i])
			}
		}
	}
	if !found {
		return s
	}
	if u.User != nil {
		if pw, ok := u.User.Password(); ok {
			h.hide(pw)
		}
		u.User = nil
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// json hides secrets in a decoded document and reports whether it changed it.
// all is set below a name that holds nothing but secrets.
func (h *hider) json(v any, name string, all bool) (any, bool) {
	changed := false
	switch v := v.(type) {
	case map[string]any:
		n := normal(name)
		all = all || secretName(name) && (strings.Contains(n, "credential") || strings.Contains(n, "secret") ||
			strings.Contains(n, "password"))
		for k, child := range v {
			out, c := h.json(child, k, all)
			v[k], changed = out, changed || c
		}
	case []any:
		for i, child := range v {
			out, c := h.json(child, name, all)
			v[i], changed = out, changed || c
		}
	case string:
		if (all || secretName(name)) && v != "" && v != hidden {
			return h.hide(v), true
		}
		out := h.urlText(v)
		return out, out != v
	case json.Number:
		// "max_tokens" and the like are numbers of tokens.
		if (all || secretName(name)) && !strings.HasSuffix(normal(name), "tokens") {
			h.hide(v.String())
			return hidden, true
		}
	}
	return v, changed
}

// isCount recognizes rate limits such as "X-RateLimit-Remaining-Tokens: 100".
func isCount(name, v string) bool {
	return strings.HasSuffix(normal(name), "tokens") && v != "" && v[0] >= '0' && v[0] <= '9'
}
