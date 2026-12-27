//go:build unix

package main

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
)

const (
	mainEnv   = "EFFECTDIFF_TEST_MAIN"
	dockerEnv = "EFFECTDIFF_TEST_DOCKER"
)

// The test binary stands in for effectdiff, so the tests see real processes,
// signals and exit codes.
func TestMain(m *testing.M) {
	if os.Getenv(mainEnv) != "" || len(os.Args) == 2 && os.Args[1] == cleanup.WatchdogArg {
		main()
		return
	}
	os.Exit(m.Run())
}

type testProject struct {
	t        *testing.T
	dir, tmp string
}

// newProject is a repository with the example service. Its committed version
// says "hello", the working tree says "goodbye".
func newProject(t *testing.T, config string) testProject {
	t.Helper()
	p := testProject{t, t.TempDir(), t.TempDir()}
	src, err := os.ReadFile("../../examples/go/main.go")
	if err != nil {
		t.Fatal(err)
	}
	p.write("main.go", string(src))
	p.write("go.mod", "module example\n\ngo 1.26\n")
	p.write("effectdiff.yaml", config)
	p.git("init", "-q", "-b", "main")
	p.commit()
	p.write("main.go", strings.ReplaceAll(string(src), `"hello"`, `"goodbye"`))
	return p
}

func (p testProject) write(name, content string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.dir, name), []byte(content), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p testProject) git(args ...string) string {
	p.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = p.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		p.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (p testProject) commit() {
	p.t.Helper()
	p.git("add", "-A")
	p.git("commit", "-q", "-m", "change")
}

func (p testProject) command(args ...string) (*exec.Cmd, *bytes.Buffer) {
	cmd := exec.Command(os.Args[0], append([]string{"up"}, args...)...)
	cmd.Dir = p.dir
	cmd.Env = append(os.Environ(), mainEnv+"=1", "TMPDIR="+p.tmp)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	return cmd, &stderr
}

// up starts effectdiff and returns the addresses of base and head.
func (p testProject) up() (cmd *exec.Cmd, urls []string) {
	p.t.Helper()
	cmd, stderr := p.command()
	out, err := cmd.StdoutPipe()
	if err != nil {
		p.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { _ = cmd.Process.Kill() })
	lines := bufio.NewScanner(out)
	for len(urls) < 2 && lines.Scan() {
		urls = append(urls, strings.Fields(lines.Text())[1])
	}
	if len(urls) < 2 {
		_ = cmd.Wait()
		p.t.Fatalf("services did not start:\n%s", stderr)
	}
	return cmd, urls
}

// fails runs effectdiff to the end and returns what it printed.
func (p testProject) fails() string {
	p.t.Helper()
	cmd, stderr := p.command()
	_ = cmd.Run()
	if code := cmd.ProcessState.ExitCode(); code != exitError {
		p.t.Errorf("exit code = %d, want %d\n%s", code, exitError, stderr)
	}
	p.nothingLeft()
	return stderr.String()
}

func (p testProject) nothingLeft(urls ...string) {
	p.t.Helper()
	clean := func() bool {
		for _, u := range urls {
			if reachable(p.t, u) {
				return false
			}
		}
		// The go command keeps its own files in the temp directory for a moment.
		left, err := filepath.Glob(filepath.Join(p.tmp, "effectdiff-*"))
		return err == nil && len(left) == 0 && strings.Count(p.git("worktree", "list"), "\n") == 1
	}
	for deadline := time.Now().Add(20 * time.Second); !clean(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			left, _ := filepath.Glob(filepath.Join(p.tmp, "*"))
			p.t.Fatalf("left behind: files %v\nworktrees:\n%s", left, p.git("worktree", "list"))
		}
	}
}

func reachable(t *testing.T, raw string) bool {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.DialTimeout("tcp", u.Host, time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func get(t *testing.T, url string) string {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func (p testProject) checkVersions(urls []string) {
	p.t.Helper()
	for i, want := range []string{"hello", "goodbye"} {
		if got := get(p.t, urls[i]+"/greeting"); !strings.Contains(got, want) {
			p.t.Errorf("%s answered %q, want %q in it", urls[i], got, want)
		}
	}
}

const commandConfig = `
service:
  build: go build -o bin/example .
  start: ./bin/example
  ready: /healthz
`

func TestUpAndStop(t *testing.T) {
	for _, tt := range []struct {
		name     string
		signal   os.Signal
		wantCode int
	}{
		{"ctrl-c", os.Interrupt, exitOK},
		{"terminate", syscall.SIGTERM, exitOK},
		{"kill", os.Kill, -1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, commandConfig)
			cmd, urls := p.up()
			p.checkVersions(urls)
			if err := cmd.Process.Signal(tt.signal); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()
			if code := cmd.ProcessState.ExitCode(); code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			p.nothingLeft(urls...)
		})
	}
}

func TestStopDuringBuild(t *testing.T) {
	t.Parallel()
	p := newProject(t, "service:\n  build: sleep 60\n  start: ./never\n")
	cmd, _ := p.command()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if logs, _ := filepath.Glob(filepath.Join(p.tmp, "effectdiff-*", "head-build.log")); len(logs) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("build did not start")
		}
	}
	start := time.Now()
	_ = cmd.Process.Signal(os.Interrupt)
	_ = cmd.Wait()
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %s to stop", took)
	}
	p.nothingLeft()
}

