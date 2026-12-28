package httpegress

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBothModes(t *testing.T) {
	f := start(t, &Proxy{Transport: upstream(t, echo)})
	tests := []struct {
		name  string
		h2    bool
		url   string
		proto string
	}{
		{"local address", false, f.reverse + "/v1/a?x=1", ""},
		{"CONNECT with http/1.1", false, api + "/v1/a?x=1", "HTTP/1.1"},
		{"CONNECT with h2", true, api + "/v1/a?x=1", "HTTP/2.0"},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := http.DefaultClient
			if tt.proto != "" {
				c = f.client(t, tt.h2)
			}
			resp, body := send(t, c, "POST", tt.url, "hello") //nolint:bodyclose // send closes it
			if body != "hello" || resp.StatusCode != 200 {
				t.Fatalf("got %d %q", resp.StatusCode, body)
			}
			if seen := resp.Header.Get("X-Seen"); !strings.HasPrefix(seen, "POST api.example.com /v1/a?x=1") {
				t.Errorf("upstream saw %q", seen)
			}
			if tt.proto != "" && resp.Proto != tt.proto {
				t.Errorf("proto %s, want %s", resp.Proto, tt.proto)
			}
			got := f.seen()
			if len(got) != i+1 {
				t.Fatalf("%d calls", len(got))
			}
			if c := got[i]; c.URL != api+"/v1/a?x=1" || string(c.Body) != "hello" || c.Status != 200 || c.Err != "" {
				t.Errorf("call %+v", c)
			}
		})
	}
}

func TestPlainHTTPAndUnknownHosts(t *testing.T) {
	local := listen(t)
	s := &http.Server{Handler: http.HandlerFunc(echo)}
	go func() { _ = s.Serve(local) }()
	t.Cleanup(func() { _ = s.Close() })
	u, _ := url.Parse("http://plain.example.com")
	f := start(t, &Proxy{Targets: []Target{{Name: "plain", Upstream: u, Mode: ModeStub,
		Stubs: []Stub{{Method: "GET", Path: "/accounts/*", Status: 201, Body: []byte("stubbed")}}}}})

	tests := []struct {
		name, url, target string
		status            int
		body              string
		unrecorded        bool
	}{
		{"stub", "http://plain.example.com/accounts/7", "plain", 201, "stubbed", false},
		{"no stub", "http://plain.example.com/other", "plain", 501, "no stub", false},
		{"unknown http", "http://other.example.com/x", "", 502, "Add one", true},
		{"unknown https", "https://other.example.com/x", "", 502, "https://other.example.com", true},
		{"loopback", "http://" + local.Addr().String() + "/x", "", 200, "", false},
	}
	c := f.client(t, true)
	// The client of Go never uses a proxy for loopback, other runtimes may.
	proxy, _ := url.Parse(f.forward)
	through := &http.Client{Transport: &http.Transport{Proxy: func(*http.Request) (*url.URL, error) { return proxy, nil }}}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			use := c
			if tt.name == "loopback" {
				use = through
			}
			resp, body := send(t, use, "GET", tt.url, "") //nolint:bodyclose // send closes it
			if resp.StatusCode != tt.status || !strings.Contains(body, tt.body) {
				t.Fatalf("got %d %q", resp.StatusCode, body)
			}
			got := f.seen()
			if got[i].Unrecorded != tt.unrecorded || f.names[i] != tt.target || got[i].Status != tt.status {
				t.Errorf("call %q %+v", f.names[i], got[i])
			}
		})
	}
}

// connectTo opens a tunnel by hand.
func connectTo(t *testing.T, proxy, host string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", strings.TrimPrefix(proxy, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", host, host)
	r := bufio.NewReader(c)
	resp, err := http.ReadResponse(r, &http.Request{Method: "CONNECT"}) //nolint:bodyclose // the answer to CONNECT has none
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(resp, err)
	}
	return c, r
}

func TestTunnel(t *testing.T) {
	// A server that speaks first, like MySQL.
	db := listen(t)
	t.Cleanup(func() { _ = db.Close() })
	go func() {
		c, err := db.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_, _ = io.WriteString(c, "hello\n")
		line, _ := bufio.NewReader(c).ReadString('\n')
		_, _ = io.WriteString(c, "got "+line)
	}()
	refused := make(chan error, 1)
	f := start(t, &Proxy{OnError: func(err error) {
		select {
		case refused <- err:
		default:
		}
	}})

	c, r := connectTo(t, f.forward, db.Addr().String())
	if line, err := r.ReadString('\n'); line != "hello\n" {
		t.Fatal(line, err)
	}
	_, _ = io.WriteString(c, "ping\n")
	if line, err := r.ReadString('\n'); line != "got ping\n" {
		t.Fatal(line, err)
	}

	c, r = connectTo(t, f.forward, "db.example.com:5432")
	_, _ = c.Write([]byte{0, 0, 0, 8, 4, 210, 22, 47})
	if _, err := r.ReadByte(); err == nil {
		t.Fatal("a database outside this machine was reached")
	}
	if err := <-refused; !strings.Contains(err.Error(), "db.example.com:5432") {
		t.Error(err)
	}
	if n := len(f.seen()); n != 0 {
		t.Errorf("%d calls", n)
	}
}

