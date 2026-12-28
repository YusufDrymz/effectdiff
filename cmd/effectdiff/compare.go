package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/compare"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

func runCompare(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	o, err := parseRun(args, stderr)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return exitOK
	case err != nil:
		printError(stderr, err)
		return exitError
	case o.watch:
		return watchRun(ctx, o, stdout, stderr)
	}
	return o.once(ctx, nil, stdout, stderr)
}

// once compares one time and prints the result.
func (o runOptions) once(ctx context.Context, cache *baseCache, stdout, stderr io.Writer) int {
	r, st, err := o.compare(ctx, cache, stderr)
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New(i18n.T().Common.Interrupted)
		}
		printError(stderr, err)
		return exitError
	}
	if o.asJSON {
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
	if r.Incomplete {
		return exitError // CI must not take it for "no difference"
	}
	return exitOK
}

// runOptions is what "run" was asked for.
type runOptions struct {
	file, base, head string
	asJSON, watch    bool
	files, command   []string // scenario files, or the test command
}

func parseRun(args []string, stderr io.Writer) (o runOptions, err error) {
	fs := flag.NewFlagSet("effectdiff run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.file, "config", config.DefaultFile, i18n.T().Flags.Config)
	fs.StringVar(&o.base, "base", "", i18n.T().Flags.Base)
	fs.StringVar(&o.head, "head", "", i18n.T().Flags.Head)
	fs.BoolVar(&o.asJSON, "json", false, i18n.T().Flags.JSON)
	fs.BoolVar(&o.watch, "watch", false, i18n.T().Flags.Watch)
	fs.Usage = usageOf(fs, i18n.T().Usage.Run)
	args, o.command = splitCommand(args)
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	o.files = fs.Args()
	if o.command != nil && len(o.files) > 0 {
		return o, errors.New(i18n.T().Run.ScenariosOrCommand)
	}
	return o, nil
}

// compare runs both versions and saves the result. cache is nil when nothing
// carries over from an earlier comparison.
func (o runOptions) compare(ctx context.Context, cache *baseCache, stderr io.Writer) (r *report, st state, err error) {
	cfg, err := config.Load(o.file)
	if err != nil {
		return nil, st, err
	}
	var scenarios []*scenario.Scenario
	if o.command == nil {
		if scenarios, err = loadScenarios(o.file, cfg, o.files); err != nil {
			return nil, st, err
		}
	}
	err = withRun(func(reg *cleanup.Registry, runID, workDir string) error {
		c := comparison{reg: reg, runID: runID, workDir: workDir, cfg: cfg, scenarios: scenarios, stderr: stderr, failures: map[time.Time]error{}}
		if o.command != nil {
			c.tests = &testRun{line: commandLine(o.command)}
		} else if cache != nil && reusable(cfg) {
			c.cache, c.configFile = cache, o.file
		}
		defer c.close()
		if c.outgoing, err = prepareOutgoing(cfg, stateOf(o.file), workDir, false); err != nil {
			return err
		}
		opts := source.Options{Dir: filepath.Dir(o.file), Base: o.base, Head: o.head, WorkDir: workDir}
		if r, err = c.run(ctx, opts); err == nil && c.cache != nil && !c.overBudget {
			c.cache.keep(c.fresh)
		}
		return err
	})
	if err != nil {
		return nil, st, err
	}
	st = stateOf(o.file)
	accepted, err := finding.LoadAccepted(st.accepted())
	if err != nil {
		return nil, st, err
	}
	r.accept(accepted, len(o.files) == 0 && o.command == nil)
	return r, st, st.save(r)
}

// headName is what the result calls head. It is read by programs, so it stays
// English.
func headName(t source.Tree) string {
	if t.Uncommitted {
		return fmt.Sprintf("%.10s + uncommitted changes", t.Commit)
	}
	return fmt.Sprintf("%.10s", t.Commit)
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

	// With a cache the runs of base are taken from it, fresh are the new ones.
	cache      *baseCache
	configFile string
	fresh      map[string]compare.Run
	overBudget bool // a collector had to drop values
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
	_, _ = fmt.Fprintln(c.stderr, i18n.F(i18n.T().Run.Comparing, "base", describe(base), "head", describe(head)))
	c.openCache(base.Commit)

	// Each run has its own databases and creates its own test data. Two runs of
	// base on the same data would not show which of it is random.
	first := c.version("base", base, nil)
	h := c.version("head", head, nil)
	versions := []*version{first, c.version("base-2", base, first), h}
	// Requests are sent one by one. When there are many, the runs that confirm a
	// difference start right away instead of making everybody wait again.
	early := c.tests == nil && c.requests() > manyRequests
	if early {
		versions = append(versions, c.version("base-3", base, first), c.version("head-2", head, h))
	}
	runs, err := c.execute(ctx, versions...)
	if err != nil {
		return nil, err
	}
	r := &report{
		Lang: string(i18n.Chosen()), Base: base.Commit, Head: headName(head), Scenarios: len(c.scenarios),
		Findings: []finding.Finding{}, Accepted: []finding.Finding{}, Unused: []finding.Accepted{},
		Unstable: []finding.Finding{}, Warnings: []string{}, Steps: []compare.Step{},
	}
	for _, result := range runs[0].Results {
		r.Requests += len(result.Steps)
		if result.Stopped != "" {
			r.Incomplete = true
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s stops at request %d already in base: %s", result.Scenario.Name, len(result.Steps), result.Stopped))
		}
	}
	r.Warnings = append(r.Warnings, unanswered(runs[0])...)
	if c.tests == nil {
		r.Warnings = append(r.Warnings, compare.Unreliable(runs[0], runs[1])...)
	}
	bases, heads := []compare.Run{runs[0], runs[1]}, []compare.Run{runs[2]}
	if early {
		bases, heads = append(bases, runs[3]), append(heads, runs[4])
	}
	sure, unstable := c.decide(r, bases, heads)
	if c.tests != nil {
		if err := c.judgeTests(r, bases, heads); err != nil {
			return nil, err
		}
	}
	if len(sure) == 0 && len(r.Findings) == 0 {
		r.Unstable = append(r.Unstable, unstable...)
		c.lineUp(r, bases, heads)
		return r, nil
	}
	r.Findings = []finding.Finding{} // judged again with more runs
	if !early {
		_, _ = fmt.Fprintln(c.stderr, i18n.T().Run.Confirming)
		// Two runs of base can agree by chance, so it runs once more as well.
		more, err := c.execute(ctx, c.version("head-2", head, h), c.version("base-3", base, first))
		if err != nil {
			return nil, err
		}
		heads, bases = append(heads, more[0]), append(bases, more[1])
		sure, unstable = c.decide(r, bases, heads)
	}
	// More runs can only take findings away, so those that are unstable already do
	// not need any.
	if slices.ContainsFunc(sure, func(f finding.Finding) bool { return f.Doubtful && f.Severity != finding.Info }) {
		_, _ = fmt.Fprintln(c.stderr, i18n.T().Run.Chance)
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

// manyRequests take long enough that waiting for them twice is worse than the
// load of two more versions.
const manyRequests = 100

func (c *comparison) requests() (n int) {
	for _, s := range c.scenarios {
		n += len(s.Steps)
	}
	return n
}

// lineUp records what both versions did for every request.
func (c *comparison) lineUp(r *report, bases, heads []compare.Run) {
	if c.tests != nil {
		// The numbers of the requests in the findings count the common ones.
		runs, _ := compare.Common(append(slices.Clone(bases), heads...))
		bases, heads = runs[:len(bases)], runs[len(bases):]
	}
	r.Steps = compare.Steps(bases, heads, r.Findings)
	r.Warnings = append(r.Warnings, compare.Incomplete(bases, heads)...)
	if c.overBudget {
		r.Incomplete = true
		r.Warnings = append(r.Warnings, i18n.T().Run.OverBudget)
	}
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

// drive starts the versions and sends them the scenarios, all at once.
func (c *comparison) drive(ctx context.Context, versions ...*version) ([]compare.Run, error) {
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
			runs[i] = compare.Run{Started: v.seeded, Results: results, Stray: collectors[i].Events(observe.NoStep), Rows: v.knowsRows(), Dependencies: slices.Collect(maps.Keys(c.cfg.Dependencies))}
			failures[i] = failure
			errs <- err
		}()
	}
	var err error
	for range versions {
		err = errors.Join(err, <-errs)
	}
	for i := range runs {
		c.overBudget = c.overBudget || collectors[i].Incomplete()
		c.failures[runs[i].Started] = failures[i]
	}
	return runs, err
}
