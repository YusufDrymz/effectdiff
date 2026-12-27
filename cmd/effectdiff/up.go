package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

func runUp(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff up", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, "config `file`")
	base := fs.String("base", "", "`ref` to compare against (default: the default branch)")
	head := fs.String("head", "", "`ref` with the change (default: the working tree, uncommitted changes included)")
	queries := fs.Bool("queries", false, "print every SQL statement the services run")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("up: unexpected argument %q", fs.Arg(0))
	}
	cfg, err := config.Load(*file)
	if err != nil {
		return err
	}
	out := &printer{w: stdout, queries: *queries}
	return up(ctx, cfg, source.Options{Dir: filepath.Dir(*file), Base: *base, Head: *head}, out, stderr)
}

func up(ctx context.Context, cfg *config.Config, opts source.Options, stdout *printer, stderr io.Writer) (err error) {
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
	opts.WorkDir = filepath.Join(tmp, "effectdiff-"+runID)
	if _, err := reg.Add(cleanup.Resource{Kind: cleanup.Dir, Name: opts.WorkDir}); err != nil {
		return err
	}
	if err := os.Mkdir(opts.WorkDir, 0o700); err != nil {
		return err
	}

	err = compareUp(ctx, reg, cfg, runID, opts, stdout, stderr)
	if ctx.Err() != nil {
		_, _ = fmt.Fprintln(stderr, "stopping")
		return nil
	}
	return err
}

func compareUp(ctx context.Context, reg *cleanup.Registry, cfg *config.Config, runID string, opts source.Options, stdout *printer, stderr io.Writer) error {
	base, head, err := source.Prepare(ctx, reg, opts)
	if err != nil {
		return err
	}
	if base.Commit == head.Commit {
		_, _ = fmt.Fprintln(stderr, "note: base and head are the same commit")
	}
	for _, dep := range cfg.Dependencies {
		image := dep.PostgresImage()
		if err := docker.Pull(ctx, image, func() { _, _ = fmt.Fprintf(stderr, "pulling %s...\n", image) }); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintln(stderr, "starting base and head...")

	versions := []*version{
		{spec: runtime.Spec{Name: "base", Dir: base.Dir}},
		{spec: runtime.Spec{Name: "head", Dir: head.Dir}},
	}
	for _, v := range versions {
		v.spec.RunID, v.spec.LogDir, v.spec.Service = runID, opts.WorkDir, cfg.Service
		v.onQuery = func(q pgwire.Query) { stdout.query(v.spec.Name, q) }
		v.onError = func(err error) { _, _ = fmt.Fprintf(stderr, "warning: %s: %v\n", v.spec.Name, err) }
		// Runs before the registry stops the service, which must not matter: a
		// service that loses its database is stopped a moment later anyway.
		defer v.close()
	}
	if err := startAll(ctx, reg, cfg, versions); err != nil {
		return err
	}
	for i, tree := range []source.Tree{base, head} {
		note := ""
		if tree.Uncommitted {
			note = " + uncommitted changes"
		}
		stdout.printf("%s  %s  (%.10s%s)\n", versions[i].spec.Name, versions[i].inst.URL, tree.Commit, note)
	}
	_, _ = fmt.Fprintln(stderr, "press Ctrl-C to stop")

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-versions[0].inst.Done():
		return fmt.Errorf("base: %w", versions[0].inst.Err())
	case <-versions[1].inst.Done():
		return fmt.Errorf("head: %w", versions[1].inst.Err())
	}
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
