package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/compare"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

func runCompare(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	r, asJSON, err := compareVersions(ctx, args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("interrupted")
		}
		printError(stderr, err)
		return exitError
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		err = enc.Encode(r)
	} else {
		err = r.print(stdout)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "effectdiff:", err)
		return exitError
	}
	for _, f := range r.Findings {
		if f.Severity != finding.Info {
			return exitDifferent
		}
	}
	return exitOK
}

func compareVersions(ctx context.Context, args []string, stderr io.Writer) (r *report, asJSON bool, err error) {
	fs := flag.NewFlagSet("effectdiff run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, "config `file`")
	base := fs.String("base", "", "`ref` to compare against (default: the default branch)")
	head := fs.String("head", "", "`ref` with the change (default: the working tree, uncommitted changes included)")
	fs.BoolVar(&asJSON, "json", false, "print the result as JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: effectdiff run [flags] [scenario file...]\n\nExit code 0: no difference that matters, 1: differences, 2: the comparison failed.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return nil, asJSON, err
	}
	cfg, err := config.Load(*file)
	if err != nil {
		return nil, asJSON, err
	}
	scenarios, err := loadScenarios(*file, cfg, fs.Args())
	if err != nil {
		return nil, asJSON, err
	}
	err = withRun(func(reg *cleanup.Registry, runID, workDir string) error {
		c := comparison{reg: reg, runID: runID, workDir: workDir, cfg: cfg, scenarios: scenarios, stderr: stderr}
		defer c.close()
		opts := source.Options{Dir: filepath.Dir(*file), Base: *base, Head: *head, WorkDir: workDir}
		r, err = c.run(ctx, opts)
		return err
	})
	if err != nil {
		return nil, asJSON, err
	}
	st := stateOf(*file)
	accepted, err := finding.LoadAccepted(st.accepted())
	if err != nil {
		return nil, asJSON, err
	}
	r.accept(accepted, fs.NArg() == 0)
	return r, asJSON, st.save(r)
}

// accept sorts out the intended differences and numbers the others.
func (r *report) accept(accepted []finding.Accepted, allScenarios bool) {
	open, intended, unused := finding.Accept(r.Findings, accepted)
	r.Findings, r.Accepted = append([]finding.Finding{}, open...), append(r.Accepted, intended...)
	if allScenarios {
		r.Unused = append(r.Unused, unused...)
	}
	for i := range r.Findings {
		r.Findings[i].ID = fmt.Sprintf("F%d", i+1)
	}
}

type comparison struct {
	reg            *cleanup.Registry
	runID, workDir string
	cfg            *config.Config
	scenarios      []*scenario.Scenario
	stderr         io.Writer
	versions       []*version
}

func (c *comparison) close() {
	for _, v := range c.versions {
		v.close()
	}
}

func (c *comparison) run(ctx context.Context, opts source.Options) (*report, error) {
	base, head, err := source.Prepare(ctx, c.reg, opts)
	if err != nil {
		return nil, err
	}
	if err := pullImages(ctx, c.cfg, c.stderr); err != nil {
		return nil, err
	}
	_, _ = fmt.Fprintf(c.stderr, "comparing %s with %s...\n", describe(base), describe(head))

	// Each run has its own databases and creates its own test data. Two runs of
	// base on the same data would not show which of it is random.
	first := c.version("base", base, nil)
	h := c.version("head", head, nil)
	runs, err := c.execute(ctx, first, c.version("base-2", base, first), h)
	if err != nil {
		return nil, err
	}
	r := &report{
		Base: base.Commit, Head: describe(head), Scenarios: len(c.scenarios),
		Findings: []finding.Finding{}, Accepted: []finding.Finding{}, Unused: []finding.Accepted{},
		Unstable: []finding.Finding{}, Warnings: []string{}, Evidence: []evidence{},
	}
	for _, result := range runs[0].Results {
		r.Requests += len(result.Steps)
		if result.Stopped != "" {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s stops at request %d already in base: %s", result.Scenario.Name, len(result.Steps), result.Stopped))
		}
	}
	r.Warnings = append(r.Warnings, compare.Unreliable(runs[0], runs[1])...)
	bases, heads := []compare.Run{runs[0], runs[1]}, []compare.Run{runs[2]}
	sure, _ := compare.Decide(bases, heads)
	if len(sure) == 0 {
		return r, nil
	}
	_, _ = fmt.Fprintln(c.stderr, "confirming the differences...")
	// Two runs of base can agree by chance, so it runs once more as well.
	more, err := c.execute(ctx, c.version("head-2", head, h), c.version("base-3", base, first))
	if err != nil {
		return nil, err
	}
	heads, bases = append(heads, more[0]), append(bases, more[1])
	sure, unstable := compare.Decide(bases, heads)
	if slices.ContainsFunc(append(slices.Clone(sure), unstable...), func(f finding.Finding) bool { return f.Doubtful && f.Severity != finding.Info }) {
		_, _ = fmt.Fprintln(c.stderr, "the scenarios involve chance, running them more often...")
		more, err := c.execute(ctx, c.version("head-3", head, h), c.version("head-4", head, h), c.version("base-4", base, first), c.version("base-5", base, first))
		if err != nil {
			return nil, err
		}
		heads, bases = append(heads, more[0], more[1]), append(bases, more[2], more[3])
		sure, unstable = compare.Decide(bases, heads)
	}
	r.Findings, r.Unstable = append(r.Findings, sure...), append(r.Unstable, unstable...)
	for _, f := range r.Findings {
		if !slices.ContainsFunc(r.Evidence, func(e evidence) bool { return e.Scenario == f.Scenario && e.Step == f.Step }) {
			r.Evidence = append(r.Evidence, evidence{f.Scenario, f.Step, compare.Timeline(runs[0], f.Scenario, f.Step), compare.Timeline(runs[2], f.Scenario, f.Step)})
		}
	}
	return r, nil
}

func (c *comparison) version(name string, tree source.Tree, like *version) *version {
	v := newVersion(name, tree, c.runID, c.cfg, c.workDir, c.stderr)
	if v.like = like; like != nil {
		v.spec.Image = like.spec.Name
	}
	c.versions = append(c.versions, v)
	return v
}

// execute starts the versions and sends them the scenarios, all at once.
func (c *comparison) execute(ctx context.Context, versions ...*version) ([]compare.Run, error) {
	collectors := make([]*observe.Collector, len(versions))
	for i, v := range versions {
		collectors[i] = &observe.Collector{Busy: v.busy}
		v.onQuery = collectors[i].AddQuery
	}
	if err := startAll(ctx, c.reg, c.cfg, versions); err != nil {
		return nil, err
	}
	runs, errs := make([]compare.Run, len(versions)), make(chan error)
	for i, v := range versions {
		go func() {
			d := driver.Driver{URL: v.inst.URL, Collector: collectors[i], Quiet: c.cfg.Settle.Quiet, Limit: c.cfg.Settle.Limit}
			results, err := d.Run(ctx, c.scenarios)
			runs[i] = compare.Run{Started: v.seeded, Results: results, Stray: collectors[i].Events(observe.NoStep)}
			errs <- err
		}()
	}
	var err error
	for range versions {
		err = errors.Join(err, <-errs)
	}
	return runs, err
}
