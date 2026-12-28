package httpegress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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
	// Only against waiting forever, shared runners can be very slow.
	return &http.Client{Transport: tr, Timeout: 30 * time.Second}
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

func TestUnreadableRequestIsNotRecorded(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "recordings")
	s := open(t, dir)
	u, _ := url.Parse(api)
	var mu sync.Mutex
	var warned []string
	f := start(t, &Proxy{Targets: []Target{{Name: "api", Upstream: u, Mode: ModeRecorded}}, Store: s, Record: true,
		Transport: upstream(t, echo), OnError: func(err error) {
			mu.Lock()
			defer mu.Unlock()
			warned = append(warned, err.Error())
		}})
	// Not really Brotli, what matters is that it cannot be read.
	const sent = `{"password":"PLANTED-brotli"}`
	resp, body := send(t, f.client(t, true), "POST", api+"/login", sent, "Content-Encoding", "br")
	if resp.StatusCode != 200 || body != sent {
		t.Fatalf("the call did not reach the service: %d %q", resp.StatusCode, body)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "api.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("recorded: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(warned) != 1 || !strings.Contains(warned[0], "br") || strings.Contains(warned[0], "PLANTED") {
		t.Errorf("warnings %q", warned)
	}
}

func TestLargeBodyDoesNotStayInMemory(t *testing.T) {
	f := start(t, &Proxy{Transport: upstream(t, echo)})
	send(t, f.client(t, true), "POST", api+"/a", strings.Repeat("\xff", 2*maxKept)) // not text, so nothing is searched for secrets
	c := f.seen()[0]
	if !c.Truncated || len(c.Body) != maxKept || cap(c.Body) >= maxKept*3/2 {
		t.Errorf("truncated %v, len %d, cap %d", c.Truncated, len(c.Body), cap(c.Body))
	}
}
