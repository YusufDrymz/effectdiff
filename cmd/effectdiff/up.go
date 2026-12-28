package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

func runUp(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff up", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, "config `file`")
	base := fs.String("base", "", "`ref` to compare against (default: the default branch)")
	head := fs.String("head", "", "`ref` with the change (default: the working tree, uncommitted changes included)")
	queries := fs.Bool("queries", false, "print every SQL statement and every call the services make")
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

func up(ctx context.Context, cfg *config.Config, opts source.Options, stdout *printer, stderr io.Writer) error {
	err := withRun(func(reg *cleanup.Registry, runID, workDir string) error {
		opts.WorkDir = workDir
		return compareUp(ctx, reg, cfg, runID, opts, stdout, stderr)
	})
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
	if err := pullImages(ctx, cfg, stderr); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stderr, "starting base and head...")

	shared, err := prepareOutgoing(cfg, stateOf(filepath.Join(opts.Dir, config.DefaultFile)), opts.WorkDir, false)
	if err != nil {
		return err
	}
	versions := []*version{
		newVersion("base", base, runID, cfg, opts.WorkDir, stderr),
		newVersion("head", head, runID, cfg, opts.WorkDir, stderr),
	}
	for _, v := range versions {
		v.outgoing = shared
		v.onCall = func(_ string, c observe.Call) { stdout.call(v.spec.Name, c) }
		v.onCommand = func(_ string, c observe.Command) { stdout.command(v.spec.Name, c) }
		v.onQuery = func(_ string, q pgwire.Query) { stdout.query(v.spec.Name, q) }
		// Runs before the registry stops the service, which must not matter: a
		// service that loses its database is stopped a moment later anyway.
		defer v.close()
	}
	if err := startAll(ctx, reg, cfg, versions); err != nil {
		return err
	}
	for i, tree := range []source.Tree{base, head} {
		stdout.printf("%s  %s  (%s)\n", versions[i].spec.Name, versions[i].inst.URL, describe(tree))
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
