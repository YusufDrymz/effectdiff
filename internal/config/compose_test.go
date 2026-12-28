package config

import (
	"slices"
	"strings"
	"testing"
)

func TestParseCompose(t *testing.T) {
	cfg, err := Parse("f", []byte(`
compose: {file: compose.yaml, without: [api]}
service:
  start: ./api
  env: {SEARCH: "http://{{ compose.search.9200 }}", DB: "{{ postgres.main.url }}"}
dependencies:
  postgres.main:
    compose: db
    setup: ["migrate {{ compose.db.v2.5432 }}"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Compose.File, Files{"compose.yaml"}) {
		t.Errorf("file = %q", cfg.Compose.File)
	}
	want := []ComposeRef{{"db.v2", 5432}, {"search", 9200}}
	if got := cfg.ComposeRefs(); !slices.Equal(got, want) {
		t.Errorf("refs = %v, want %v", got, want)
	}
}

func TestParseComposeErrors(t *testing.T) {
	const head = "service: {start: x}\ncompose:\n  file: [a.yaml, b.yaml]\n"
	tests := []struct {
		name, in, want string
	}{
		{"no file", "service: {start: x}\ncompose:\n  without: [api]\n", `f:2: compose needs "file"`},
		{"empty section", "service: {start: x}\ncompose: {}\n", `f:2: compose needs "file"`},
		{"misspelled key", head + "  witout: [a]\n", `f:4: unknown key "witout", did you mean "without"?`},
		{"with version", head + "dependencies:\n  postgres.main:\n    compose: db\n    version: 17\n", "f:6: postgres.main takes its image from the compose file"},
		{"without section", "service: {start: x}\ndependencies:\n  postgres.main:\n    compose: db\n", `f:4: postgres.main uses "compose", which needs`},
		{"left out", head + "  without: [db]\ndependencies:\n  postgres.main: {compose: db}\n", `f:6: postgres.main is the service "db", which`},
		{"twice", head + "dependencies:\n  postgres.a: {compose: db}\n  postgres.b: {compose: db}\n", `f:6: postgres.a and postgres.b are both the service "db"`},
		{"http", head + "dependencies:\n  http.pay: {upstream: https://a, compose: db}\n", "are for databases"},
		{"reference without section", "service:\n  start: x\n  env: {A: '{{ compose.db.5432 }}'}\n", `f:3: unknown variable "compose.db.5432"`},
		{"reference without port", head + "dependencies:\n  redis.a:\n    compose: c\n    setup: ['ping {{ compose.c }}']\n", `f:7: unknown variable "compose.c"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse("f", []byte(tt.in))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want %q in it", err, tt.want)
			}
		})
	}
}
