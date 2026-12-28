//go:build unix

package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// in runs effectdiff with other variables than the ones of the test.
func (p testProject) in(env []string, args ...string) (output string, code int) {
	p.t.Helper()
	cmd, errOut := p.command()
	cmd.Args = append([]string{cmd.Args[0]}, args...)
	cmd.Env = append(cmd.Env, env...)
	var out strings.Builder
	cmd.Stdout = &out
	_ = cmd.Run()
	p.nothingLeft()
	return out.String() + errOut.String(), cmd.ProcessState.ExitCode()
}

func TestEveryLineIsTranslated(t *testing.T) {
	t.Parallel()
	p := newProject(t, commandConfig+"\nscenarios: [s.yaml]\n")
	p.write("s.yaml", "steps: [{request: GET /greeting}]")
	p.write("api.yaml", "openapi: 3.0.0\npaths:\n  /greeting:\n    get: {}\n  /x/{id}:\n    get: {parameters: [{name: id, in: path}]}\n")
	// Requests, scenario names, sides and what the flag package says are data.
	data := []string{"GET ", "base", "head", "s", "1. GET", "-"}
	pseudo := func(args ...string) string {
		t.Helper()
		output, _ := p.in([]string{"EFFECTDIFF_LANG=en-XA"}, args...)
		if lines := unmarked(output, data...); len(lines) > 0 || output == "" {
			t.Errorf("%v: not marked: %q\n%s", args, lines, output)
		}
		return output
	}
	pseudo("nope")
	pseudo("accept", "F1", "--reason", "x")
	pseudo("run")
	result, err := os.ReadFile(filepath.Join(p.dir, ".effectdiff", "last.json"))
	if err != nil || !strings.Contains(string(result), `"lang": "en-XA"`) {
		t.Errorf("%v: the result has no language\n%s", err, result)
	}
	pseudo("show")
	pseudo("show", "F1")
	pseudo("show", "F9")
	pseudo("accept", "F1")
	pseudo("accept", "F1", "--reason", "new wording")
	accepted, err := os.ReadFile(filepath.Join(p.dir, ".effectdiff", "accepted.yaml"))
	if err != nil || strings.ContainsAny(string(accepted), "⟦⟧") || !strings.Contains(string(accepted), "$.text") {
		t.Errorf("%v: accepted.yaml stays English\n%s", err, accepted)
	}
	pseudo("run")
	pseudo("report", "--format", "pdf")
	pseudo("trace")
	pseudo("doctor")
	pseudo("import", "openapi", "api.yaml")
	pseudo("import", "openapi", "api.yaml")
	pseudo("init")

	cmd, errOut := p.command()
	cmd.Args = []string{cmd.Args[0], "record", "again"}
	cmd.Env = append(cmd.Env, "EFFECTDIFF_LANG=en-XA")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	var recorded strings.Builder
	for lines := bufio.NewScanner(out); lines.Scan(); {
		line := lines.Text()
		recorded.WriteString(line + "\n")
		if _, address, ok := strings.Cut(line, "http://localhost:"); ok {
			port, _, _ := strings.Cut(address, " ")
			get(t, "http://localhost:"+port+"/greeting")
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
		}
	}
	_ = cmd.Wait()
	p.nothingLeft()
	if lines := unmarked(recorded.String()+errOut.String(), data...); len(lines) > 0 || cmd.ProcessState.ExitCode() != exitOK {
		t.Errorf("record: not marked: %q\n%s%s", lines, recorded.String(), errOut)
	}
}

func TestLanguageOfTheSystem(t *testing.T) {
	t.Parallel()
	p := newProject(t, commandConfig+"\nscenarios: [s.yaml]\n")
	p.write("s.yaml", "steps: [{request: GET /greeting}]")
	env := []string{"EFFECTDIFF_LANG=", "CI=", "LC_ALL=", "LC_MESSAGES=", "LANG=tr_TR.UTF-8"}
	output, code := p.in(env, "run")
	if code != exitDifferent || !strings.Contains(output, "1 istekten 1 tanesi farklı davranıyor") || !strings.Contains(output, "DİKKAT    GET /greeting") {
		t.Errorf("exit code = %d\n%s", code, output)
	}
	result, err := os.ReadFile(filepath.Join(p.dir, ".effectdiff", "last.json"))
	if err != nil || strings.Contains(string(result), `"lang"`) {
		t.Errorf("%v: only a chosen language is in the result\n%s", err, result)
	}
	if output, _ := p.in(append(env, "CI=true"), "show"); !strings.Contains(output, "WARNING ") {
		t.Errorf("CI is English:\n%s", output)
	}
}
