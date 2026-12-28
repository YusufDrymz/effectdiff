//go:build unix

package main

import (
	"bufio"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

func TestRecordAndReplay(t *testing.T) {
	t.Parallel()
	p := newPostgresProject(t)
	p.git("checkout", "-q", "main.go")
	cmd, stderr := p.command()
	cmd.Args = []string{cmd.Args[0], "record", "Place an order"}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	out := bufio.NewReader(pipe)
	line, err := out.ReadString('\n')
	address := regexp.MustCompile(`http://\S+`).FindString(line)
	if err != nil || address == "" {
		t.Fatalf("%q, %v\n%s", line, err, stderr)
	}
	send := func(method, path, body, token string) string {
		t.Helper()
		req, err := http.NewRequest(method, address+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		text, _ := bufio.NewReader(res.Body).ReadString('\n')
		return text
	}
	token := regexp.MustCompile(`"token":"([^"]+)"`).FindStringSubmatch(send("POST", "/login", `{"password":"open sesame"}`, ""))[1]
	send("POST", "/orders", `{"items":["A"]}`, token)
	send("GET", "/orders", "", "")
	_ = cmd.Process.Signal(syscall.SIGINT)

	var rest strings.Builder
	if _, err := out.WriteTo(&rest); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code != exitOK || !strings.Contains(rest.String(), "all 3 requests are answered as before") {
		t.Fatalf("exit code = %d\n%s\n%s", code, rest.String(), stderr)
	}
	p.nothingLeft()

	recorded, err := os.ReadFile(filepath.Join(p.dir, "effectdiff", "place-an-order.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(recorded), token) || strings.Contains(string(recorded), "sesame") || !strings.Contains(string(recorded), "Bearer {{ token }}") {
		t.Errorf("scenario:\n%s", recorded)
	}
	if got := p.git("status", "--porcelain", "-uall"); strings.Contains(got, "secrets.yaml") {
		t.Errorf("git sees the secrets:\n%s", got)
	}
	// Without the local file, as in CI, the value has to come from outside.
	if err := os.Remove(filepath.Join(p.dir, ".effectdiff", "secrets.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := p.run("trace", "effectdiff/place-an-order.yaml"); code != exitError || !strings.Contains(stderr, "variable EFFECTDIFF_PASSWORD") {
		t.Errorf("exit code = %d\n%s", code, stderr)
	}
}

func TestRunWithTestCommand(t *testing.T) {
	tests := []struct {
		name, script string
		wantCode     int
		want         []string
	}{
		{"passes with both", `curl -sf $EFFECTDIFF_URL/healthz`, exitOK, []string{"No difference that matters in 1 requests"}},
		{"fails with head", `curl -sf $EFFECTDIFF_URL/greeting | grep hello`, exitDifferent, []string{"the tests pass with base and fail with head", `"hello" → "goodbye"`}},
		{"fails with both", `curl -s $EFFECTDIFF_URL/healthz; exit 5`, exitOK, []string{"fails with both versions", "exit status 5"}},
		{"not always the same requests", `curl -s $EFFECTDIFF_URL/healthz $EFFECTDIFF_URL/$$x`, exitOK, []string{"not compared: 1 requests"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, commandConfig)
			stdout, stderr, code := p.run("run", "--", "sh", "-c", tt.script)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d\n%s\n%s", code, tt.wantCode, stdout, stderr)
			}
			for _, want := range tt.want {
				if !strings.Contains(stdout, want) {
					t.Errorf("output is missing %q:\n%s", want, stdout)
				}
			}
		})
	}
	t.Run("sends nothing", func(t *testing.T) {
		t.Parallel()
		if _, stderr, code := newProject(t, commandConfig).run("run", "--", "true"); code != exitError || !strings.Contains(stderr, "$EFFECTDIFF_URL") {
			t.Errorf("exit code = %d\n%s", code, stderr)
		}
	})
}

func TestImport(t *testing.T) {
	t.Parallel()
	p := newProject(t, commandConfig)
	p.write("api.yaml", "openapi: 3.0.0\npaths:\n  /greeting: {get: {}}\n  /x/{id}: {get: {parameters: [{name: id, in: path, required: true}]}}\n")
	stdout, stderr, code := p.run("import", "openapi", "api.yaml", "--config", "effectdiff.yaml")
	if code != exitOK || !strings.Contains(stdout, "with 1 requests") || !strings.Contains(stdout, "1 GET operations were left out") {
		t.Fatalf("exit code = %d\n%s\n%s", code, stdout, stderr)
	}
	if stdout, _, code := p.run("trace", "effectdiff/api.yaml"); code != exitOK || !strings.Contains(stdout, "GET /greeting -> 200") {
		t.Errorf("exit code = %d\n%s", code, stdout)
	}
	if _, stderr, code := p.run("import", "openapi", "api.yaml"); code != exitError || !strings.Contains(stderr, "exists already") {
		t.Errorf("exit code = %d\n%s", code, stderr)
	}
}
