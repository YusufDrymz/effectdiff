package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

func runUp(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff up", flag.ContinueOnError)
	fs.SetOutput(stderr)
	t := i18n.T().Flags
	file := fs.String("config", config.DefaultFile, t.Config)
	base := fs.String("base", "", t.Base)
	head := fs.String("head", "", t.Head)
	queries := fs.Bool("queries", false, t.Queries)
	fs.Usage = usageOf(fs, i18n.F(i18n.T().Usage.Flags, "command", "up"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return unexpected("up", fs.Arg(0))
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
		_, _ = fmt.Fprintln(stderr, i18n.T().Run.Stopping)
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
		_, _ = fmt.Fprintln(stderr, i18n.F(i18n.T().Common.Note, "text", i18n.T().Run.SameCommit))
	}
	if err := pullImages(ctx, cfg, stderr); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stderr, i18n.T().Run.Starting)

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
	_, _ = fmt.Fprintln(stderr, i18n.T().Run.PressCtrlC)

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-versions[0].inst.Done():
		return fmt.Errorf("base: %w", versions[0].inst.Err())
	case <-versions[1].inst.Done():
		return fmt.Errorf("head: %w", versions[1].inst.Err())
	}
}
