package httpegress

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

// maxRecord is the largest answer that is recorded.
const maxRecord = 16 << 20

var hopHeaders = []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
	"Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "Http2-Settings"}

func endToEnd(h http.Header) http.Header {
	out := h.Clone()
	for _, v := range h.Values("Connection") {
		for name := range strings.SplitSeq(v, ",") {
			out.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range hopHeaders {
		out.Del(name)
	}
	return out
}

func (x *exchange) recording() bool { return x.p.Record && x.p.Store != nil && x.t != nil }

// live passes the request on to the real upstream.
func (x *exchange) live() {
	req, err := http.NewRequestWithContext(x.r.Context(), x.r.Method, x.url.String(), bytes.NewReader(x.body))
	if err != nil {
		x.broken(err)
		x.fail(http.StatusBadGateway, x.call.Err)
		return
	}
	req.Header = endToEnd(x.r.Header)
	if strings.Contains(x.r.Header.Get("Te"), "trailers") {
		req.Header.Set("Te", "trailers") // gRPC insists on it
	}
	if _, ok := req.Header["User-Agent"]; !ok {
		req.Header.Set("User-Agent", "") // or Go adds its own
	}
	if x.recording() && req.Header.Get("Accept-Encoding") != "" {
		req.Header.Set("Accept-Encoding", "gzip") // secrets cannot be hidden in what we cannot read
	}
	resp, err := x.p.transport().RoundTrip(req)
	if err != nil {
		x.broken(err)
		x.fail(http.StatusBadGateway, x.call.Err)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	header := endToEnd(resp.Header)
	x.relocate(header)
	// A short answer of known length is read first, so that it is reported
	// before the service sees any of it.
	if resp.ContentLength >= 0 && resp.ContentLength <= maxKept || x.r.Method == http.MethodHead {
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			x.broken(err)
			x.call.Status = resp.StatusCode
			x.done()
			panic(http.ErrAbortHandler)
		}
		x.record(resp.StatusCode, header, body)
		x.answer(resp.StatusCode, header, body)
		return
	}
	x.stream(resp, header)
}

// stream passes an answer on as it arrives. Without a Content-Length it is only
// complete when the handler returns, which is after the call is reported.
func (x *exchange) stream(resp *http.Response, header http.Header) {
	h := x.w.Header()
	for k, v := range header {
		h[k] = v
	}
	h.Del("Content-Length")
	x.call.Status = resp.StatusCode
	x.w.WriteHeader(resp.StatusCode)
	flush := http.NewResponseController(x.w)
	_ = flush.Flush()

	var kept bytes.Buffer
	whole := x.recording()
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if whole {
				kept.Write(buf[:n])
				if kept.Len() > maxRecord {
					whole = false
					x.p.report(fmt.Errorf("%s %s: the answer is too large to record", x.r.Method, x.call.URL))
				}
			}
			_, werr := x.w.Write(buf[:n])
			if werr == nil {
				werr = flush.Flush()
			}
			if werr != nil {
				x.call.Err = "the service closed the connection before the answer was complete"
				x.done()
				panic(http.ErrAbortHandler)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			x.broken(err)
			x.done()
			panic(http.ErrAbortHandler) // the service must not take this for the whole answer
		}
	}
	for k, v := range resp.Trailer {
		h[http.TrailerPrefix+k] = v
	}
	if whole {
		x.record(resp.StatusCode, header, kept.Bytes())
	}
	x.done()
}

func (x *exchange) broken(err error) {
	if x.r.Context().Err() != nil {
		x.call.Err = "the service gave up waiting"
		return
	}
	x.call.Err = err.Error()
}

func (x *exchange) record(status int, header http.Header, body []byte) {
	if !x.recording() {
		return
	}
	// Secrets cannot be hidden in what cannot be read, and recordings are made to
	// be committed.
	if x.req.unreadable {
		x.p.report(errors.New(i18n.F(i18n.T().Record.RequestNotRecorded,
			"method", x.r.Method, "url", x.call.URL, "encoding", x.r.Header.Get("Content-Encoding"))))
		return
	}
	plain, ok := decoded(header, body)
	if !ok {
		x.p.report(fmt.Errorf("%s %s: not recorded, the answer has an encoding that cannot be read: %q",
			x.r.Method, x.call.URL, header.Get("Content-Encoding")))
		return
	}
	h := header.Clone()
	h.Del("Content-Encoding")
	if err := x.p.Store.add(x.t.Name, x.req, status, h, plain); err != nil {
		x.p.report(err)
	}
}

// relocate keeps a redirect of the upstream on the local address of a target.
func (x *exchange) relocate(h http.Header) {
	if !x.local {
		return
	}
	loc, err := x.url.Parse(h.Get("Location"))
	if h.Get("Location") == "" || err != nil || hostPort(loc) != hostPort(x.url) {
		return
	}
	prefix := strings.TrimSuffix(x.t.Upstream.EscapedPath(), "/")
	rest, ok := strings.CutPrefix(loc.RequestURI(), prefix)
	if ok && strings.HasPrefix(rest, "/") {
		h.Set("Location", rest)
	}
}
