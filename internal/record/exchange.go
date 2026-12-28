// Package record turns requests that were observed into scenarios.
package record

import (
	"bytes"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
)

// Exchange is a request with its response.
type Exchange struct {
	Method         string
	URL            *url.URL // path and query
	RequestHeader  http.Header
	RequestBody    []byte
	Status         int
	ResponseHeader http.Header
	ResponseBody   []byte
	ResponseCut    bool // the body was longer than what is kept
}

func mediaType(h http.Header) string {
	t, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	return t
}

func isJSON(h http.Header) bool {
	t := mediaType(h)
	return t == "application/json" || strings.HasSuffix(t, "+json")
}

var assets = []string{
	".js", ".mjs", ".css", ".map", ".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp", ".avif", ".ico", ".woff", ".woff2", ".ttf",
	".mp4", ".webm", ".webmanifest",
}

// relevant leaves out what a browser loads around the actual requests.
func relevant(e Exchange) bool {
	if e.Method == http.MethodOptions || e.Method == http.MethodHead || e.Status == 0 || e.Status == http.StatusSwitchingProtocols {
		return false
	}
	if e.Method != http.MethodGet {
		return true
	}
	t := mediaType(e.ResponseHeader)
	for _, prefix := range []string{"image/", "font/", "video/", "audio/", "text/css", "text/javascript", "application/javascript", "text/event-stream"} {
		if strings.HasPrefix(t, prefix) {
			return false
		}
	}
	return !slices.Contains(assets, strings.ToLower(path.Ext(e.URL.Path)))
}

// filter keeps the relevant requests. A page that polls sends the same request
// over and over, once is enough while the answer stays the same.
func filter(all []Exchange) (out []Exchange) {
	last := map[string][]byte{}
	for _, e := range all {
		if !relevant(e) {
			continue
		}
		if e.Method == http.MethodGet {
			key := e.URL.String()
			if body, ok := last[key]; ok && bytes.Equal(body, e.ResponseBody) {
				continue
			}
			last[key] = e.ResponseBody
		} else {
			clear(last) // reading the same again after a write is worth it
		}
		out = append(out, e)
	}
	return out
}
