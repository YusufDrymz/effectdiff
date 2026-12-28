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
	"strings"
	"time"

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
	r, st, asJSON, err := compareVersions(ctx, args, stderr)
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
		err = r.print(stdout, st.page())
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

func compareVersions(ctx context.Context, args []string, stderr io.Writer) (r *report, st state, asJSON bool, err error) {
	fs := flag.NewFlagSet("effectdiff run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, "config `file`")
	base := fs.String("base", "", "`ref` to compare against (default: the default branch)")
	head := fs.String("head", "", "`ref` with the change (default: the working tree, uncommitted changes included)")
	fs.BoolVar(&asJSON, "json", false, "print the result as JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: effectdiff run [flags] [scenario file...]\n       effectdiff run [flags] -- <test command>\n\nA test command finds the service at $"+urlVariable+".\n\nExit code 0: no difference that matters, 1: differences, 2: the comparison failed.")
		fs.PrintDefaults()
	}
	args, command := splitCommand(args)
	if err := fs.Parse(args); err != nil {
		return nil, st, asJSON, err
	}
	if command != nil && fs.NArg() > 0 {
		return nil, st, asJSON, errors.New("run: use either scenario files or a test command")
	}
	cfg, err := config.Load(*file)
	if err != nil {
		return nil, st, asJSON, err
	}
	var scenarios []*scenario.Scenario
	if command == nil {
		if scenarios, err = loadScenarios(*file, cfg, fs.Args()); err != nil {
			return nil, st, asJSON, err
		}
	}
	err = withRun(func(reg *cleanup.Registry, runID, workDir string) error {
		c := comparison{reg: reg, runID: runID, workDir: workDir, cfg: cfg, scenarios: scenarios, stderr: stderr, failures: map[time.Time]error{}}
		if command != nil {
			c.tests = &testRun{line: commandLine(command)}
		}
		defer c.close()
		if c.outgoing, err = prepareOutgoing(cfg, stateOf(*file), workDir, false); err != nil {
			return err
		}
		opts := source.Options{Dir: filepath.Dir(*file), Base: *base, Head: *head, WorkDir: workDir}
		r, err = c.run(ctx, opts)
		return err
	})
	if err != nil {
		return nil, st, asJSON, err
	}
	st = stateOf(*file)
	accepted, err := finding.LoadAccepted(st.accepted())
	if err != nil {
		return nil, st, asJSON, err
	}
	r.accept(accepted, fs.NArg() == 0 && command == nil)
	return r, st, asJSON, st.save(r)
}

// splitCommand separates what follows "--".
func splitCommand(args []string) (own, command []string) {
	i := slices.Index(args, "--")
	if i < 0 || i == len(args)-1 {
		return args, nil
	}
	return args[:i], args[i+1:]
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
	r.Groups = finding.GroupAll(r.Findings)
}

type comparison struct {
	reg            *cleanup.Registry
	runID, workDir string
	cfg            *config.Config
	scenarios      []*scenario.Scenario
	stderr         io.Writer
	versions       []*version
	outgoing       *outgoing
	tests          *testRun // instead of scenarios
	// failures of the test command, by the start of the run.
	failures map[time.Time]error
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
	if c.tests != nil {
		c.tests.dir = head.Dir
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
		Unstable: []finding.Finding{}, Warnings: []string{}, Steps: []compare.Step{},
	}
	for _, result := range runs[0].Results {
		r.Requests += len(result.Steps)
		if result.Stopped != "" {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s stops at request %d already in base: %s", result.Scenario.Name, len(result.Steps), result.Stopped))
		}
	}
	r.Warnings = append(r.Warnings, unanswered(runs[0])...)
	if c.tests == nil {
		r.Warnings = append(r.Warnings, compare.Unreliable(runs[0], runs[1])...)
	}
	bases, heads := []compare.Run{runs[0], runs[1]}, []compare.Run{runs[2]}
	sure, _ := c.decide(r, bases, heads)
	if c.tests != nil {
		if err := c.judgeTests(r, bases, heads); err != nil {
			return nil, err
		}
	}
	if len(sure) == 0 && len(r.Findings) == 0 {
		c.lineUp(r, bases, heads)
		return r, nil
	}
	r.Findings = []finding.Finding{} // judged again with more runs
	_, _ = fmt.Fprintln(c.stderr, "confirming the differences...")
	// Two runs of base can agree by chance, so it runs once more as well.
	more, err := c.execute(ctx, c.version("head-2", head, h), c.version("base-3", base, first))
	if err != nil {
		return nil, err
	}
	heads, bases = append(heads, more[0]), append(bases, more[1])
	sure, unstable := c.decide(r, bases, heads)
	if slices.ContainsFunc(append(slices.Clone(sure), unstable...), func(f finding.Finding) bool { return f.Doubtful && f.Severity != finding.Info }) {
		_, _ = fmt.Fprintln(c.stderr, "the scenarios involve chance, running them more often...")
		more, err := c.execute(ctx, c.version("head-3", head, h), c.version("head-4", head, h), c.version("base-4", base, first), c.version("base-5", base, first))
		if err != nil {
			return nil, err
		}
		heads, bases = append(heads, more[0], more[1]), append(bases, more[2], more[3])
		sure, unstable = c.decide(r, bases, heads)
	}
	r.Findings, r.Unstable = append(r.Findings, sure...), append(r.Unstable, unstable...)
	if c.tests != nil {
		if err := c.judgeTests(r, bases, heads); err != nil {
			return nil, err
		}
	}
	c.lineUp(r, bases, heads)
	return r, nil
}