func zip(s string) string {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	_, _ = z.Write([]byte(s))
	_ = z.Close()
	return b.String()
}

func TestGzipAndLargeBody(t *testing.T) {
	f := start(t, &Proxy{Transport: upstream(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Length", fmt.Sprint(len(b)))
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write([]byte(zip(strings.Repeat("y", 3<<20))))
	})})
	c := f.client(t, true)
	// With the header set by hand the client leaves the answer compressed.
	_, body := send(t, c, "POST", api+"/z", zip(`{"a":1}`), "Content-Encoding", "gzip", "Accept-Encoding", "gzip")
	if body != zip(strings.Repeat("y", 3<<20)) {
		t.Error("the answer was changed")
	}
	if got := f.seen()[0]; string(got.Body) != `{"a":1}` || got.Truncated {
		t.Errorf("call body %q", got.Body)
	}
	resp, _ := send(t, c, "POST", api+"/large", strings.Repeat("x", 2<<20))
	if got := f.seen()[1]; !got.Truncated || len(got.Body) != maxKept || resp.Header.Get("X-Length") != fmt.Sprint(2<<20) {
		t.Errorf("truncated %v, kept %d, upstream got %s", got.Truncated, len(got.Body), resp.Header.Get("X-Length"))
	}
}

func TestStreaming(t *testing.T) {
	release := make(chan struct{})
	f := start(t, &Proxy{Transport: upstream(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: 1\n\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "data: 2\n\n")
	})})
	for _, h2 := range []bool{false, true} {
		before := len(f.seen())
		resp, err := f.client(t, h2).Get(api + "/events")
		if err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(resp.Body)
		if line, err := r.ReadString('\n'); line != "data: 1\n" {
			t.Fatal(line, err)
		}
		if !f.p.Busy() || len(f.seen()) != before {
			t.Error("the call is not in flight")
		}
		release <- struct{}{}
		if rest, err := io.ReadAll(r); err != nil || string(rest) != "\ndata: 2\n\n" {
			t.Fatal(string(rest), err)
		}
		_ = resp.Body.Close()
		if len(f.seen()) != before+1 {
			t.Error("not reported before the answer was complete")
		}
	}
}

func wait(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("waited too long")
		}
	}
}

func TestNoCompleteAnswer(t *testing.T) {
	f := start(t, &Proxy{Transport: upstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cut":
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "part")
		case "/cut-stream":
			_, _ = io.WriteString(w, "part")
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		case "/hang":
			<-r.Context().Done()
		}
	})})
	c := f.client(t, false)
	for i, path := range []string{"/cut", "/cut-stream"} {
		resp, err := c.Get(api + path)
		if err == nil {
			_, err = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}
		if err == nil {
			t.Errorf("%s: the service took it for complete", path)
		}
		wait(t, func() bool { return len(f.seen()) == i+1 })
		if f.seen()[i].Err == "" {
			t.Errorf("%s: no error", path)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", f.reverse+"/hang", nil)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatal("no timeout")
	}
	wait(t, func() bool { return len(f.seen()) == 3 && !f.p.Busy() })
	if got := f.seen()[2]; got.Err != "the service gave up waiting" {
		t.Errorf("error %q", got.Err)
	}

	down := listen(t)
	_ = down.Close()
	u, _ := url.Parse("http://" + down.Addr().String())
	g := start(t, &Proxy{Targets: []Target{{Name: "down", Upstream: u, Mode: ModeLive}}})
	resp, _ := send(t, http.DefaultClient, "GET", g.reverse+"/", "")
	if got := g.seen()[0]; resp.StatusCode != 502 || got.Err == "" {
		t.Errorf("%d %+v", resp.StatusCode, got)
	}
}

func TestRedirectStaysLocal(t *testing.T) {
	u, _ := url.Parse(api + "/base")
	f := start(t, &Proxy{Targets: []Target{{Name: "api", Upstream: u, Mode: ModeLive}},
		Transport: upstream(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/base/a" {
				http.Redirect(w, r, api+"/base/b", http.StatusFound)
				return
			}
			_, _ = io.WriteString(w, r.URL.Path)
		})})
	if _, body := send(t, http.DefaultClient, "GET", f.reverse+"/a", ""); body != "/base/b" || len(f.seen()) != 2 {
		t.Errorf("%q, %d calls", body, len(f.seen()))
	}
}

func TestConcurrent(t *testing.T) {
	f := start(t, &Proxy{Transport: upstream(t, echo)})
	var wg sync.WaitGroup
	for i := range 40 {
		h2 := i%2 == 0
		c := f.client(t, h2)
		wg.Go(func() {
			body := fmt.Sprint(i)
			resp, err := c.Post(api+"/c", "text/plain", strings.NewReader(body))
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = resp.Body.Close() }()
			if b, _ := io.ReadAll(resp.Body); string(b) != body {
				t.Errorf("got %q, want %q", b, body)
			}
		})
	}
	wg.Wait()
	wait(t, func() bool { return !f.p.Busy() })
	if n := len(f.seen()); n != 40 {
		t.Errorf("%d calls", n)
	}
}
