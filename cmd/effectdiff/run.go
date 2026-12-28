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

	id := make([]byte, 4)
	_, _ = rand.Read(id) // never fails
	runID := hex.EncodeToString(id)
	// git reports resolved paths, and the temp directory is a symlink on macOS.
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return err
	}
	workDir := filepath.Join(tmp, "effectdiff-"+runID)
	if _, err := reg.Add(cleanup.Resource{Kind: cleanup.Dir, Name: workDir}); err != nil {
		return err
	}
	if err := os.Mkdir(workDir, 0o700); err != nil {
		return err
	}
	return fn(reg, runID, workDir)
}

func pullImages(ctx context.Context, cfg *config.Config, stderr io.Writer) error {
	for key, dep := range cfg.Dependencies {
		if config.KindOf(key) != config.Postgres {
			continue
		}
		image := dep.PostgresImage()
		if err := docker.Pull(ctx, image, func() { _, _ = fmt.Fprintf(stderr, "pulling %s...\n", image) }); err != nil {
			return err
		}
	}
	return nil
}

func describe(t source.Tree) string {
	if t.Uncommitted {
		return fmt.Sprintf("%.10s + uncommitted changes", t.Commit)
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