// lineUp records what both versions did for every request.
func (c *comparison) lineUp(r *report, bases, heads []compare.Run) {
	if c.tests != nil {
		// The numbers of the requests in the findings count the common ones.
		runs, _ := compare.Common(append(slices.Clone(bases), heads...))
		bases, heads = runs[:len(bases)], runs[len(bases):]
	}
	r.Steps = compare.Steps(bases, heads, r.Findings)
}

func (c *comparison) decide(r *report, bases, heads []compare.Run) (sure, unstable []finding.Finding) {
	if c.tests == nil {
		return compare.Decide(bases, heads)
	}
	runs, dropped := compare.Common(append(slices.Clone(bases), heads...))
	r.Requests = len(runs[0].Results[0].Steps)
	r.Warnings = slices.DeleteFunc(r.Warnings, func(w string) bool { return strings.HasPrefix(w, notCompared) })
	if dropped > 0 {
		r.Warnings = append(r.Warnings, fmt.Sprintf("%s%d requests, the tests did not send them in every run", notCompared, dropped))
	}
	return compare.Decide(runs[:len(bases)], runs[len(bases):])
}

const notCompared = "not compared: "

func (c *comparison) version(name string, tree source.Tree, like *version) *version {
	v := newVersion(name, tree, c.runID, c.cfg, c.workDir, c.stderr)
	if v.like = like; like != nil {
		v.spec.Image = like.spec.Name
	}
	v.outgoing = c.outgoing
	c.versions = append(c.versions, v)
	return v
}

// execute starts the versions and sends them the scenarios, all at once.
func (c *comparison) execute(ctx context.Context, versions ...*version) ([]compare.Run, error) {
	collectors := make([]*observe.Collector, len(versions))
	for i, v := range versions {
		collectors[i] = &observe.Collector{Busy: v.busy, Settled: v.readRows}
		v.onQuery, v.onRows, v.onCall = collectors[i].AddQuery, collectors[i].AddRows, collectors[i].AddCall
		v.onCommand = collectors[i].AddCommand
	}
	if err := startAll(ctx, c.reg, c.cfg, versions); err != nil {
		return nil, err
	}
	runs, failures, errs := make([]compare.Run, len(versions)), make([]error, len(versions)), make(chan error)
	for i, v := range versions {
		go func() {
			var (
				results []driver.Result
				failure error
				err     error
			)
			if c.tests != nil {
				var one driver.Result
				one, failure, err = c.tests.drive(ctx, c, v, collectors[i])
				results = []driver.Result{one}
			} else {
				d := driver.Driver{URL: v.inst.URL, Collector: collectors[i], Quiet: c.cfg.Settle.Quiet, Limit: c.cfg.Settle.Limit}
				results, err = d.Run(ctx, c.scenarios)
			}
			runs[i] = compare.Run{Started: v.seeded, Results: results, Stray: collectors[i].Events(observe.NoStep), Rows: v.knowsRows()}
			failures[i] = failure
			errs <- err
		}()
	}
	var err error
	for range versions {
		err = errors.Join(err, <-errs)
	}
	for i := range runs {
		c.failures[runs[i].Started] = failures[i]
	}
	return runs, err
}
