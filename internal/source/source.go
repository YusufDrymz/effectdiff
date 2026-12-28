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
	c, err := open(ctx, reg, opts)
	if err != nil {
		return base, head, err
	}
	tip, err := c.tip(ctx)
	if err != nil {
		return base, head, err
	}
	baseRef := opts.Base
	if baseRef == "" {
		if baseRef, err = c.git.defaultBranch(ctx); err != nil {
			return base, head, err
		}
	}
	if base.Commit, err = c.git.mergeBase(ctx, baseRef, tip); err != nil {
		return base, head, err
	}
	if err := c.checkOut(ctx, "base", &base); err != nil {
		return base, head, err
	}
	head, err = c.head(ctx, tip)
	return base, head, err
}

// Head checks out only the version with the change.
func Head(ctx context.Context, reg *cleanup.Registry, opts Options) (Tree, error) {
	c, err := open(ctx, reg, opts)
	if err != nil {
		return Tree{}, err
	}
	tip, err := c.tip(ctx)
	if err != nil {
		return Tree{}, err
	}
	return c.head(ctx, tip)
}

type checkout struct {
	git    git // in the root of the repository
	prefix string
	reg    *cleanup.Registry
	opts   Options
}

func open(ctx context.Context, reg *cleanup.Registry, opts Options) (*checkout, error) {
	g := git{dir: opts.Dir}
	root, err := g.run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	prefix, err := g.run(ctx, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	return &checkout{git: git{dir: root}, prefix: prefix, reg: reg, opts: opts}, nil
}

func (c *checkout) tip(ctx context.Context) (string, error) {
	if c.opts.Head == "" {
		return c.git.commit(ctx, "HEAD")
	}
	return c.git.commit(ctx, c.opts.Head)
}

func (c *checkout) head(ctx context.Context, tip string) (Tree, error) {
	t := Tree{Commit: tip}
	if c.opts.Head == "" {
		var err error
		if t.Commit, t.Uncommitted, err = c.git.snapshot(ctx, tip, c.opts.WorkDir); err != nil {
			return t, fmt.Errorf("snapshot the working tree: %w", err)
		}
	}
	err := c.checkOut(ctx, "head", &t)
	return t, err
}

func (c *checkout) checkOut(ctx context.Context, name string, t *Tree) error {
	path := filepath.Join(c.opts.WorkDir, name)
	if _, err := c.reg.Add(cleanup.Resource{Kind: cleanup.Worktree, Name: path, Repo: c.git.dir}); err != nil {
		return err
	}
	if _, err := c.git.run(ctx, "worktree", "add", "--quiet", "--detach", path, t.Commit); err != nil {
		return err
	}
	t.Dir = filepath.Join(path, filepath.FromSlash(c.prefix))
	if _, err := os.Stat(t.Dir); err != nil {
		return fmt.Errorf("%s (%.10s) has no directory %q", name, t.Commit, c.prefix)
	}
	return nil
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
	if err := out.Close(); err != nil {
		return err
	}
	// Git looks closer at files as new as the index. With a newer index it would
	// miss an edit from the same moment that keeps the size of the file.
	info, err := in.Stat()
	if err != nil {
		return err
	}
	return os.Chtimes(dst, info.ModTime(), info.ModTime())
}
