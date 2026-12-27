//go:build unix

package main

import (
	"os"
	"strings"
	"testing"
)

func (p testProject) trace(args ...string) (stdout, stderr string, code int) {
	p.t.Helper()
	cmd, errOut := p.command()
	cmd.Args = append([]string{cmd.Args[0], "trace"}, args...)
	var out strings.Builder
	cmd.Stdout = &out
	_ = cmd.Run()
	p.nothingLeft()
	return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
}

func TestTrace(t *testing.T) {
	t.Parallel()
	p := newPostgresProject(t)
	scenario, err := os.ReadFile("../../examples/go-postgres/scenarios/order.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p.write("order.yaml", string(scenario))
	stdout, stderr, code := p.trace("order.yaml")
	if code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, stderr)
	}
	_, rest, _ := strings.Cut(stdout, "  2. ")
	create, read, ok := strings.Cut(rest, "  3. GET /orders?after=4 -> 200")
	if !ok || !strings.Contains(create, "POST /orders -> 201") {
		t.Fatalf("unexpected output:\n%s", stdout)
	}
	if !strings.Contains(create, "after the response: INSERT INTO audit") {
		t.Errorf("the late insert is missing in step 2:\n%s", stdout)
	}
	// The working tree has a query per order, and the first step added a fourth.
	if !strings.Contains(read, "(4 times)") || strings.Contains(read, "INSERT") {
		t.Errorf("unexpected step 3:\n%s", read)
	}
}

func TestTraceStopsWithoutAValue(t *testing.T) {
	t.Parallel()
	p := newProject(t, commandConfig)
	p.write("s.yaml", "steps:\n  - request: GET /greeting\n    save: {id: $.id}\n  - request: GET /{{ id }}\n")
	stdout, stderr, code := p.trace("s.yaml")
	if code != exitError || !strings.Contains(stdout, `stopped: cannot save "id"`) || !strings.Contains(stdout, `the response was: {"text":"goodbye"}`) || !strings.Contains(stderr, "1 of 1 scenarios did not run to the end") {
		t.Errorf("exit code = %d\n%s\n%s", code, stdout, stderr)
	}
}
