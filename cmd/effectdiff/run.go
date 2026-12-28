package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

// withRun gives fn an empty directory and removes everything the run created
// when fn returns.
func withRun(fn func(reg *cleanup.Registry, runID, workDir string) error) (err error) {
	reg, err := cleanup.New()
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := reg.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("cleanup: %w", closeErr))
		}
	}()

	id := make([]byte, 6)
	_, _ = rand.Read(id) // never fails
	runID := hex.EncodeToString(id)
	// git reports resolved paths, and the temp directory is a symlink on macOS.
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return err
	}
	workDir := filepath.Join(tmp, "effectdiff-"+runID)
	if err := makeWorkDir(reg, workDir); err != nil {
		return err
	}
	return fn(reg, runID, workDir)
}

// makeWorkDir registers the directory before it exists, so nothing is left when
// effectdiff dies in between. One that cannot be made is not ours to remove.
func makeWorkDir(reg *cleanup.Registry, path string) error {
	id, err := reg.Add(cleanup.Resource{Kind: cleanup.Dir, Name: path})
	if err != nil {
		return err
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		reg.Drop(id)
		return err
	}
	return nil
}

func pullImages(ctx context.Context, cfg *config.Config, stderr io.Writer) error {
	for key, dep := range cfg.Dependencies {
		if !config.IsDatabase(key) || dep.Compose != "" { // the copy pulls its own
			continue
		}
		image := dep.ImageOf(key)
		if err := docker.Pull(ctx, image, func() { _, _ = fmt.Fprintln(stderr, i18n.F(i18n.T().Run.Pulling, "image", image)) }); err != nil {
			return err
		}
	}
	return nil
}

func describe(t source.Tree) string {
	if t.Uncommitted {
		return i18n.F(i18n.T().Run.Uncommitted, "commit", fmt.Sprintf("%.10s", t.Commit))
	}
	return fmt.Sprintf("%.10s", t.Commit)
}

// startAll starts every version at the same time. The first failure stops the
// others and is the one that gets reported.
func startAll(ctx context.Context, reg *cleanup.Registry, cfg *config.Config, versions []*version) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make(chan error)
	for _, v := range versions {
		go func() {
			err := v.start(ctx, reg, cfg)
			if err != nil {
				err = fmt.Errorf("%s: %w", v.spec.Name, err)
			}
			results <- err
		}()
	}
	var first error
	for range versions {
		if err := <-results; err != nil && first == nil {
			first = err
			cancel()
		}
	}
	return first
}
