package uiserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testServer(backend Backend) *Server {
	if backend.Result == nil {
		backend.Result = func() (any, error) { return map[string]string{"head": "abc"}, nil }
	}
	if backend.Accept == nil {
		backend.Accept = func([]string, string) error { return nil }
	}
	return New(backend, 4000)
}

func TestRefused(t *testing.T) {
	accepted := false
	s := testServer(Backend{Accept: func([]string, string) error { accepted = true; return nil }})
	const host, own = "127.0.0.1:4000", "http://127.0.0.1:4000"
	tests := []struct {
		name, method, path, host, origin, kind, site string
		cookie                                       string
		want                                         int
	}{
		{name: "page", method: "GET", path: "/", host: host, cookie: s.token, want: 200},
		{name: "localhost", method: "GET", path: "/", host: "localhost:4000", cookie: s.token, want: 200},
		{name: "rebinding", method: "GET", path: "/", host: "evil.example:4000", cookie: s.token, want: 403},
		{name: "rebinding with token", method: "GET", path: "/?token=" + s.token, host: "evil.example:4000", want: 403},
		{name: "other port", method: "GET", path: "/api/result", host: "127.0.0.1:5000", cookie: s.token, want: 403},
		{name: "no token", method: "GET", path: "/", host: host, want: 403},
		{name: "no token, api", method: "GET", path: "/api/events", host: host, want: 403},
		{name: "wrong token", method: "GET", path: "/?token=nope", host: host, want: 403},
		{name: "wrong cookie", method: "GET", path: "/api/result", host: host, cookie: "nope", want: 403},
		{name: "foreign origin", method: "POST", path: "/api/accept", host: host, origin: "https://evil.example", kind: "application/json", cookie: s.token, want: 403},
		{name: "another local server", method: "POST", path: "/api/accept", host: host, origin: "http://127.0.0.1:3000", kind: "application/json", cookie: s.token, want: 403},
		{name: "opaque origin", method: "POST", path: "/api/accept", host: host, origin: "null", kind: "application/json", cookie: s.token, want: 403},
		{name: "post without origin", method: "POST", path: "/api/accept", host: host, kind: "application/json", cookie: s.token, want: 403},
		{name: "form post", method: "POST", path: "/api/accept", host: host, origin: own, kind: "text/plain", cookie: s.token, want: 415},
		{name: "same site, other port", method: "GET", path: "/api/result", host: host, site: "same-site", cookie: s.token, want: 403},
		{name: "preflight", method: "OPTIONS", path: "/api/accept", host: host, origin: "https://evil.example", cookie: s.token, want: 403},
		{name: "get does not accept", method: "GET", path: "/api/accept", host: host, cookie: s.token, want: 405},
		{name: "accept", method: "POST", path: "/api/accept", host: host, origin: own, kind: "application/json", cookie: s.token, want: 204},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			accepted = false
			r := httptest.NewRequest(tt.method, tt.path, strings.NewReader(`{"fingerprints":["a"],"reason":"x"}`))
			r.Host = tt.host
			for name, value := range map[string]string{"Origin": tt.origin, "Content-Type": tt.kind, "Sec-Fetch-Site": tt.site} {
				if value != "" {
					r.Header.Set(name, value)
				}
			}
			if tt.cookie != "" {
				r.AddCookie(&http.Cookie{Name: "effectdiff_4000", Value: tt.cookie})
			}
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != tt.want {
				t.Errorf("status = %d, want %d: %s", w.Code, tt.want, w.Body)
			}
			if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
				t.Errorf("CORS header %q", got)
			}
			if accepted != (tt.want == 204) {
				t.Errorf("accepted = %v", accepted)
			}
		})
	}
}

func TestTokenBecomesACookie(t *testing.T) {
	s := testServer(Backend{})
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", s.URL(), nil)
	s.Handler().ServeHTTP(w, r)
	cookies := w.Result().Cookies()
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" || len(cookies) != 1 {
		t.Fatalf("status %d, location %q, cookies %v", w.Code, w.Header().Get("Location"), cookies)
	}
	if c := cookies[0]; c.Value != s.token || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie = %+v", c)
	}
}

func TestPageMayTalkToItsServerOnly(t *testing.T) {
	page, err := render(nil, 7)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"default-src 'none'; connect-src 'self';", "<script>window.effectdiff={version:7}</script>", `id="result">null</script>`} {
		if !strings.Contains(string(page), want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}

// The whole way: a run with its progress, over a real connection.
func TestRunAndEvents(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	s := New(Backend{
		Result: func() (any, error) { return nil, nil },
		Run: func(_ context.Context, progress io.Writer) error {
			_, _ = fmt.Fprint(progress, "one\ntwo\n")
			<-release
			return errors.New("broken")
		},
	}, l.Addr().(*net.TCPAddr).Port)
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- s.Serve(ctx, l) }()

	r, err := http.NewRequestWithContext(ctx, "GET", strings.Replace(s.URL(), "/?", "/api/events?", 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.AddCookie(&http.Cookie{Name: s.cookie(), Value: s.token})
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	lines := bufio.NewScanner(res.Body)
	until := func(ok func(state) bool) {
		t.Helper()
		for lines.Scan() {
			data, found := strings.CutPrefix(lines.Text(), "data: ")
			var st state
			if found && json.Unmarshal([]byte(data), &st) == nil && ok(st) {
				return
			}
		}
		t.Fatal("the stream ended:", lines.Err())
	}
	s.Trigger()
	until(func(st state) bool { return st.Running && len(st.Log) == 2 })
	close(release)
	until(func(st state) bool { return !st.Running && st.Version == 2 && st.Error == "broken" })

	cancel()
	if err := <-served; err != nil {
		t.Error(err)
	}
}
