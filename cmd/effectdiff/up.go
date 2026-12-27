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
	"github.com/YusufDrymz/effectdiff/internal/runtime"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

func runUp(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff up", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, "config `file`")
	base := fs.String("base", "", "`ref` to compare against (default: the default branch)")
	head := fs.String("head", "", "`ref` with the change (default: the working tree, uncommitted changes included)")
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
	return up(ctx, cfg, source.Options{Dir: filepath.Dir(*file), Base: *base, Head: *head}, stdout, stderr)
}

func up(ctx context.Context, cfg *config.Config, opts source.Options, stdout, stderr io.Writer) (err error) {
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

func compareUp(ctx context.Context, reg *cleanup.Registry, cfg *config.Config, runID string, opts source.Options, stdout, stderr io.Writer) error {
	base, head, err := source.Prepare(ctx, reg, opts)
	if err != nil {
		return err
	}
	if base.Commit == head.Commit {
		_, _ = fmt.Fprintln(stderr, "note: base and head are the same commit")
	}
	_, _ = fmt.Fprintln(stderr, "starting base and head...")

	specs := []runtime.Spec{{Name: "base", Dir: base.Dir}, {Name: "head", Dir: head.Dir}}
	instances, err := startAll(ctx, reg, cfg, runID, opts.WorkDir, specs)
	if err != nil {
		return err
	}
	for i, tree := range []source.Tree{base, head} {
		note := ""
		if tree.Uncommitted {
			note = " + uncommitted changes"
		}
		_, _ = fmt.Fprintf(stdout, "%s  %s  (%.10s%s)\n", specs[i].Name, instances[i].URL, tree.Commit, note)
	}
	_, _ = fmt.Fprintln(stderr, "press Ctrl-C to stop")

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-instances[0].Done():
		return fmt.Errorf("base: %w", instances[0].Err())
	case <-instances[1].Done():
		return fmt.Errorf("head: %w", instances[1].Err())
	}
}

// startAll starts every version at the same time. The first failure stops the
// others and is the one that gets reported.
func startAll(ctx context.Context, reg *cleanup.Registry, cfg *config.Config, runID, logDir string, specs []runtime.Spec) ([]*runtime.Instance, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type result struct {
		index int
		inst  *runtime.Instance
		err   error
	}
	results := make(chan result)
	for i, spec := range specs {
		spec.RunID, spec.LogDir, spec.Service = runID, logDir, cfg.Service
		go func() {
			inst, err := runtime.Start(ctx, reg, spec)
			results <- result{i, inst, err}
		}()
	}
	instances := make([]*runtime.Instance, len(specs))
	var first error
	for range specs {
		r := <-results
		if r.err != nil && first == nil {
			first = fmt.Errorf("%s: %w", specs[r.index].Name, r.err)
			cancel()
		}
		instances[r.index] = r.inst
	}
	return instances, first
}
