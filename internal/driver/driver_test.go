package driver

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
)

func run(t *testing.T, h http.HandlerFunc, yaml string) Result {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cat.txt"), []byte("meow"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := scenario.Parse(filepath.Join(dir, "s.yaml"), []byte(yaml), nil)
	if err != nil {
		t.Fatal(err)
	}
	d := Driver{URL: srv.URL, Collector: &observe.Collector{}, Quiet: time.Millisecond, Limit: time.Second}
	r, err := d.Run(t.Context(), []*scenario.Scenario{s})
	if err != nil {
		t.Fatal(err)
	}
	return r[0]
}

func echo(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	_, _ = fmt.Fprintf(w, "%s|%s|%s", r.Header.Get("Content-Type"), r.Header.Get("X-Test"), body)
}

func TestBodies(t *testing.T) {
	tests := []struct{ name, step, want string }{
		{"none", "headers: {X-Test: 1}", "|1|"},
		{"json", "body: {b: 1, a: [x]}", `application/json||{"a":["x"],"b":1}`},
		{"json with its own type", "headers: {content-type: application/vnd.api+json}\n    body: {}", "application/vnd.api+json||{}"},
		{"form", "form: {b: 'x y', a: 1}", "application/x-www-form-urlencoded||a=1&b=x+y"},
		{"text", "text: <a/>", "text/plain; charset=utf-8||<a/>"},
		{"graphql", "graphql: {query: '{ me }', variables: {id: 1}}", `application/json||{"query":"{ me }","variables":{"id":1}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := run(t, echo, "steps:\n  - request: POST /\n    "+tt.step+"\n")
			if got := string(r.Steps[0].Response.Body); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestUpload(t *testing.T) {
	r := run(t, func(w http.ResponseWriter, r *http.Request) {
		f, h, err := r.FormFile("photo")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		data, _ := io.ReadAll(f)
		_, _ = fmt.Fprint(w, h.Filename, " ", string(data), " ", r.FormValue("title"))
	}, "steps:\n  - request: POST /\n    form: {title: Cat}\n    files: {photo: cat.txt}\n")
	if got := string(r.Steps[0].Response.Body); got != "cat.txt meow Cat" {
		t.Errorf("got %q", got)
	}
}

func TestChain(t *testing.T) {
	r := run(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "s1", Path: "/", Secure: true, Domain: "shop.example"})
			w.Header().Set("Location", "/orders/7")
			w.WriteHeader(http.StatusFound)
		case "/orders/7":
			c, err := r.Cookie("session")
			if err != nil {
				http.Error(w, "no cookie", http.StatusUnauthorized)
				return
			}
			_, _ = fmt.Fprintf(w, `{"session":%q}`, c.Value)
		}
	}, "steps:\n  - request: POST /login\n    save: {next: header Location}\n  - request: GET /orders/7?from={{ next }}\n")
	if r.Stopped != "" || len(r.Steps) != 2 {
		t.Fatalf("result = %+v", r)
	}
	if got := r.Steps[0].Response.Status; got != http.StatusFound {
		t.Errorf("redirect was followed, status = %d", got)
	}
	if got := string(r.Steps[1].Response.Body); got != `{"session":"s1"}` {
		t.Errorf("got %s", got)
	}
	if got := r.Steps[1].Request; got != "GET /orders/7?from=%2Forders%2F7" {
		t.Errorf("request = %s", got)
	}
}

func TestStops(t *testing.T) {
	const yaml = "steps:\n  - request: GET /\n    save: {id: $.id}\n  - request: GET /{{ id }}\n"
	tests := []struct {
		name string
		h    http.HandlerFunc
		want string
	}{
		{"value is missing", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "{}") }, `cannot save "id" from $.id`},
		{"connection breaks", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, "no answer"},
		{"body breaks off", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "{")
		}, "no answer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := run(t, tt.h, yaml)
			if len(r.Steps) != 1 || !strings.Contains(r.Stopped, tt.want) {
				t.Errorf("%d steps, stopped = %q", len(r.Steps), r.Stopped)
			}
		})
	}
}
