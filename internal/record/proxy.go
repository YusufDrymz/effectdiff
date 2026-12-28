package record

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// maxBody limits what is kept of a body. It is forwarded in full.
const maxBody = 4 << 20

// Proxy forwards requests to one service and remembers them.
type Proxy struct {
	// OnExchange is called after each response, if set.
	OnExchange func(Exchange)

	target *url.URL
	mu     sync.Mutex
	all    []entry
}

type entry struct {
	started time.Time
	Exchange
}

// NewProxy returns a proxy for the service at target.
func NewProxy(target *url.URL) *Proxy { return &Proxy{target: target} }

// Exchanges returns what was recorded, in the order the requests arrived.
func (p *Proxy) Exchanges() []Exchange {
	p.mu.Lock()
	defer p.mu.Unlock()
	slices.SortStableFunc(p.all, func(a, b entry) int { return a.started.Compare(b.started) })
	out := make([]Exchange, len(p.all))
	for i, e := range p.all {
		out[i] = e.Exchange
	}
	return out
}

// tee keeps the beginning of what is read from a body.
type tee struct {
	io.ReadCloser
	kept bytes.Buffer
}

func (t *tee) Read(b []byte) (int, error) {
	n, err := t.ReadCloser.Read(b)
	if room := maxBody - t.kept.Len(); room > 0 {
		t.kept.Write(b[:min(n, room)])
	}
	return n, err
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e := entry{started: time.Now(), Exchange: Exchange{Method: r.Method, URL: &url.URL{Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: r.URL.RawQuery}, RequestHeader: r.Header.Clone()}}
	request := &tee{ReadCloser: r.Body}
	r.Body = request
	var response *tee
	proxy := httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(p.target)
			// The browser compares its address with what the service sees, for
			// cookies and against request forgery.
			pr.Out.Host = pr.In.Host
			pr.Out.Header.Del("Accept-Encoding") // so that bodies can be read
			// A cached answer would leave the body out.
			pr.Out.Header.Del("If-None-Match")
			pr.Out.Header.Del("If-Modified-Since")
		},
		ModifyResponse: func(res *http.Response) error {
			e.Status, e.ResponseHeader = res.StatusCode, res.Header.Clone()
			if res.StatusCode != http.StatusSwitchingProtocols && !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
				response = &tee{ReadCloser: res.Body}
				res.Body = response
			}
			return nil
		},
		FlushInterval: -1,
	}
	proxy.ServeHTTP(w, r)

	e.RequestBody = request.kept.Bytes()
	if response != nil {
		e.ResponseBody = response.kept.Bytes()
	}
	p.mu.Lock()
	p.all = append(p.all, e)
	p.mu.Unlock()
	if p.OnExchange != nil {
		p.OnExchange(e.Exchange)
	}
}
