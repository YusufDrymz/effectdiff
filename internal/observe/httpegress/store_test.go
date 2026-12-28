package httpegress

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func recorded(t *testing.T, store *Store, record bool, tr http.RoundTripper) *fixture {
	t.Helper()
	u, _ := url.Parse(api)
	return start(t, &Proxy{Targets: []Target{{Name: "api", Upstream: u, Mode: ModeRecorded}},
		Store: store, Record: record, Transport: tr})
}

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRecordAndReplay(t *testing.T) {
	var n atomic.Int64
	tr := upstream(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"n":%d}`, n.Add(1))
	})
	dir := filepath.Join(t.TempDir(), "recordings")
	s := open(t, dir)
	f := recorded(t, s, true, tr)
	c := f.client(t, true)
	send(t, c, "POST", api+"/a?x=1&y=2", `{"q":1,"r":2}`)
	send(t, c, "POST", api+"/a?x=1&y=2", `{"q":1,"r":2}`)
	send(t, c, "POST", api+"/a?x=1&y=2", `{"q":9}`)
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, path, body string
		status           int
		want             string
	}{
		{"first of equal calls", "/a?y=2&x=1", `{"r":2, "q":1}`, 200, `{"n":1}`},
		{"second", "/a?x=1&y=2", `{"q":1,"r":2}`, 200, `{"n":2}`},
		{"the last repeats", "/a?x=1&y=2", `{"q":1,"r":2}`, 200, `{"n":2}`},
		{"other body", "/a?x=1&y=2", `{"q":9}`, 200, `{"n":3}`},
		{"changed body falls back", "/a?x=1&y=2", `{"q":1000}`, 200, `{"n":`},
		{"other query", "/a?x=2", `{}`, 502, "no recording"},
	}
	saved := open(t, dir)
	// Two versions of the service count on their own.
	for _, g := range []*fixture{recorded(t, saved, false, nil), recorded(t, saved, false, nil)} {
		for i, tt := range tests {
			resp, body := send(t, http.DefaultClient, "POST", g.reverse+tt.path, tt.body)
			if resp.StatusCode != tt.status || !strings.Contains(body, tt.want) {
				t.Errorf("%s: %d %q", tt.name, resp.StatusCode, body)
			}
			if got := g.seen()[i]; got.Unrecorded != (tt.status == 502) || got.Status != tt.status {
				t.Errorf("%s: %+v", tt.name, got)
			}
		}
	}
	if n.Load() != 3 {
		t.Errorf("replaying called the upstream: %d", n.Load())
	}

	// Recording again replaces what the file had for the same call.
	s = open(t, dir)
	g := recorded(t, s, true, tr)
	send(t, http.DefaultClient, "POST", g.reverse+"/a?x=1&y=2", `{"q":1,"r":2}`)
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if got := len(open(t, dir).targets["api"]); got != 1 {
		t.Errorf("%d entries after recording again", got)
	}
}

const planted = "PLANTED"

func TestSecretsNeverReachDisk(t *testing.T) {
	tr := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Set-Cookie", "id=PLANTED-set-cookie")
		h.Set("X-Api-Key", "PLANTED-response-header")
		h.Set("Location", "https://api.example.com/next?access_token=PLANTED-location&page=2")
		h.Set("X-Ratelimit-Remaining-Tokens", "1500")
		_, _ = io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/json":
			h.Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"PLANTED-access","token_type":"Bearer","max_tokens":10,
				"nested":[{"client_secret":"PLANTED-nested"}],"credentials":{"value":"PLANTED-below"},"pin_password":12345678,
				"error":"bad key PLANTED-header-token","next":"https://x.example.com/?sig=PLANTED-sig"}`)
		case "/events":
			h.Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"session_id\":\"PLANTED-event\"}\n\ndata: [DONE]\n\n")
		default:
			_, _ = io.WriteString(w, "<a><Password>PLANTED-xml</Password></a>\napi_key=PLANTED-text\n")
		}
	})
	dir := t.TempDir()
	s := open(t, dir)
	f := recorded(t, s, true, tr)
	c := f.client(t, false)
	header := []string{
		"Authorization", "Bearer PLANTED-header-token", "Cookie", "s=PLANTED-cookie",
		"Proxy-Authorization", "Basic PLANTED-proxy", "X-Auth-Token", "PLANTED-auth-token", "X-Goog-Api-Key", "PLANTED-goog",
		// A copy under a name that tells nothing.
		"X-Trace", "PLANTED-header-token",
	}
	query := "?api_key=PLANTED-query&key=PLANTED-key&X-Amz-Signature=PLANTED-amz&page=1&trace=PLANTED-header-token"
	form := "multipart/form-data; boundary=abc"
	requests := []struct{ path, contentType, body string }{
		{"/json", "application/json", `{"password":"PLANTED-password","user":{"apiKey":"PLANTED-apikey"},"callback":"https://u:PLANTED-userinfo@h.example.com/?token=PLANTED-callback"}`},
		{"/events", "application/x-www-form-urlencoded", "client_secret=PLANTED-form&grant_type=client_credentials"},
		{"/text", form, "--abc\r\nContent-Disposition: form-data; name=\"password\"\r\n\r\nPLANTED-part\r\n--abc--\r\n"},
		{"/text", "text/plain", "token: PLANTED-plain"},
	}
	do := func(f *fixture, c *http.Client, base string) (answers []string) {
		for _, r := range requests {
			h := append([]string{"Content-Type", r.contentType}, header...)
			_, body := send(t, c, "POST", base+r.path+query, r.body, h...)
			answers = append(answers, body)
		}
		return answers
	}
	do(f, c, api)
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "api.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range strings.Split(string(b), planted)[1:] {
		t.Errorf("in the file: %s%.30s", planted, leak)
	}
	for _, keep := range []string{`"token_type": "Bearer"`, `"max_tokens": 10`, "1500", "grant_type=client_credentials", "page=2"} {
		if !strings.Contains(string(b), keep) {
			t.Errorf("hidden or lost: %s", keep)
		}
	}
	if strings.Contains(string(b), "12345678") {
		t.Error("a password that is a number is in the file")
	}
	for _, call := range f.seen() {
		if all := fmt.Sprint(call.URL, call.Header, string(call.Body)); strings.Contains(all, planted) {
			t.Errorf("in the report: %s", all)
		}
	}

	// The incoming side is hidden the same way, so it is found again.
	g := recorded(t, open(t, dir), false, nil)
	do(g, g.client(t, false), api)
	for _, call := range g.seen() {
		if call.Unrecorded || call.Status != 200 {
			t.Errorf("not found: %s %d", call.URL, call.Status)
		}
	}
}
