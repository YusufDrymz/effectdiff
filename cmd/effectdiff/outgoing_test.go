//go:build unix

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

// The service passes a greeting on that it gets from another service.
const greeter = `package main

import (
	"io"
	"net/http"
	"os"
	"strings"
)

func main() {
	http.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {})
	http.HandleFunc("GET /greeting", func(w http.ResponseWriter, _ *http.Request) {
		req, _ := http.NewRequest("POST", os.Getenv("NAMES_URL")+"/names", strings.NewReader("{\"lang\":\"en\"}"))
		req.Header.Set("Authorization", "Bearer sk-very-secret")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		body, _ := io.ReadAll(res.Body)
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(body)
	})
	_ = http.ListenAndServe(":"+os.Getenv("PORT"), nil)
}
`

func TestRecordedCalls(t *testing.T) {
	t.Parallel()
	var asked atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.Header.Get("Authorization") != "Bearer sk-very-secret" {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = io.WriteString(w, `{"name":"Ada"}`)
	}))
	defer upstream.Close()

	p := newProject(t, fmt.Sprintf("service:\n  build: go build -o bin/example .\n  start: ./bin/example\n  ready: /healthz\n"+
		"  env: {NAMES_URL: '{{ http.names.url }}'}\ndependencies:\n  http.names: {upstream: '%s'}\nscenarios: [greet.yaml]\n", upstream.URL))
	p.write("greet.yaml", "name: greet\nsteps:\n  - request: GET /greeting\n")
	p.write("main.go", greeter)
	p.commit()

	effectdiff := func(args ...string) (stdout, stderr string, code int) {
		cmd, errOut := p.command()
		cmd.Args = append(cmd.Args[:1], args...)
		var out strings.Builder
		cmd.Stdout = &out
		_ = cmd.Run()
		p.nothingLeft()
		return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
	}
	compared := func() (r report, code int) {
		out, errOut, code := effectdiff("run", "--json")
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%v\n%s", err, errOut)
		}
		return r, code
	}

	r, code := compared()
	if code != exitOK || asked.Load() != 0 || len(r.Warnings) == 0 || !strings.Contains(strings.Join(r.Warnings, "\n"), "trace --record") {
		t.Errorf("without a recording: exit code %d, %d real calls, warnings %q", code, asked.Load(), r.Warnings)
	}

	if out, errOut, code := effectdiff("trace", "--record"); code != exitOK || asked.Load() != 1 || !strings.Contains(out, "POST "+upstream.URL+"/names  -> 200") {
		t.Fatalf("recording: exit code %d, %d real calls\n%s%s", code, asked.Load(), out, errOut)
	}
	data, err := os.ReadFile(filepath.Join(p.dir, ".effectdiff", "recordings", "names.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Ada") || strings.Contains(string(data), "very-secret") {
		t.Errorf("recorded %s", data)
	}
	if out := p.git("status", "--short", "-uall"); !strings.Contains(out, ".effectdiff/recordings/names.json") || strings.Contains(out, "last.json") {
		t.Errorf("git sees\n%s", out)
	}

	p.write("main.go", strings.Replace(greeter, `\"en\"`, `\"tr\"`, 1))
	r, code = compared()
	if code != exitDifferent || asked.Load() != 1 || len(r.Findings) != 1 || r.Findings[0].Kind != finding.CallValue ||
		r.Findings[0].Subject != "POST names /names $.lang" || len(r.Warnings) != 0 {
		t.Errorf("exit code %d, %d real calls, warnings %q, found %+v", code, asked.Load(), r.Warnings, r.Findings)
	}
}

// A scenario that is broken from the start must not turn CI green.
func TestScenarioStopsInBase(t *testing.T) {
	t.Parallel()
	p := newProject(t, "service:\n  build: go build -o bin/example .\n  start: ./bin/example\n  ready: /healthz\nscenarios: [greet.yaml]\n")
	p.write("greet.yaml", "name: greet\nsteps:\n  - request: GET /healthz\n    save: { id: $.id }\n  - request: GET /greeting\n")
	cmd, stderr := p.command()
	cmd.Args = append(cmd.Args[:1], "run")
	var out strings.Builder
	cmd.Stdout = &out
	_ = cmd.Run()
	p.nothingLeft()
	if code := cmd.ProcessState.ExitCode(); code != exitError || !strings.Contains(out.String(), "not everything was compared") {
		t.Errorf("exit code %d\n%s%s", code, &out, stderr)
	}
}
