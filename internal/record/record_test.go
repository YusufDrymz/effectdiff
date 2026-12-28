package record

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/scenario"
)

const jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiI3In0.c2lnbmF0dXJl"

// ex builds an exchange. Headers are "Name: value", those after "<" belong to
// the response.
func ex(method, address, body string, status int, answer string, headers ...string) Exchange {
	u, err := url.Parse(address)
	if err != nil {
		panic(err)
	}
	e := Exchange{
		Method: method, URL: u, RequestHeader: http.Header{"User-Agent": {"Browser"}, "Sec-Fetch-Mode": {"cors"}}, RequestBody: []byte(body),
		Status: status, ResponseHeader: http.Header{"Content-Type": {"application/json"}}, ResponseBody: []byte(answer),
	}
	if body != "" {
		e.RequestHeader.Set("Content-Type", "application/json")
	}
	h := e.RequestHeader
	for _, line := range headers {
		if line == "<" {
			h = e.ResponseHeader
			continue
		}
		name, value, _ := strings.Cut(line, ": ")
		h.Set(name, value)
	}
	return e
}

func convert(t *testing.T, all ...Exchange) *Recording {
	t.Helper()
	r, err := Convert("test", all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scenario.Parse("f", r.Scenario, r.Secrets); err != nil {
		t.Errorf("the scenario is not valid: %v\n%s", err, r.Scenario)
	}
	return r
}

func TestConvert(t *testing.T) {
	const id = "0198c0de-0000-7000-8000-00000000abcd"
	r := convert(t,
		ex("GET", "/app.js", "", 200, "x"),
		ex("GET", "/", "", 200, "<html>", "<", "Content-Type: text/html"),
		ex("OPTIONS", "/login", "", 204, ""),
		ex("POST", "/login", `{"email":"ada@example.com","password":"correct horse"}`, 200, `{"data":{"token":"`+jwt+`","email":"ada@example.com"}}`, "<", "Set-Cookie: XSRF-TOKEN=c5rf0001; Path=/"),
		ex("GET", "/products?category=3", "", 200, `[{"id":7,"slug":"green-tea-2024"}]`, "Authorization: Bearer "+jwt, "Cookie: theme=dark; XSRF-TOKEN=c5rf0001"),
		ex("GET", "/products?category=3", "", 200, `[{"id":7,"slug":"green-tea-2024"}]`, "Authorization: Bearer "+jwt),
		ex("POST", "/orders", `{"product":7,"qty":2,"big":12345678901234567890,"note":"yes"}`, 201, `{"id":41,"public_id":"`+id+`"}`, "Authorization: Bearer "+jwt, "X-Xsrf-Token: c5rf0001"),
		ex("GET", "/orders/41", "", 200, `{"id":41}`),
		ex("PATCH", "/orders/"+id+"?notify=ada@example.com", `{"order_id":41,"qty":41,"old_password":"correct horse"}`, 200, `{}`),
	)
	want := `name: test
steps:
  - request: GET /
  - request: POST /login
    body:
      email: "ada@example.com"
      password: "{{ env.EFFECTDIFF_PASSWORD }}"
    save:
      token: $.data.token
      xSRF_TOKEN: cookie XSRF-TOKEN
  - request: GET /products?category=3
    headers:
      Authorization: Bearer {{ token }}
  - request: POST /orders
    headers:
      X-Xsrf-Token: '{{ xSRF_TOKEN }}'
      Authorization: Bearer {{ token }}
    body:
      product: 7
      qty: 2
      big: 12345678901234567890
      note: "yes"
    save:
      id: $.id
      public_id: $.public_id
  - request: GET /orders/{{ id }}
  - request: PATCH /orders/{{ public_id }}?notify=ada@example.com
    body:
      order_id: "{{ id }}"
      qty: 41
      old_password: "{{ env.EFFECTDIFF_PASSWORD }}"
`
	if got := sortHeaders(string(r.Scenario)); got != sortHeaders(want) {
		t.Errorf("got\n%s\nwant\n%s", r.Scenario, want)
	}
	for _, secret := range []string{jwt, "correct horse", "c5rf0001"} {
		if strings.Contains(string(r.Scenario), secret) {
			t.Errorf("%q is in the scenario", secret)
		}
	}
	if len(r.Secrets) != 1 || r.Secrets["EFFECTDIFF_PASSWORD"] != "correct horse" {
		t.Errorf("secrets = %v", r.Secrets)
	}
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "theme") {
		t.Errorf("notes = %q", r.Notes)
	}
}

// sortHeaders makes the comparison independent of the order of two headers.
func sortHeaders(s string) string {
	return strings.Replace(s, "      Authorization: Bearer {{ token }}\n      X-Xsrf-Token: '{{ xSRF_TOKEN }}'\n", "      X-Xsrf-Token: '{{ xSRF_TOKEN }}'\n      Authorization: Bearer {{ token }}\n", 1)
}

