package scenario

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestParseErrors(t *testing.T) {
	const ok = "steps:\n  - request: GET /\n"
	tests := []struct {
		name, in string
		want     []string
	}{
		{"no steps", "name: x\n", []string{"f:1: a scenario needs"}},
		{"unknown key", "steps:\n  - request: GET /\n    header: {A: b}\n", []string{`f:3: unknown key "header", did you mean "headers"?`}},
		{"no method", "steps:\n  - request: /orders\n", []string{`f:2: request must look like`}},
		{"lower case method", "steps:\n  - request: get /orders\n", []string{`f:2: request must look like`}},
		{"missing request", "steps:\n  - text: x\n", []string{`f:2: request must look like`}},
		{"full address", "steps:\n  - request: GET http://x/\n", []string{"f:2: request must look like"}},
		{"two bodies", "steps:\n  - request: POST /\n    body: {a: 1}\n    form: {a: b}\n", []string{"f:4: a request has one body, but there are body and form"}},
		{"graphql without query", "steps:\n  - request: POST /\n    graphql: {variables: {a: 1}}\n", []string{`f:3: graphql needs a "query"`}},
		{"variable before it is saved", ok + "  - request: GET /{{ id }}\n    save: {id: $.id}\n", []string{`f:3: unknown variable "id", no earlier step saves one`}},
		{"misspelled variable", "steps:\n  - request: GET /\n    save: {token: $.t}\n  - request: GET /\n    headers:\n      A: b\n      Authorization: '{{ tokn }}'\n", []string{`f:7: unknown variable "tokn", did you mean "token"?`}},
		{"variable deep in a body", "steps:\n  - request: POST /\n    body:\n      a:\n        - b: 'x {{ id }}'\n", []string{`f:5: unknown variable "id"`}},
		{"bad selector", "steps:\n  - request: GET /\n    save: {id: id}\n", []string{`f:3: cannot read "id"`}},
		{"bad variable name", "steps:\n  - request: GET /\n    save: {a-b: $.id}\n", []string{`f:3: invalid variable name "a-b"`}},
		{"not a number in JSON", "steps:\n  - request: POST /\n    body: {a: .inf}\n", []string{"f:3: .inf does not exist in JSON"}},
		{"alias to itself", "steps:\n  - request: POST /\n    body: &a [*a]\n", []string{"f:"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse("f", []byte(tt.in), nil)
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

func TestJSONKeepsValues(t *testing.T) {
	vars := Vars{"id": json.Number("9007199254740993"), "name": "Ada", "list": []any{"a"}}
	tests := []struct{ in, want string }{
		{"{a: 1, b: 1.10, c: true, d: null, e: ~, f: ''}", `{"a":1,"b":1.10,"c":true,"d":null,"e":null,"f":""}`},
		{"{day: 2026-01-02, time: 2026-01-02T03:04:05Z}", `{"day":"2026-01-02","time":"2026-01-02T03:04:05Z"}`},
		{"{hex: 0x1F, under: 1_000, half: .5}", `{"half":0.5,"hex":31,"under":1000}`},
		{"{id: '{{ id }}', text: 'no {{id}}', list: '{{ list }}', name: '{{ name }}'}", `{"id":9007199254740993,"list":["a"],"name":"Ada","text":"no 9007199254740993"}`},
		{"[{a: '1'}, no, 'on']", `[{"a":"1"},"no","on"]`},
		{"'{{ id }}{{ id }}'", `"90071992547409939007199254740993"`},
		{"{a: &x [1], b: *x}", `{"a":[1],"b":[1]}`},
	}
	for _, tt := range tests {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(tt.in), &doc); err != nil {
			t.Fatal(err)
		}
		got, err := vars.JSON(doc.Content[0])
		if err != nil || string(got) != tt.want {
			t.Errorf("%s\n got %s (%v)\nwant %s", tt.in, got, err, tt.want)
		}
	}
}

func TestPathEscapes(t *testing.T) {
	got, err := Vars{"v": "a/b c&d?"}.Path("/x/{{ v }}?q={{ v }}")
	if want := "/x/a%2Fb%20c&d%3F?q=a%2Fb+c%26d%3F"; err != nil || got != want {
		t.Errorf("got %q (%v), want %q", got, err, want)
	}
}

func TestExtract(t *testing.T) {
	header := http.Header{"Location": {"/orders/7"}, "Set-Cookie": {"csrf=c1; Path=/"}}
	body := []byte(`{"data":[{"id":12345678901234567890,"a b":"x","none":null}]}`)
	tests := []struct{ from, want, err string }{
		{"$.data[0].id", "12345678901234567890", ""},
		{`$.data[0]["a b"]`, `"x"`, ""},
		{"$.data[0].none", "null", ""},
		{"header location", `"/orders/7"`, ""},
		{"cookie csrf", `"c1"`, ""},
		{"cookie other", "", "no such cookie"},
		{"$.data[1].id", "", "no element 1"},
		{"$.data.id", "", `no "id"`},
		{"$.total", "", `no "total"`},
		{"header X-Missing", "", "no such header"},
	}
	for _, tt := range tests {
		vars := Vars{}
		err := (&Step{Save: map[string]string{"v": tt.from}}).Extract(header, body, vars)
		if tt.err != "" {
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Errorf("%s: error = %v, want %q in it", tt.from, err, tt.err)
			}
			continue
		}
		if got, _ := json.Marshal(vars["v"]); err != nil || string(got) != tt.want {
			t.Errorf("%s = %s (%v), want %s", tt.from, got, err, tt.want)
		}
	}
	if err := (&Step{Save: map[string]string{"v": "$.a"}}).Extract(header, []byte("<html>"), Vars{}); err == nil {
		t.Error("saved a value from HTML")
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"b.yaml": "steps: [{request: GET /b}]", "a.yaml": "steps: [{request: GET /a}]",
		"same.yml": "name: a\nsteps: [{request: GET /}]",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	all, err := Load(dir, []string{"b.yaml", "*.yaml"}, nil)
	if err != nil || len(all) != 2 || all[0].Name != "b" || all[1].Name != "a" {
		t.Errorf("got %v, %v", all, err)
	}
	if _, err := Load(dir, []string{"nope/*.yaml"}, nil); err == nil || !strings.Contains(err.Error(), "nothing matches") {
		t.Errorf("error = %v", err)
	}
	if _, err := Load(dir, []string{"*"}, nil); err == nil || !strings.Contains(err.Error(), `"a" is already used`) {
		t.Errorf("error = %v", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte("steps:\n  - request: POST /{{ a }}\n    body: {a: ['{{ b }}', 1.0]}\n    save: {b: '$.a[0]'}\n"))
	f.Add([]byte("steps: &s\n  - request: GET /\n    body: *s\n"))
	f.Fuzz(func(_ *testing.T, data []byte) { _, _ = Parse("f", data, nil) })
}

func TestEnv(t *testing.T) {
	t.Setenv("FROM_SHELL", "a")
	in := []byte("steps:\n  - request: POST /\n    body: {a: '{{ env.FROM_SHELL }}', b: '{{ env.FROM_FILE }}'}\n")
	s, err := Parse("f", in, map[string]string{"FROM_FILE": "b", "FROM_SHELL": "not used"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Vars().JSON(&s.Steps[0].Body); err != nil || string(got) != `{"a":"a","b":"b"}` {
		t.Errorf("got %s, %v", got, err)
	}
	if _, err := Parse("f", in, nil); err == nil || !strings.Contains(err.Error(), "f:3: the environment variable FROM_FILE is not set") {
		t.Errorf("error = %v", err)
	}
}
