package httpegress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const api = "https://api.example.com"

// fixture is a proxy in front of a local server that stands in for
// api.example.com. No test leaves the machine.
type fixture struct {
	p       *Proxy
	reverse string // the local address of the target "api"
	forward string

	mu    sync.Mutex
	calls []Call
	names []string
}

func upstream(t *testing.T, h http.HandlerFunc) http.RoundTripper {
	t.Helper()
	s := httptest.NewUnstartedServer(h)
	s.EnableHTTP2 = true
	s.StartTLS()
	t.Cleanup(s.Close)
	tr := s.Client().Transport.(*http.Transport).Clone()
	tr.DisableCompression = true
	tr.Proxy = nil
	tr.TLSClientConfig.ServerName = "example.com"
	addr := s.Listener.Addr().String()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	t.Cleanup(tr.CloseIdleConnections)
	return tr
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func start(t *testing.T, p *Proxy) *fixture {
	t.Helper()
	f := &fixture{p: p}
	ca, err := NewCA()
	if err != nil {
		t.Fatal(err)
	}
	p.CA = ca
	if p.Targets == nil {
		u, _ := url.Parse(api)
		p.Targets = []Target{{Name: "api", Upstream: u, Mode: ModeLive}}
	}
	p.OnCall = func(name string, c Call) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls, f.names = append(f.calls, c), append(f.names, name)
	}
	r, w := listen(t), listen(t)
	f.reverse, f.forward = "http://"+r.Addr().String(), "http://"+w.Addr().String()
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := p.ServeTarget(r, p.Targets[0].Name); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() {
		if err := p.ServeForward(w); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() {
		p.Close()
		_ = r.Close()
		_ = w.Close()
		wg.Wait()
	})
	return f
}

func (f *fixture) seen() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.calls...)
}

func (f *fixture) client(t *testing.T, h2 bool) *http.Client {
	t.Helper()
	proxy, err := url.Parse(f.forward)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(f.p.CA.CertPEM())
	tr := &http.Transport{Proxy: http.ProxyURL(proxy), TLSClientConfig: &tls.Config{RootCAs: pool}, ForceAttemptHTTP2: h2}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 10 * time.Second}
}

func send(t *testing.T, c *http.Client, method, target, body string, header ...string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(b)
}

func echo(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	w.Header().Set("X-Seen", r.Method+" "+r.Host+" "+r.URL.RequestURI()+" "+r.Proto)
	_, _ = w.Write(b)
}

func echoPath(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, r.URL.Path) }