func TestConvertBodies(t *testing.T) {
	r := convert(t,
		ex("POST", "/session", "user=ada&password=pw12&x=1&x=2", 302, "", "Content-Type: application/x-www-form-urlencoded", "<", "Location: /welcome/0198c0de-0000-7000-8000-00000000abcd"),
		ex("GET", "/welcome/0198c0de-0000-7000-8000-00000000abcd", "", 200, "{}", "X-Api-Key: k-123"),
		ex("POST", "/xml", "<a/>", 200, "", "Content-Type: application/xml"),
		ex("POST", "/upload", "--x", 200, "", "Content-Type: multipart/form-data; boundary=x"),
		ex("POST", "/binary", "\xff\xfe", 200, "", "Content-Type: application/octet-stream"),
		ex("POST", "/broken", "{", 400, ""),
		ex("POST", "/empty", "", 204, ""),
	)
	for _, want := range []string{
		"password: '{{ env.EFFECTDIFF_PASSWORD }}'", "location: header Location", "request: GET {{ location }}", "X-Api-Key: '{{ env.EFFECTDIFF_X_API_KEY }}'",
		"text: <a/>", "Content-Type: application/xml", "text: '{'", "request: POST /empty\n",
	} {
		if !strings.Contains(string(r.Scenario), want) {
			t.Errorf("missing %q in\n%s", want, r.Scenario)
		}
	}
	if len(r.Notes) != 3 {
		t.Errorf("notes = %q", r.Notes)
	}
	if _, err := Convert("x", []Exchange{ex("GET", "/a.css", "", 200, "")}); !errors.Is(err, ErrEmpty) {
		t.Errorf("error = %v", err)
	}
}

func TestReadHAR(t *testing.T) {
	har := `{"log":{"entries":[
		{"startedDateTime":"2026-01-01T00:00:02Z","request":{"method":"GET","url":"https://api.shop.example/orders/9","headers":[{"name":":path","value":"/"},{"name":"Accept","value":"*/*"}]},
		 "response":{"status":200,"headers":[],"content":{"mimeType":"application/json","encoding":"base64","text":"eyJpZCI6OX0="}}},
		{"startedDateTime":"2026-01-01T00:00:01Z","request":{"method":"POST","url":"https://api.shop.example/orders","headers":[],"postData":{"mimeType":"application/json","text":"{\"a\":1}"}},
		 "response":{"status":201,"headers":[{"name":"Content-Type","value":"application/json"}],"content":{"text":"{\"id\":9}"}}},
		{"startedDateTime":"2026-01-01T00:00:00Z","request":{"method":"GET","url":"https://shop.example/","headers":[]},"response":{"status":200,"headers":[],"content":{"mimeType":"text/html","text":"<p>"}}},
		{"startedDateTime":"2026-01-01T00:00:03Z","request":{"method":"POST","url":"https://shop.example/form","headers":[],"postData":{"mimeType":"application/x-www-form-urlencoded","params":[{"name":"a","value":"b c"}]}},"response":{"status":0,"headers":[],"content":{}}}
	]}}`
	all, host, err := ReadHAR([]byte(har), "")
	if err != nil || host != "api.shop.example" || len(all) != 2 {
		t.Fatalf("host = %q, %d requests, %v", host, len(all), err)
	}
	if got := string(convert(t, all...).Scenario); !strings.Contains(got, "id: $.id") || !strings.Contains(got, "GET /orders/{{ id }}") {
		t.Errorf("scenario:\n%s", got)
	}
	if all, _, err := ReadHAR([]byte(har), "shop.example"); err != nil || len(all) != 2 || string(all[1].RequestBody) != "a=b+c" {
		t.Errorf("other host: %v, %v", all, err)
	}
	if _, _, err := ReadHAR([]byte(har), "nope.example"); err == nil {
		t.Error("found requests to an unknown host")
	}
	if _, _, err := ReadHAR([]byte("no"), ""); err == nil {
		t.Error("read something that is not HAR")
	}
}

func TestFromOpenAPI(t *testing.T) {
	const doc = `
openapi: 3.0.0
servers: [{url: "https://api.example.com/v1/"}]
components:
  parameters:
    Page: {name: page, in: query, required: true, schema: {type: integer, default: 1}}
paths:
  /orders:
    get: {parameters: [{$ref: "#/components/parameters/Page"}, {name: q, in: query, schema: {example: x}}]}
    post: {}
  /orders/{id}:
    parameters: [{name: id, in: path, required: true, schema: {type: integer}, example: 7}]
    get: {}
    delete: {}
  /people/{name}:
    get: {parameters: [{name: name, in: path, required: true, examples: {one: {value: "a b"}}}]}
  /secret/{key}:
    get: {parameters: [{name: key, in: path, required: true, schema: {type: string}}]}
`
	got, n, skipped, err := FromOpenAPI("api", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	want := "name: api\nsteps:\n    - request: GET /v1/orders?page=1\n    - request: GET /v1/orders/7\n    - request: GET /v1/people/a%20b\n"
	if string(got) != want || n != 3 || len(skipped) != 1 {
		t.Errorf("%d requests, skipped %v\n%s", n, skipped, got)
	}
	for _, bad := range []string{"a: b", "[", "openapi: 3.0.0\npaths: {}"} {
		if _, _, _, err := FromOpenAPI("x", []byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func FuzzConvert(f *testing.F) {
	f.Add("/a/7?x=1", `{"password":"p","id":7}`, `{"id":7,"t":"abc123def"}`)
	f.Add("/", "[1,{\"a\":\"{{ b }}\"}]", "[]")
	f.Fuzz(func(t *testing.T, path, body, answer string) {
		u, err := url.Parse(path)
		if err != nil || !strings.HasPrefix(u.Path, "/") {
			return
		}
		e := ex("POST", "/first", body, 200, answer)
		second := e
		second.URL = u
		r, err := Convert("fuzz", []Exchange{e, second})
		if err != nil {
			t.Fatal(err)
		}
		_ = r
	})
}

func TestProxySaysWhenABodyIsCut(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, r.URL.Query().Get("say")) }))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	p := NewProxy(target)
	p.MaxBody = 4
	for _, say := range []string{"four", "fives"} {
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest("GET", "/?say="+say, nil))
		if w.Body.String() != say {
			t.Errorf("forwarded %q", w.Body)
		}
	}
	all := p.Exchanges()
	if all[0].ResponseCut || !all[1].ResponseCut || string(all[1].ResponseBody) != "five" {
		t.Errorf("got %+v", all)
	}
}
