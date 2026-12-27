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

// report is the result of a comparison.
type report struct {
	Base      string            `json:"base"`
	Head      string            `json:"head"`
	Scenarios int               `json:"scenarios"`
	Requests  int               `json:"requests"`
	Findings  []finding.Finding `json:"findings"`
	// Unstable differences did not show up in every run.
	Unstable []finding.Finding `json:"unstable"`
	Warnings []string          `json:"warnings"`
}

func runCompare(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	r, asJSON, err := compareVersions(ctx, args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("interrupted")
		}
		_, _ = fmt.Fprintln(stderr, "effectdiff:", err)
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
	return r, asJSON, err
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
	r := &report{Base: base.Commit, Head: describe(head), Scenarios: len(c.scenarios), Findings: []finding.Finding{}, Unstable: []finding.Finding{}, Warnings: []string{}}
	for _, result := range runs[0].Results {
		r.Requests += len(result.Steps)
		if result.Stopped != "" {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s stops at request %d already in base: %s", result.Scenario.Name, len(result.Steps), result.Stopped))
		}
	}
	found := compare.Compare(runs[0], runs[1], runs[2])
	if len(found) == 0 {
		return r, nil
	}
	_, _ = fmt.Fprintln(c.stderr, "confirming the differences...")
	// Two runs of base can agree by chance, so it runs once more as well.
	more, err := c.execute(ctx, c.version("head-2", head, h), c.version("base-3", base, first))
	if err != nil {
		return nil, err
	}
	sure, unstable := compare.Confirm(found, compare.Compare(runs[0], more[1], more[0]), compare.Compare(more[1], runs[1], runs[2]))
	if slices.ContainsFunc(sure, func(f finding.Finding) bool { return f.Doubtful && f.Severity != finding.Info }) {
		_, _ = fmt.Fprintln(c.stderr, "the scenarios involve chance, running them more often...")
		extra, err := c.execute(ctx, c.version("head-3", head, h), c.version("head-4", head, h), c.version("base-4", base, first), c.version("base-5", base, first))
		if err != nil {
			return nil, err
		}
		var dropped []finding.Finding
		sure, dropped = compare.Confirm(sure, compare.Compare(runs[0], extra[2], extra[0]), compare.Compare(extra[3], extra[2], extra[1]))
		unstable = append(unstable, dropped...)
	}
	r.Findings, r.Unstable = append(r.Findings, sure...), append(r.Unstable, unstable...)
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
			runs[i] = compare.Run{Started: v.seeded, Results: results}
			errs <- err
		}()
	}
	var err error
	for range versions {
		err = errors.Join(err, <-errs)
	}
	return runs, err
}

func (r *report) print(w io.Writer) error {
	var err error
	line := func(format string, args ...any) {
		if err == nil {
			_, err = fmt.Fprintf(w, format+"\n", args...)
		}
	}
	list := func(all []finding.Finding) {
		last := ""
		for _, f := range all {
			if at := fmt.Sprintf("%s, request %d: %s", f.Scenario, f.Step, f.Request); at != last {
				line("  %s", at)
				last = at
			}
			line("    %s", f.Text())
		}
		line("")
	}
	bySeverity := map[finding.Severity][]finding.Finding{}
	for _, f := range r.Findings {
		bySeverity[f.Severity] = append(bySeverity[f.Severity], f)
	}
	for _, s := range []finding.Severity{finding.Breaking, finding.Attention, finding.Info} {
		if len(bySeverity[s]) > 0 {
			line("%s", s)
			list(bySeverity[s])
		}
	}
	if len(r.Unstable) > 0 {
		line("unstable, not seen in every run")
		list(r.Unstable)
	}
	for _, warning := range r.Warnings {
		line("warning: %s", warning)
	}
	line("%d requests in %d scenarios: %d breaking, %d attention, %d info", r.Requests, r.Scenarios,
		len(bySeverity[finding.Breaking]), len(bySeverity[finding.Attention]), len(bySeverity[finding.Info]))
	return err
}
