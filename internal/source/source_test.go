package source

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == cleanup.WatchdogArg {
		_ = cleanup.Watch(os.Stdin)
		return
	}
	os.Exit(m.Run())
}

type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) repo {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := repo{t, dir}
	r.git("init", "-q", "-b", "main")
	r.git("config", "user.name", "Test")
	r.git("config", "user.email", "test@example.com")
	r.git("config", "commit.gpgsign", "false")
	r.write("app/file.txt", "one")
	r.write(".gitignore", "ignored.txt\n")
	r.commit("first")
	return r
}

func (r repo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r repo) write(name, content string) {
	r.t.Helper()
	path := filepath.Join(r.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r repo) commit(msg string) string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "-m", msg)
	return r.git("rev-parse", "HEAD")
}

func (r repo) prepare(opts Options) (base, head Tree, err error) {
	r.t.Helper()
	reg, err := cleanup.New()
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() {
		if err := reg.Close(); err != nil {
			r.t.Error(err)
		}
		if list := r.git("worktree", "list"); strings.Count(list, "\n") != 0 {
			r.t.Errorf("worktrees left behind:\n%s", list)
		}
	})
	if opts.Dir == "" {
		opts.Dir = r.dir
	}
	opts.WorkDir, err = filepath.EvalSymlinks(r.t.TempDir())
	if err != nil {
		r.t.Fatal(err)
	}
	return Prepare(r.t.Context(), reg, opts)
}

func read(t *testing.T, elem ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(elem...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestBaseIsWhereHeadBranchedOff(t *testing.T) {
	r := newRepo(t)
	fork := r.git("rev-parse", "HEAD")
	r.git("checkout", "-q", "-b", "feature")
	r.write("app/file.txt", "feature")
	feature := r.commit("feature")
	r.git("checkout", "-q", "main")
	r.write("app/file.txt", "later on main")
	r.commit("later")

	base, head, err := r.prepare(Options{Head: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if base.Commit != fork || head.Commit != feature || head.Uncommitted {
		t.Errorf("base = %+v, head = %+v", base, head)
	}
	if got := read(t, head.Dir, "app/file.txt"); got != "feature" {
		t.Errorf("head has %q", got)
	}
}

func TestWorkingTreeSnapshot(t *testing.T) {
	r := newRepo(t)
	r.write("app/staged.txt", "staged")
	r.git("add", "app/staged.txt")
	r.write("app/file.txt", "edited")
	r.write("app/new.txt", "untracked")
	r.write("ignored.txt", "ignored")
	before := r.git("status", "--porcelain")

	// Started from a subdirectory, the checkouts point at the same subdirectory.
	base, head, err := r.prepare(Options{Dir: filepath.Join(r.dir, "app")})
	if err != nil {
		t.Fatal(err)
	}
	if !head.Uncommitted {
		t.Error("head is not marked as uncommitted")
	}
	if got := read(t, base.Dir, "file.txt"); got != "one" {
		t.Errorf("base has %q", got)
	}
	for name, want := range map[string]string{"file.txt": "edited", "new.txt": "untracked", "staged.txt": "staged"} {
		if got := read(t, head.Dir, name); got != want {
			t.Errorf("head %s = %q, want %q", name, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(head.Dir, "..", "ignored.txt")); err == nil {
		t.Error("ignored file ended up in the snapshot")
	}
	if after := r.git("status", "--porcelain"); after != before {
		t.Errorf("git status changed from\n%s\nto\n%s", before, after)
	}
}

// An edit within the second of the commit that keeps the size of the file. Git
// recognizes it by the time of the index, which a copy must not change.
func TestEditInTheSameSecondAsTheCommit(t *testing.T) {
	r := newRepo(t)
	untilNextSecond := func() {
		time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second + 20*time.Millisecond)))
	}
	untilNextSecond()
	r.write("app/file.txt", "abc")
	r.commit("second")
	r.write("app/file.txt", "xyz")
	untilNextSecond()
	_, head, err := r.prepare(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, head.Dir, "app/file.txt"); got != "xyz" || !head.Uncommitted {
		t.Errorf("head has %q, uncommitted = %v", got, head.Uncommitted)
	}
}

func TestCleanWorkingTreeIsHead(t *testing.T) {
	r := newRepo(t)
	base, head, err := r.prepare(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if head.Uncommitted || head.Commit != base.Commit {
		t.Errorf("base = %+v, head = %+v", base, head)
	}
}

func TestProjectHooksDoNotRun(t *testing.T) {
	r := newRepo(t)
	marker := filepath.Join(r.dir, "hook-ran")
	r.write(".git/hooks/post-checkout", "#!/bin/sh\ntouch '"+marker+"'\n")
	if err := os.Chmod(filepath.Join(r.dir, ".git/hooks/post-checkout"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.prepare(Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("post-checkout hook ran")
	}
}

func TestPrepareErrors(t *testing.T) {
	r := newRepo(t)
	r.git("checkout", "-q", "--orphan", "unrelated")
	r.commit("unrelated")
	r.git("checkout", "-q", "main")

	shallow := repo{t, filepath.Join(t.TempDir(), "clone")}
	r.write("app/file.txt", "two")
	r.commit("second")
	r.git("checkout", "-q", "-b", "feature", "HEAD~1")
	r.write("app/file.txt", "three")
	r.commit("third")
	r.git("clone", "-q", "--depth=1", "--no-single-branch", "file://"+r.dir, shallow.dir)

	tests := []struct {
		name string
		repo repo
		opts Options
		want string
	}{
		{"unknown base", r, Options{Base: "nope"}, `no commit found for "nope"`},
		{"ref that looks like a flag", r, Options{Base: "--all"}, `no commit found for "--all"`},
		{"unrelated history", r, Options{Base: "unrelated"}, "no common commit"},
		{"shallow clone", shallow, Options{Base: "origin/main"}, "too shallow"},
		{"not a repository", r, Options{Dir: t.TempDir()}, "not a git repository"},
	}
	t.Setenv("LC_ALL", "C")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.repo.t = t
			_, _, err := tt.repo.prepare(tt.opts)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want %q in it", err, tt.want)
			}
		})
	}
}
