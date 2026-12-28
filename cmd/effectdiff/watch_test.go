//go:build unix

package main

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/compare"
	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/finding"
)

const (
	watchConfig   = "service:\n  build: go build -o app .\n  start: ./app\n  ready: /healthz\nscenarios: [greet.yaml]\n"
	watchScenario = "name: greet\nsteps:\n  - request: GET /greeting\n"
)

// Without a database a comparison needs no Docker.
func TestRunWatch(t *testing.T) {
	p := newProject(t, watchConfig)
	p.write("greet.yaml", watchScenario)
	p.git("add", "greet.yaml")
	p.git("commit", "-q", "-m", "scenario")

	cmd := exec.Command(os.Args[0], "run", "--watch")
	cmd.Dir = p.dir
	cmd.Env = append(os.Environ(), mainEnv+"=1", "TMPDIR="+p.tmp)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	lines := bufio.NewScanner(out)
	// round reads what is printed until the next wait.
	round := func() string {
		t.Helper()
		var b strings.Builder
		for lines.Scan() {
			b.WriteString(lines.Text() + "\n")
			if strings.HasPrefix(lines.Text(), "waiting for changes") {
				return b.String()
			}
		}
		t.Fatalf("effectdiff stopped:\n%s", &b)
		return ""
	}
	expect := func(got string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Fatalf("no %q in:\n%s", w, got)
			}
		}
	}
	first := round()
	expect(first, "goodbye")
	if strings.Contains(first, "reusing") {
		t.Fatalf("nothing to reuse yet:\n%s", first)
	}

	source, err := os.ReadFile(filepath.Join(p.dir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	saved := time.Now()
	p.write("main.go", strings.ReplaceAll(string(source), `"goodbye"`, `"hello"`))
	expect(round(), "reusing the runs of base", "No difference")
	t.Logf("result %v after saving", time.Since(saved).Round(10*time.Millisecond))
	p.write("main.go", strings.ReplaceAll(string(source), `"goodbye"`, `"later"`))
	expect(round(), "reusing the runs of base", "later")

	// Another scenario is another question for base.
	p.write("greet.yaml", watchScenario+"  - request: GET /healthz\n")
	changed := round()
	if strings.Contains(changed, "reusing") {
		t.Fatalf("base of the old scenarios was reused:\n%s", changed)
	}

	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	for lines.Scan() {
	}
	_ = cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code != exitDifferent {
		t.Errorf("exit code = %d, want that of the last comparison", code)
	}
	p.nothingLeft()
}

func TestBaseCacheKeepsOnlyHealthyRuns(t *testing.T) {
	run := func(status int) compare.Run {
		return compare.Run{Results: []driver.Result{{Steps: []driver.Step{{Response: driver.Response{Status: status}}}}}}
	}
	now := time.Now()
	var c baseCache
	c.open("a", now)
	c.keep(map[string]compare.Run{"base": run(200), "base-2": run(200)})
	c.open("a", now.Add(time.Minute))
	if len(c.runs) != 2 {
		t.Fatalf("kept %d runs", len(c.runs))
	}
	for name, stale := range map[string]func(){
		"other key": func() { c.open("b", now) },
		"old":       func() { c.open("a", now.Add(baseMaxAge+time.Second)) },
		"failing":   func() { c.keep(map[string]compare.Run{"base-3": run(503)}); c.open("a", now) },
	} {
		c.key, c.made, c.runs = "a", now, map[string]compare.Run{"base": run(200), "base-2": run(200)}
		if stale(); len(c.runs) != 0 {
			t.Errorf("%s: %d runs are still there", name, len(c.runs))
		}
	}
}

func TestBuildWithoutCachedVersions(t *testing.T) {
	newOne := func(name string, like *version) *version {
		v := &version{like: like}
		v.spec.Name = name
		return v
	}
	cached := newOne("base", nil)
	a, b := newOne("base-4", cached), newOne("base-5", cached)
	head := newOne("head-3", nil)
	(&comparison{}).buildWith([]*version{head, a, b})
	if a.like != nil || a.spec.Image != "" || b.like != a || b.spec.Image != "base-4" || head.like != nil {
		t.Errorf("a.like = %v, b.like = %v, image %q", a.like, b.like, b.spec.Image)
	}
}

// The page accepts what "accept" would, and the numbers stay.
func TestAcceptFromThePage(t *testing.T) {
	st := state(t.TempDir())
	found := func(id, fp string) finding.Finding {
		return finding.Finding{ID: id, Fingerprint: fp, Request: "GET /a", Severity: finding.Warning}
	}
	r := &report{Findings: []finding.Finding{found("F1", "one"), found("F2", "two")}, Accepted: []finding.Finding{}}
	if err := st.save(r); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][2]string{{"one", "  "}, {"gone", "why"}} {
		if err := st.acceptFingerprints([]string{bad[0]}, bad[1]); err == nil {
			t.Errorf("accepted %q with reason %q", bad[0], bad[1])
		}
	}
	if err := st.acceptFingerprints([]string{"one"}, "new wording"); err != nil {
		t.Fatal(err)
	}
	accepted, err := finding.LoadAccepted(st.accepted())
	if err != nil || len(accepted) != 1 || accepted[0].Reason != "new wording" || accepted[0].Fingerprint != "one" {
		t.Fatalf("accepted.yaml = %+v, %v", accepted, err)
	}
	view, err := st.view()
	if err != nil {
		t.Fatal(err)
	}
	ids := func(list []finding.Finding) (out []string) {
		for _, f := range list {
			out = append(out, f.ID)
		}
		return out
	}
	if !slices.Equal(ids(view.Findings), []string{"F2"}) || !slices.Equal(ids(view.Accepted), []string{"F1"}) {
		t.Errorf("open %v, accepted %v", ids(view.Findings), ids(view.Accepted))
	}
}
