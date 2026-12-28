package config

import (
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	cfg, err := Parse("effectdiff.yaml", []byte(`
service:
  build: go build -o bin/api .
  start: ./bin/api -addr :{{ service.port }}
  port: 8080
  ready: /healthz
  ready_timeout: 30s
  env:
    WORKERS: 4
    DEBUG: true
    SELF: "http://localhost:{{service.port}}"
`))
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Service
	if s.Port != 8080 || s.ReadyTimeout != 30*time.Second || s.Env["WORKERS"] != "4" || s.Env["DEBUG"] != "true" {
		t.Errorf("service = %+v", s)
	}
}

func TestParseDefaults(t *testing.T) {
	cfg, err := Parse("f", []byte("service: {start: ./api}"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Service.ReadyTimeout != defaultReadyTimeout {
		t.Errorf("ready timeout = %s", cfg.Service.ReadyTimeout)
	}
}

func TestParseDependencies(t *testing.T) {
	cfg, err := Parse("f", []byte(`
service:
  start: ./api
  env: {DATABASE_URL: "{{ postgres.main.url }}"}
dependencies:
  postgres.main:
    version: 16
    setup:
      - migrate -database {{ postgres.main.url }} up
      - sql: seed.sql
`))
	if err != nil {
		t.Fatal(err)
	}
	dep := cfg.Dependencies["postgres.main"]
	if dep.ImageOf("postgres.main") != "postgres:16" || len(dep.Setup) != 2 || !strings.HasPrefix(dep.Setup[0].Run, "migrate") || dep.Setup[1].SQL != "seed.sql" {
		t.Errorf("dependency = %+v", dep)
	}
}

func TestParseHTTP(t *testing.T) {
	cfg, err := Parse("f", []byte(`
service:
  start: ./api
  env: {PAY: "{{ http.pay.url }}/v1"}
dependencies:
  http.pay: {upstream: "https://api.pay.example"}
  http.users:
    stubs: [{request: GET /customers/*, body: {name: Ada}}]
`))
	if err != nil {
		t.Fatal(err)
	}
	if d := cfg.Dependencies["http.pay"]; d.Mode != Recorded {
		t.Errorf("mode = %q", d.Mode)
	}
	if d := cfg.Dependencies["http.users"]; d.Mode != Stubbed || d.Stubs[0].Status != 200 {
		t.Errorf("got %+v", d)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name, in string
		want     []string
	}{
		{"empty", "", []string{"f:1: the file is empty"}},
		{"comment only", "# nothing\n", []string{"f:"}},
		{"not a mapping", "- a\n", []string{"f:1: expected"}},
		{"syntax", "service:\n\tstart: x\n", []string{"f: yaml: line 2"}},
		{"misspelled section", "servis:\n  start: x\n", []string{`f:1: unknown key "servis", did you mean "service"?`}},
		{"misspelled keys", "service:\n  startt: x\n  reddy: /\n", []string{`f:2: unknown key "startt", did you mean "start"?`, `f:3: unknown key "reddy", did you mean "ready"?`}},
		{"unrelated key", "service:\n  start: x\n  database: y\n", []string{`f:3: unknown key "database", expected one of: build,`}},
		{"duplicate key", "service:\n  start: x\n  start: y\n", []string{"line 3", "already defined"}},
		{"wrong type", "service:\n  start: x\n  port: web\n", []string{"line 3", "web"}},
		{"no way to start", "service:\n  build: x\n", []string{`f:1: service needs "start"`}},
		{"service is empty", "service:\n", []string{`f:1: service needs "start"`}},
		{"both ways to start", "service:\n  start: x\n  dockerfile: D\n  port: 1\n", []string{"f:3: use either"}},
		{"dockerfile with build", "service:\n  build: x\n  dockerfile: D\n  port: 1\n", []string{`f:2: "build" has no effect`}},
		{"dockerfile without port", "service:\n  dockerfile: D\n", []string{`f:2: "dockerfile" needs "port"`}},
		{"port out of range", "service:\n  start: x\n  port: 70000\n", []string{"f:3: port must be"}},
		{"ready is not a path", "service:\n  start: x\n  ready: healthz\n", []string{"f:3: ready must be a path"}},
		{"timeout without unit", "service:\n  start: x\n  ready_timeout: 30\n", []string{"line 3"}},
		{"timeout too short", "service:\n  start: x\n  ready_timeout: 5ms\n", []string{"f:3: ready_timeout must be"}},
		{"dependency without version", "service: {start: x}\ndependencies:\n  postgres.main: {}\n", []string{`f:3: postgres.main needs "version"`}},
		{"version and image", "service: {start: x}\ndependencies:\n  postgres.main:\n    version: 16\n    image: y\n", []string{"f:5: use either"}},
		{"unknown kind", "service: {start: x}\ndependencies:\n  oracle.main: {version: 1}\n", []string{`f:3: invalid dependency "oracle.main"`}},
		{"http without upstream", "service: {start: x}\ndependencies:\n  http.pay: {}\n", []string{`f:3: http.pay needs "upstream"`}},
		{"upstream without scheme", "service: {start: x}\ndependencies:\n  http.pay:\n    upstream: pay.example\n", []string{"f:4: upstream must be"}},
		{"unknown mode", "service: {start: x}\ndependencies:\n  http.pay:\n    upstream: https://a\n    mode: real\n", []string{`f:5: mode "real"`}},
		{"bad stub", "service: {start: x}\ndependencies:\n  http.pay:\n    stubs: [{request: /customers}]\n", []string{`f:4: stub 1 needs a request`}},
		{"http with setup", "service: {start: x}\ndependencies:\n  http.pay: {upstream: https://a, version: 1}\n", []string{`are for databases`}},
		{"database with upstream", "service: {start: x}\ndependencies:\n  postgres.a: {version: 1, upstream: https://a}\n", []string{`are for HTTP services`}},
		{"misspelled setup key", "service: {start: x}\ndependencies:\n  postgres.main:\n    version: 16\n    setup:\n      - sq: a\n", []string{`f:6: unknown key "sq", did you mean "sql"?`}},
		{"empty setup step", "service: {start: x}\ndependencies:\n  postgres.main:\n    version: 16\n    setup: ['']\n", []string{"f:5: setup step 1 has to be"}},
		{"variable of a missing dependency", "service:\n  start: x\n  env: {A: '{{ postgres.main.url }}'}\n", []string{`f:3: unknown variable "postgres.main.url"`}},
		{"unknown variable", "service:\n  start: x\n  env:\n    A: ok\n    B: '{{ service.prt }}'\n", []string{`f:5: unknown variable "service.prt", did you mean "service.port"?`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse("f", []byte(tt.in))
			if err == nil {
				t.Fatal("no error")
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want %q in it", err, want)
				}
			}
		})
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte("service:\n  start: x\n  env: {A: '{{ service.port }}'}\n"))
	f.Add([]byte("a: &a [*a]\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if cfg, err := Parse("f", data); err == nil && cfg.Service.Start == "" && cfg.Service.Dockerfile == "" {
			t.Error("accepted a config that starts nothing")
		}
	})
}