func TestUpFailures(t *testing.T) {
	tests := []struct {
		name, config string
		want         []string
	}{
		{
			"build fails",
			"service:\n  build: echo broken on purpose; exit 3\n  start: ./x\n",
			[]string{"build failed: exit status 3", "broken on purpose"},
		},
		{
			"exits early",
			"service:\n  start: echo cannot reach the database; exit 4\n",
			[]string{"exited before it was ready", "cannot reach the database"},
		},
		{
			"never ready",
			"service:\n  start: echo waiting for the queue; sleep 60\n  ready_timeout: 1s\n",
			[]string{"not ready after 1s", "nothing listens on", "waiting for the queue"},
		},
		{
			"readiness check fails",
			"service:\n  build: go build -o bin/example .\n  start: ./bin/example\n  ready: /missing\n  ready_timeout: 2s\n",
			[]string{"not ready after 2s", "/missing returned 404", "listening on"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := newProject(t, tt.config).fails()
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Errorf("output is missing %q:\n%s", want, got)
				}
			}
		})
	}
}

func TestUpReportsAServiceThatDies(t *testing.T) {
	t.Parallel()
	// Only head dies: its source says goodbye.
	p := newProject(t, `
service:
  build: go build -o bin/example .
  start: ./bin/example & sleep 2; if grep -q goodbye main.go; then echo out of memory; exit 7; fi; wait
  ready: /healthz
`)
	got := p.fails()
	for _, want := range []string{"head: service exited: exit status 7", "out of memory"} {
		if !strings.Contains(got, want) {
			t.Errorf("output is missing %q:\n%s", want, got)
		}
	}
}

func TestUpExplainsAFixedPort(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()
	p := newProject(t, `
service:
  build: go build -o bin/example .
  start: PORT=`+port+` ./bin/example || sleep 60
  port: `+port+`
  ready: /healthz
  ready_timeout: 3s
`)
	if got, want := p.fails(), "has to listen on $PORT or {{ service.port }}"; !strings.Contains(got, want) {
		t.Errorf("output is missing %q:\n%s", want, got)
	}
}

func TestUpWithDockerfile(t *testing.T) {
	if os.Getenv(dockerEnv) == "" {
		t.Skipf("set %s=1 to run tests that need Docker", dockerEnv)
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGKILL} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			p := newProject(t, "service:\n  dockerfile: Dockerfile\n  port: 8080\n  ready: /healthz\n")
			// Built here and copied into an empty image, so nothing is pulled.
			p.write("Dockerfile", "FROM scratch\nCOPY example /example\nCMD [\"/example\"]\n")
			p.build()
			p.git("add", "-A")
			source, err := os.ReadFile(filepath.Join(p.dir, "main.go"))
			if err != nil {
				t.Fatal(err)
			}
			p.write("main.go", strings.ReplaceAll(string(source), `"goodbye"`, `"hello"`))
			p.build()
			p.commit()
			p.write("main.go", string(source))
			p.build()

			cmd, urls := p.up()
			p.checkVersions(urls)
			runs, err := filepath.Glob(filepath.Join(p.tmp, "effectdiff-*"))
			if err != nil || len(runs) != 1 {
				t.Fatalf("runs = %v, err = %v", runs, err)
			}
			label := "label=effectdiff.run=" + strings.TrimPrefix(filepath.Base(runs[0]), "effectdiff-")
			if got := dockerList(t, label); len(got) != 4 {
				t.Fatalf("expected 2 containers and 2 images, got %v", got)
			}
			_ = cmd.Process.Signal(sig)
			_ = cmd.Wait()
			p.nothingLeft(urls...)
			if got := dockerList(t, label); len(got) != 0 {
				t.Errorf("left behind in Docker: %v", got)
			}
		})
	}
}

func (p testProject) build() {
	p.t.Helper()
	cmd := exec.Command("go", "build", "-o", "example", ".")
	cmd.Dir = p.dir
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		p.t.Fatalf("%v\n%s", err, out)
	}
}

func dockerList(t *testing.T, filter string) []string {
	t.Helper()
	var all []string
	for _, args := range [][]string{
		{"ps", "-a", "-q", "--filter", filter},
		{"image", "ls", "-q", "--filter", filter},
	} {
		out, err := exec.Command("docker", args...).Output()
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, strings.Fields(string(out))...)
	}
	return all
}
