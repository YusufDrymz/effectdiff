package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

const (
	pollEvery = 300 * time.Millisecond
	// Editors save in several steps and tools change many files in a row.
	debounce = 200 * time.Millisecond
)

// watchRun compares after every change until it is interrupted. It ends with
// the exit code of the last comparison.
func watchRun(ctx context.Context, o runOptions, stdout, stderr io.Writer) int {
	seen, err := snapshot(ctx, o)
	if err != nil {
		printError(stderr, fmt.Errorf("watch: %w", err))
		return exitError
	}
	cache, code := &baseCache{}, exitOK
	for {
		// A failure, a build error for example, is not the end of watching.
		c := o.once(ctx, cache, stdout, stderr)
		if ctx.Err() != nil {
			return code
		}
		code = c
		_, _ = fmt.Fprintln(stderr, i18n.T().Run.Waiting)
		// Compared with what was there before the run: a change during it counts.
		if seen, err = waitForChange(ctx, o, seen); err != nil {
			if ctx.Err() != nil {
				return code
			}
			printError(stderr, fmt.Errorf("watch: %w", err))
			return exitError
		}
	}
}

// waitForChange returns the new state once it differs from seen and has been
// quiet for a moment.
func waitForChange(ctx context.Context, o runOptions, seen string) (string, error) {
	now, wait := seen, pollEvery
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
		next, err := snapshot(ctx, o)
		if err != nil {
			return "", err
		}
		if next != seen && next == now {
			return next, nil
		}
		if now, wait = next, pollEvery; next != seen {
			wait = debounce
		}
	}
}

// snapshot sums up what a comparison depends on: the commits of the refs and
// every file of the checkout that git does not ignore, with the recordings.
func snapshot(ctx context.Context, o runOptions) (string, error) {
	dir := filepath.Dir(o.file)
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(exit.Stderr)))
		}
		return string(out), err
	}
	root, err := git("rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	root = strings.TrimSpace(root)
	sum := sha256.New()
	// Without the default branch there is nothing more to see in the refs.
	for _, ref := range []string{"HEAD", o.base, o.head, "origin/HEAD", "origin/main", "main", "origin/master", "master"} {
		if ref != "" {
			commit, _ := git("rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
			_, _ = fmt.Fprintln(sum, ref, commit)
		}
	}
	list, err := git("-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return "", err
	}
	add := func(path string) {
		if info, err := os.Lstat(path); err == nil {
			_, _ = fmt.Fprintln(sum, path, info.Size(), info.Mode(), info.ModTime().UnixNano())
		} else {
			_, _ = fmt.Fprintln(sum, path, "gone")
		}
	}
	for _, name := range strings.Split(list, "\x00") {
		// The state directory changes with every run and accept.
		if name != "" && !strings.Contains("/"+name, "/.effectdiff/") {
			add(filepath.Join(root, filepath.FromSlash(name)))
		}
	}
	err = filepath.WalkDir(stateOf(o.file).recordings(), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			add(path)
		}
		return nil
	})
	add(o.file)
	return fmt.Sprintf("%x", sum.Sum(nil)), err
}
