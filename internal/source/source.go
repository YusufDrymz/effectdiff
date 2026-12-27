// Package source checks out the two versions that are compared.
package source

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
)

// Options selects the versions.
type Options struct {
	Dir     string // directory of the config file, inside the repository
	Base    string // empty: the default branch
	Head    string // empty: the working tree, uncommitted changes included
	WorkDir string // where the checkouts go
}

// Tree is one checked out version.
type Tree struct {
	Dir         string // same subdirectory as Options.Dir
	Commit      string
	Uncommitted bool // Commit is a snapshot of the working tree
}

// Prepare checks out base and head. Base is the commit where head branched off,
// so changes that landed on the base branch later do not show up as differences.
func Prepare(ctx context.Context, reg *cleanup.Registry, opts Options) (base, head Tree, err error) {
	g := git{dir: opts.Dir}
	root, err := g.run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return base, head, err
	}
	prefix, err := g.run(ctx, "rev-parse", "--show-prefix")
	if err != nil {
		return base, head, err
	}
	g.dir = root

	tip := opts.Head
	if tip == "" {
		tip = "HEAD"
	}
	if head.Commit, err = g.commit(ctx, tip); err != nil {
		return base, head, err
	}
	baseRef := opts.Base
	if baseRef == "" {
		if baseRef, err = g.defaultBranch(ctx); err != nil {
			return base, head, err
		}
	}
	if base.Commit, err = g.mergeBase(ctx, baseRef, head.Commit); err != nil {
		return base, head, err
	}
	if opts.Head == "" {
		if head.Commit, head.Uncommitted, err = g.snapshot(ctx, head.Commit, opts.WorkDir); err != nil {
			return base, head, fmt.Errorf("snapshot the working tree: %w", err)
		}
	}

	for _, t := range []struct {
		name string
		tree *Tree
	}{{"base", &base}, {"head", &head}} {
		path := filepath.Join(opts.WorkDir, t.name)
		if _, err := reg.Add(cleanup.Resource{Kind: cleanup.Worktree, Name: path, Repo: root}); err != nil {
			return base, head, err
		}
		if _, err := g.run(ctx, "worktree", "add", "--quiet", "--detach", path, t.tree.Commit); err != nil {
			return base, head, err
		}
		t.tree.Dir = filepath.Join(path, filepath.FromSlash(prefix))
		if _, err := os.Stat(t.tree.Dir); err != nil {
			return base, head, fmt.Errorf("%s (%.10s) has no directory %q", t.name, t.tree.Commit, prefix)
		}
	}
	return base, head, nil
}

type git struct {
	dir string
	env []string
}

func (g git) run(ctx context.Context, args ...string) (string, error) {
	// A post-checkout hook of the project must not run for our checkouts.
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Dir = g.dir
	cmd.Env = append(cleanEnv(os.Environ()), g.env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("git %s: %s", args[0], msg)
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimRight(stdout.String(), "\r\n"), nil
}

// cleanEnv drops the variables git sets for hooks. They would point our commands
// at the wrong index or repository when effectdiff runs inside one.
func cleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX", "GIT_COMMON_DIR":
		default:
			out = append(out, kv)
		}
	}
	return out
}

func (g git) commit(ctx context.Context, ref string) (string, error) {
	out, err := g.run(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("no commit found for %q", ref)
	}
	return out, nil
}

func (g git) defaultBranch(ctx context.Context) (string, error) {
	if ref, err := g.run(ctx, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		return ref, nil
	}
	for _, ref := range []string{"origin/main", "origin/master", "main", "master"} {
		if _, err := g.commit(ctx, ref); err == nil {
			return ref, nil
		}
	}
	return "", errors.New("cannot tell the default branch, pass --base")
}

func (g git) mergeBase(ctx context.Context, base, head string) (string, error) {
	commit, err := g.commit(ctx, base)
	if err != nil {
		return "", err
	}
	out, err := g.run(ctx, "merge-base", commit, head)
	if err == nil || ctx.Err() != nil {
		return out, err
	}
	if shallow, _ := g.run(ctx, "rev-parse", "--is-shallow-repository"); shallow == "true" {
		return "", fmt.Errorf("the clone is too shallow to find where head left %q, fetch the full history (fetch-depth: 0 in GitHub Actions)", base)
	}
	return "", fmt.Errorf("%q and head have no common commit", base)
}

// snapshot turns the working tree into a commit without touching the user's
// index, branch or files. Ignored files stay out, as they would in CI.
func (g git) snapshot(ctx context.Context, head, workDir string) (commit string, changed bool, err error) {
	index, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", false, err
	}
	// Starting from a copy keeps git from hashing every file again.
	tmp := filepath.Join(workDir, "index")
	if err := copyFile(tmp, index); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	defer func() { _ = os.Remove(tmp) }()

	g.env = []string{
		"GIT_INDEX_FILE=" + tmp,
		"GIT_AUTHOR_NAME=effectdiff", "GIT_AUTHOR_EMAIL=effectdiff@localhost",
		"GIT_COMMITTER_NAME=effectdiff", "GIT_COMMITTER_EMAIL=effectdiff@localhost",
	}
	if _, err := g.run(ctx, "add", "--all"); err != nil {
		return "", false, err
	}
	tree, err := g.run(ctx, "write-tree")
	if err != nil {
		return "", false, err
	}
	headTree, err := g.run(ctx, "rev-parse", head+"^{tree}")
	if err != nil {
		return "", false, err
	}
	if tree == headTree {
		return head, false, nil
	}
	commit, err = g.run(ctx, "commit-tree", "--no-gpg-sign", "-p", head, "-m", "effectdiff snapshot", tree)
	return commit, true, err
}

func copyFile(dst, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
