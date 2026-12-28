package httpegress

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"regexp"
	"strings"
	"unicode/utf8"
)

// boundary replaces the random one of multipart bodies, so that equal forms are
// equal bytes.
const boundary = "effectdiff-boundary"

var (
	// name=value, name: value and "name": "value" in text that has no format we know.
	pairs = regexp.MustCompile(`(?i)([\w.-]*(?:password|passwd|secret|api[_-]?key|token|credential|session)[\w.-]*["']?\s*[=:]\s*["']?)([^\s"'&<>,;}{\[\]]+)`)
	// <name>value</name>
	elements = regexp.MustCompile(`(?i)(<[\w:.-]*(?:password|passwd|secret|api[_-]?key|token|credential|session)[\w:.-]*(?:\s[^<>]*)?>)([^<]+)`)

	// The words in both of them.
	secretWords = []string{"password", "passwd", "secret", "apikey", "api_key", "api-key", "token", "credential", "session"}
)

// body hides secrets in a body. It returns the body as it is when there is
// nothing to hide, and the content type, which changes for multipart.
func (h *hider) body(contentType string, body []byte) ([]byte, string) {
	kind, params, _ := mime.ParseMediaType(contentType)
	switch {
	case len(body) == 0:
		return body, contentType
	case strings.HasPrefix(kind, "multipart/"):
		if out, err := h.multipart(body, params["boundary"]); err == nil {
			return out, kind + "; boundary=" + boundary
		}
	case kind == "application/x-www-form-urlencoded":
		before := len(h.seen)
		if out := h.query(string(body)); strings.Contains(out, "hidden") || len(h.seen) > before {
			return []byte(out), contentType
		}
		return body, contentType
	}
	if v, err := decodeJSON(body); err == nil {
		if v, changed := h.json(v, "", false); changed {
			return encodeJSON(v), contentType
		}
		return body, contentType
	}
	if !utf8.Valid(body) {
		return body, contentType
	}
	return []byte(h.lines(string(body))), contentType
}

// lines handles text, among it event streams and newline separated JSON.
func (h *hider) lines(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		data, event := strings.CutPrefix(line, "data:")
		if v, err := decodeJSON([]byte(data)); err == nil {
			if v, changed := h.json(v, "", false); changed {
				lines[i] = string(encodeJSON(v))
				if event {
					lines[i] = "data: " + lines[i]
				}
			}
			continue
		}
		if !mentionsSecret(line) {
			continue
		}
		for _, re := range []*regexp.Regexp{pairs, elements} {
			line = re.ReplaceAllStringFunc(line, func(m string) string {
				g := re.FindStringSubmatch(m)
				return g[1] + h.hide(g[2])
			})
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

// mentionsSecret reports whether pairs or elements can match s. They take a
// quarter of a second for 2 MB, and the service waits for its answer meanwhile.
func mentionsSecret(s string) bool {
	// Both ways, because (?i) takes the long s and the Kelvin sign for letters.
	s = strings.ToLower(strings.ToUpper(s))
	for _, word := range secretWords {
		if strings.Contains(s, word) {
			return true
		}
	}
	return false
}

func (h *hider) multipart(body []byte, from string) ([]byte, error) {
	r := multipart.NewReader(bytes.NewReader(body), from)
	var out bytes.Buffer
	w := multipart.NewWriter(&out)
	if err := w.SetBoundary(boundary); err != nil {
		return nil, err
	}
	for {
		part, err := r.NextRawPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, err
		}
		if secretParam(part.FormName()) {
			data = []byte(h.hide(string(data)))
		} else {
			data, _ = h.body(part.Header.Get("Content-Type"), data)
		}
		to, err := w.CreatePart(part.Header)
		if err != nil {
			return nil, err
		}
		if _, err := to.Write(data); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// decodeJSON reads one whole document and keeps numbers as written.
func decodeJSON(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one document")
	}
	return v, nil
}

// encodeJSON writes keys in order.
func encodeJSON(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v) // it was decoded from JSON
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}
