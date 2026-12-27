//go:build unix

package cleanup

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/proc"
)

const crashEnv = "EFFECTDIFF_TEST_CRASH"

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == WatchdogArg {
		_ = Watch(os.Stdin)
		return
	}
	if how := os.Getenv(crashEnv); how != "" {
		crash(how)
	}
	os.Exit(m.Run())
}

// crash registers a process and a directory, prints them and dies.
func crash(how string) {
	reg, err := New()
	if err != nil {
		panic(err)
	}
	dir, err := os.MkdirTemp("", "crash-")
	if err != nil {
		panic(err)
	}
	cmd := sleeper()
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	for _, r := range []Resource{{Kind: Dir, Name: dir}, {Kind: Process, PID: cmd.Process.Pid}} {
		if _, err := reg.Add(r); err != nil {
			panic(err)
		}
	}
	fmt.Println(cmd.Process.Pid, dir)
	if how == "panic" {
		go panic("boom")
	}
	time.Sleep(time.Minute) // until the panic or the SIGKILL from the test
}

// sleeper is a shell with a child, both in one group.
func sleeper() *exec.Cmd {
	cmd := proc.Shell("sleep 60 & wait")
	proc.SetGroup(cmd)
	return cmd
}

func TestNothingSurvivesACrash(t *testing.T) {
	for _, how := range []string{"panic", "kill"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), crashEnv+"="+how, "TMPDIR="+t.TempDir())
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			line, err := bufio.NewReader(out).ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			pidText, dir, _ := strings.Cut(strings.TrimSpace(line), " ")
			pid, err := strconv.Atoi(pidText)
			if err != nil {
				t.Fatal(err)
			}
			if how == "kill" {
				if !proc.Alive(pid) {
					t.Fatal("process is not running before the crash")
				}
				_ = cmd.Process.Kill()
			}
			if err := cmd.Wait(); err == nil {
				t.Fatal("helper exited cleanly")
			}
			eventually(t, "process is gone", func() bool { return !proc.Alive(pid) })
			eventually(t, "directory is gone", func() bool {
				_, err := os.Stat(dir)
				return os.IsNotExist(err)
			})
		})
	}
}

func TestClose(t *testing.T) {
	reg, err := New()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "run")
	kept := filepath.Join(t.TempDir(), "kept")
	for _, d := range []string{dir, kept} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reg.Add(Resource{Kind: Dir, Name: dir}); err != nil {
		t.Fatal(err)
	}
	id, err := reg.Add(Resource{Kind: Dir, Name: kept})
	if err != nil {
		t.Fatal(err)
	}
	reg.Drop(id)

	if err := reg.Close(); err != nil {
		t.Fatal(err)
	}
	if err := reg.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("registered directory is still there")
	}
	if _, err := os.Stat(kept); err != nil {
		t.Error("dropped directory was removed")
	}
	if _, err := reg.Add(Resource{Kind: Dir, Name: dir}); err == nil {
		t.Error("Add works after Close")
	}
}

func TestStopGroupKillsWhatIgnoresTerm(t *testing.T) {
	t.Parallel()
	cmd := proc.Shell("trap '' TERM; echo ready; while :; do sleep 0.1; done")
	proc.SetGroup(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	stopGroup(cmd.Process.Pid)
	_ = cmd.Wait()
	eventually(t, "group is gone", func() bool { return !proc.Alive(cmd.Process.Pid) })
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Errorf("timed out waiting until %s", what)
}
