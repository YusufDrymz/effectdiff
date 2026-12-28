package httpegress

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	maxKept    = 1 << 20  // of a body in a Call
	maxRequest = 64 << 20 // a request is read as a whole before anything else
)

// route is where a request is meant to go.
type route struct {
	target *Target
	url    *url.URL // as the client gave it, nil for the local address of a target
	local  bool
}

// exchange is one call while it is being answered.
type exchange struct {
	p    *Proxy
	w    http.ResponseWriter
	r    *http.Request
	t    *Target // nil for a host that no target names
	url  *url.URL
	body []byte // as received
	call Call
	// req is the request as it is compared and stored.
	req   request
	local bool
}

func (p *Proxy) handle(w http.ResponseWriter, r *http.Request, to route) {
	p.busy.Add(1)
	defer p.busy.Add(-1)

	x := &exchange{p: p, w: w, r: r, t: to.target, url: to.url, local: to.local}
	x.call = Call{Start: time.Now(), Method: r.Method}
	if x.local {
		x.url = joinURL(x.t.Upstream, r.URL)
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
	x.body = body
	x.req = newRequest(r.Method, x.url, r.Header, body)
	x.call.URL = x.req.url
	x.call.Header = x.req.header
	x.call.Body, x.call.Truncated = x.req.body, len(x.req.body) > maxKept
	if x.call.Truncated {
		// A slice would keep the whole body alive for as long as the call.
		x.call.Body = bytes.Clone(x.call.Body[:maxKept])
	}
	switch {
	case err != nil:
		x.call.Err = "the request could not be read: " + err.Error()
		x.fail(http.StatusBadRequest, x.call.Err)
	case strings.EqualFold(r.Header.Get("Upgrade"), "websocket"):
		x.call.Err = "WebSocket is not supported"
		x.fail(http.StatusNotImplemented, x.call.Err)
	case x.t == nil && !isLoopback(x.url.Hostname()):
		x.call.Unrecorded = true
		x.fail(http.StatusBadGateway, fmt.Sprintf("no dependency is configured for %s://%s. "+
			"Add one with this URL to the effectdiff config. The call was not made.", x.url.Scheme, x.url.Host))
	case x.t != nil && x.t.Mode == ModeStub:
		x.stub()
	case x.t != nil && x.t.Mode == ModeRecorded && !p.Record:
		x.replay()
	default:
		x.live()
	}
}

// done reports the call. It must happen before the answer is complete.
func (x *exchange) done() {
	x.call.Duration = time.Since(x.call.Start)
	if x.p.OnCall == nil {
		return
	}
	name := ""
	if x.t != nil {
		name = x.t.Name
	}
	x.p.OnCall(name, x.call)
}

// answer reports the call and sends an answer that is known as a whole.
func (x *exchange) answer(status int, header http.Header, body []byte) {
	x.call.Status = status
	x.done()
	h := x.w.Header()
	for k, v := range header {
		h[k] = v
	}
	if x.r.Method != http.MethodHead && bodyAllowed(status) {
		h.Set("Content-Length", strconv.Itoa(len(body)))
	}
	x.w.WriteHeader(status)
	_, _ = x.w.Write(body) // the service may be gone, there is nobody to tell
}

// fail answers with an explanation of our own.
func (x *exchange) fail(status int, why string) {
	x.answer(status, http.Header{"Content-Type": {"text/plain; charset=utf-8"}}, []byte("effectdiff: "+why+"\n"))
}

func (x *exchange) stub() {
	for _, s := range x.t.Stubs {
		ok, err := path.Match(s.Path, x.url.Path)
		if err != nil {
			x.p.report(fmt.Errorf("stub of %s: path %q: %w", x.t.Name, s.Path, err))
		}
		if !ok || s.Method != "" && !strings.EqualFold(s.Method, x.r.Method) {
			continue
		}
		h := http.Header{}
		for k, v := range s.Header {
			h.Set(k, v)
		}
		status := s.Status
		if status == 0 {
			status = http.StatusOK
		}
		x.answer(status, h, s.Body)
		return
	}
	x.fail(http.StatusNotImplemented, fmt.Sprintf("no stub of %s fits %s %s", x.t.Name, x.r.Method, x.url.Path))
}

func (x *exchange) replay() {
	if x.p.Store != nil {
		if status, h, body, ok := x.p.replay(x.t.Name, x.req); ok {
			x.answer(status, h, body)
			return
		}
	}
	x.call.Unrecorded = true
	x.fail(http.StatusBadGateway, fmt.Sprintf("there is no recording of %s for %s %s",
		x.t.Name, x.r.Method, x.url.Path))
}

func bodyAllowed(status int) bool {
	return status >= 200 && status != http.StatusNoContent && status != http.StatusNotModified
}

// joinURL puts the path and query of a request after those of the upstream.
func joinURL(upstream, r *url.URL) *url.URL {
	u := *upstream
	u.Path = strings.TrimSuffix(upstream.Path, "/") + r.Path
	u.RawPath = strings.TrimSuffix(upstream.EscapedPath(), "/") + r.EscapedPath()
	u.RawQuery = r.RawQuery
	if upstream.RawQuery != "" {
		u.RawQuery = strings.TrimSuffix(upstream.RawQuery+"&"+r.RawQuery, "&")
	}
	return &u
}

// decoded returns body without its gzip encoding. Other encodings stay.
func decoded(h http.Header, body []byte) ([]byte, bool) {
	switch strings.ToLower(h.Get("Content-Encoding")) {
	case "", "identity":
		return body, true
	case "gzip", "x-gzip":
		z, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return body, false
		}
		out, err := io.ReadAll(io.LimitReader(z, maxRequest+1))
		if err == nil && len(out) > maxRequest {
			err = errors.New("too large")
		}
		if err != nil {
			return body, false
		}
		return out, true
	}
	return body, false
}
