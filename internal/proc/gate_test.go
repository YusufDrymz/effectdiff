//go:build unix

package proc

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestGateNotOpenedRunsNothing(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	cmd := Shell("touch '" + marker + "'")
	_, release, err := Gate(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	release() // what the death of effectdiff looks like to the child
	if err := cmd.Wait(); err == nil {
		t.Error("the gate let the child through")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the command ran")
	}
}

// What the command sees is the same with and without the gate.
func TestGateChangesNothing(t *testing.T) {
	const line = `env | grep -v '^_=' | sort; cat; (: <&3) 2>/dev/null && echo "3 is open"; echo "$$ done"; exit 7`
	run := func(gated bool) (string, int, int) {
		var out strings.Builder
		cmd := Shell(line)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "A=b c", "effectdiff_gate=mine"}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader("input\n"), &out, io.Discard
		SetGroup(cmd)
		open := func() {}
		if gated {
			o, release, err := Gate(cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			open = o
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		open()
		var exit *exec.ExitError
		if err := cmd.Wait(); !errors.As(err, &exit) {
			t.Fatal(err)
		}
		return out.String(), exit.ExitCode(), cmd.Process.Pid
	}
	want, wantCode, _ := run(false)
	got, code, pid := run(true)
	lines := func(s string) []string {
		out := strings.Split(strings.TrimSpace(s), "\n")
		return out[:len(out)-1] // the last one has the process id
	}
	if code != wantCode || !slices.Equal(lines(got), lines(want)) {
		t.Errorf("exit %d, output:\n%s\nwant exit %d:\n%s", code, got, wantCode, want)
	}
	// The command keeps the process id that was registered.
	if !strings.Contains(got, strconv.Itoa(pid)+" done") {
		t.Errorf("output %q, want process %d", got, pid)
	}
}

func TestGateKeepsAMissingProgramAnError(t *testing.T) {
	if _, _, err := Gate(exec.Command("effectdiff-no-such-program")); err == nil {
		t.Error("no error")
	}
}
