package main

import (
	"bytes"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/compare"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/record"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
)

func TestLinksAreNotWrittenThrough(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("links need rights there")
	}
	tests := []struct {
		name, link string
		dir        bool // the link leads to a directory
	}{
		{"state directory", ".effectdiff", true},
		{"recordings", ".effectdiff/recordings", true},
		{"result", ".effectdiff/last.json", false},
		{"secrets", ".effectdiff/secrets.yaml", false},
		{"ignore file", ".effectdiff/.gitignore", false},
		{"scenario directory", "effectdiff", true},
		{"scenario", "effectdiff/a.yaml", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			target := outside
			if !tt.dir {
				target = filepath.Join(outside, "victim") // does not exist yet
			}
			link := filepath.Join(root, filepath.FromSlash(tt.link))
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			config := filepath.Join(root, "effectdiff.yaml")
			var err error
			if strings.HasPrefix(tt.link, ".effectdiff") {
				err = stateOf(config).addSecrets(map[string]string{"A": "b"})
				if err == nil {
					err = stateOf(config).save(&report{})
				}
			} else {
				var path string
				if path, err = scenarioFile(config, "a", false); err == nil {
					err = saveScenario(config, path, &record.Recording{Scenario: []byte("x")}, &bytes.Buffer{})
				}
			}
			if err == nil || !strings.Contains(err.Error(), "symbolic link") {
				t.Errorf("error = %v, want a refusal of the link", err)
			}
			if left, _ := os.ReadDir(outside); len(left) != 0 {
				t.Errorf("written outside: %v", left)
			}
		})
	}
}

// A reader that has the old result open keeps a whole one.
func TestResultIsReplacedNotOverwritten(t *testing.T) {
	st := stateOf(filepath.Join(t.TempDir(), "effectdiff.yaml"))
	write := func(base string) {
		t.Helper()
		if err := st.addSecrets(map[string]string{"A": base}); err != nil {
			t.Fatal(err)
		}
		if err := st.accept([]finding.Finding{{Fingerprint: base}}, "r"); err != nil {
			t.Fatal(err)
		}
		if err := st.save(&report{Base: base}); err != nil {
			t.Fatal(err)
		}
	}
	write("first")
	paths := []string{filepath.Join(string(st), "last.json"), st.page(), st.accepted(), st.secretsFile()}
	var copies []string
	var before [][]byte
	for _, path := range paths {
		if err := os.Link(path, path+".old"); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		copies, before = append(copies, path+".old"), append(before, data)
	}
	write("second")
	for i, path := range copies {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, before[i]) {
			t.Errorf("%s was written in place", paths[i])
		}
	}
}

func TestExistingWorkDirSurvives(t *testing.T) {
	theirs := t.TempDir()
	reg, err := cleanup.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := makeWorkDir(reg, theirs); err == nil {
		t.Error("a directory that exists was taken")
	}
	if err := reg.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(theirs); err != nil {
		t.Errorf("removed although the run did not create it: %v", err)
	}
}

func TestFailedTestsKeepTheirOutputOutOfTheFinding(t *testing.T) {
	var stderr bytes.Buffer
	ran := []driver.Result{{Steps: make([]driver.Step, 1)}}
	base := compare.Run{Started: time.Unix(1, 0), Results: ran}
	head := compare.Run{Started: time.Unix(2, 0), Results: ran}
	c := comparison{tests: &testRun{line: "go test"}, stderr: &stderr, failures: map[time.Time]error{
		head.Started: &runtime.LogError{Msg: "the test command failed: exit status 1", Log: "token=hunter2"},
	}}
	var r report
	if err := c.judgeTests(&r, []compare.Run{base}, []compare.Run{head}); err != nil {
		t.Fatal(err)
	}
	if len(r.Findings) != 1 || r.Findings[0].Head != "the test command failed: exit status 1" {
		t.Errorf("findings = %+v", r.Findings)
	}
	if !strings.Contains(stderr.String(), "hunter2") {
		t.Errorf("the log is not on stderr: %q", stderr.String())
	}
}

func TestBaseIsNotReusedWithCompose(t *testing.T) {
	cfg := &config.Config{}
	if !reusable(cfg) {
		t.Error("a plain service reuses base")
	}
	cfg.Compose.File = []string{"compose.yaml"}
	if reusable(cfg) {
		t.Error("with compose base has to run again")
	}
}
