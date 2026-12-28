package httpegress

import (
	"net/http"
	"net/url"
	"slices"
)

// request is a request with its secrets hidden, the form in which it is
// reported, compared and stored.
type request struct {
	method, path, query string
	url                 string
	header              http.Header // as reported
	stored              http.Header
	body                []byte // without gzip
	// unreadable is a body with an encoding that hides secrets from us.
	unreadable bool
	hider      *hider
}

func newRequest(method string, u *url.URL, header http.Header, body []byte) request {
	h := &hider{}
	r := request{method: method, hider: h}
	r.header = h.header(header)
	r.header.Del("Proxy-Connection")
	plain, ok := decoded(header, body)
	r.unreadable = !ok && len(body) > 0
	r.stored = h.header(endToEnd(header))
	r.stored.Del("Content-Length")
	if ok {
		r.stored.Del("Content-Encoding")
	}
	var contentType string
	r.body, contentType = h.body(header.Get("Content-Type"), plain)
	if contentType != "" && contentType != header.Get("Content-Type") {
		r.stored.Set("Content-Type", contentType)
	}
	r.query = h.query(u.RawQuery)
	r.body = []byte(h.scrub(string(r.body)))
	h.scrubHeader(r.header)
	h.scrubHeader(r.stored)
	r.path = h.scrub(u.EscapedPath())
	if r.path == "" {
		r.path = "/"
	}
	shown := url.URL{Scheme: u.Scheme, Host: u.Host}
	r.url = shown.String() + r.path
	if r.query != "" {
		r.url += "?" + r.query
	}
	return r
}

// loose is what a request is compared by when no body matches.
func (r request) loose() string { return r.method + " " + r.path + "?" + r.query }

func (e entry) loose() string { return e.Method + " " + e.Path + "?" + e.Query }

// comparable makes bodies that mean the same equal.
func canonicalBody(body []byte) string {
	if v, err := decodeJSON(body); err == nil {
		return string(encodeJSON(v))
	}
	return string(body)
}

type playKey struct {
	target string
	index  int
}

// replay picks the recording for a request. Equal requests get the recordings in
// the order they were made, and the last one from then on.
func (p *Proxy) replay(target string, r request) (int, http.Header, []byte, bool) {
	s := p.Store
	s.mu.Lock()
	entries := slices.Clone(s.targets[target])
	s.mu.Unlock()

	var exact, loose []int
	body := canonicalBody(r.body)
	for i, e := range entries {
		// The file may have been edited by hand, so its side is brought into the
		// same form.
		h := &hider{}
		if e.Method != r.method || e.Path != r.path || h.query(e.Query) != r.query {
			continue
		}
		loose = append(loose, i)
		stored, _ := h.body(http.Header(e.Request.Header).Get("Content-Type"), e.Request.body())
		if canonicalBody(stored) == body {
			exact = append(exact, i)
		}
	}
	if len(exact) == 0 {
		exact = loose
	}
	if len(exact) == 0 {
		return 0, nil, nil, false
	}

	p.mu.Lock()
	if p.played == nil {
		p.played = map[playKey]bool{}
	}
	pick := exact[len(exact)-1]
	for _, i := range exact {
		if !p.played[playKey{target, i}] {
			pick = i
			break
		}
	}
	p.played[playKey{target, pick}] = true
	p.mu.Unlock()

	e := entries[pick]
	header := http.Header{}
	for k, v := range e.Response.Header {
		header[http.CanonicalHeaderKey(k)] = slices.Clone(v)
	}
	header.Del("Content-Length")
	return e.Status, header, e.Response.body(), true
}
