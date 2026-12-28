package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/hint"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

// checkup prints one line per check.
type checkup struct {
	out      io.Writer
	st       style
	problems int
}

// labelWidth is the column the labels of all checks end at, at least 4.
func labelWidth() int {
	t := i18n.T().Doctor
	return max(4, i18n.Width(t.OK), i18n.Width(t.Warn), i18n.Width(t.Fail))
}

func (c *checkup) line(color, label, text string) {
	_, _ = fmt.Fprintf(c.out, "%s  %s\n", c.st.paint(color, i18n.Pad(label, labelWidth())), text)
}

func (c *checkup) ok(text string) { c.line("32", i18n.T().Doctor.OK, text) }

func (c *checkup) warn(advice, text string) {
	c.line("33", i18n.T().Doctor.Warn, text)
	c.advise(advice)
}

func (c *checkup) fail(err error, text string) {
	c.problems++
	c.line("1;31", i18n.T().Doctor.Fail, fmt.Sprintf("%s: %v", text, err))
	c.advise(hint.For(err.Error()))
}

func (c *checkup) advise(advice string) {
	if advice != "" {
		_, _ = fmt.Fprintf(c.out, "%s%s\n", strings.Repeat(" ", labelWidth()+2), advice)
	}
}

func runDoctor(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, i18n.T().Flags.Config)
	base := fs.String("base", "", i18n.T().Flags.DoctorBase)
	fs.Usage = usageOf(fs, i18n.F(i18n.T().Usage.Flags, "command", "doctor"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	c := &checkup{out: stdout, st: styleFor(stdout)}
	c.examine(ctx, *file, *base, stderr)
	if ctx.Err() != nil {
		return errors.New(i18n.T().Common.Interrupted)
	}
	if c.problems > 0 {
		return errors.New(i18n.T().N(i18n.T().Doctor.Problems, c.problems))
	}
	return nil
}

// examine goes from cheap to expensive and stops where the next check could
// not work any more.
func (c *checkup) examine(ctx context.Context, file, base string, stderr io.Writer) {
	m := i18n.T()
	t := m.Doctor
	cfg, err := config.Load(file)
	if err != nil {
		c.fail(err, t.Config)
		return
	}
	c.ok(t.Config)

	var scenarios []*scenario.Scenario
	if scenarios, err = loadScenarios(file, cfg, nil); err != nil {
		c.fail(err, t.Scenarios)
	} else {
		c.ok(i18n.F(t.ScenarioCount, "n", len(scenarios)))
	}

	if cfg.Service.Dockerfile != "" || len(cfg.Dependencies) > 0 || len(cfg.Compose.File) > 0 {
		if _, err := docker.Run(ctx, "version", "--format", "{{.Server.Version}}"); err != nil {
			c.fail(err, t.Docker)
			return
		}
		c.ok(t.Docker)
	}
	if !c.compose(ctx, filepath.Dir(file), cfg) {
		return
	}

	err = withRun(func(reg *cleanup.Registry, runID, workDir string) error {
		opts := source.Options{Dir: filepath.Dir(file), Base: base, WorkDir: workDir}
		from, tree, err := source.Prepare(ctx, reg, opts)
		if err != nil {
			c.fail(err, t.Git)
			return nil
		}
		c.ok(i18n.F(t.Compares, "base", describe(from), "head", describe(tree)))
		if err := pullImages(ctx, cfg, stderr); err != nil {
			c.fail(err, t.Image)
			return nil
		}
		v := newVersion("head", tree, runID, cfg, workDir, stderr)
		if v.outgoing, err = prepareOutgoing(cfg, stateOf(file), workDir, false); err != nil {
			c.fail(err, t.Recordings)
			return nil
		}
		defer v.close()
		c.live(ctx, reg, cfg, v, scenarios)
		return nil
	})
	if err != nil {
		c.fail(err, t.Cleanup)
	}
}

func (c *checkup) live(ctx context.Context, reg *cleanup.Registry, cfg *config.Config, v *version, scenarios []*scenario.Scenario) {
	m := i18n.T()
	t := m.Doctor
	events := &observe.Collector{Busy: v.busy}
	var queries atomic.Int64
	v.onQuery = func(name string, q pgwire.Query) {
		queries.Add(1)
		events.AddQuery(name, q)
	}
	if err := startAll(ctx, reg, cfg, []*version{v}); err != nil {
		c.fail(err, v.stage)
		return
	}
	c.ok(t.Started)
	if cfg.Service.Ready == "" {
		c.warn(t.ReadyAdvice, t.ReadyNotSet)
	}

	d := driver.Driver{URL: v.inst.URL, Collector: events, Quiet: cfg.Settle.Quiet, Limit: cfg.Settle.Limit}
	results, err := d.Run(ctx, scenarios)
	if err != nil {
		c.fail(err, t.Requests)
		return
	}
	requests, refused := 0, 0
	for _, r := range results {
		if r.Stopped != "" {
			c.fail(errors.New(r.Stopped), i18n.F(t.StopsAt, "scenario", r.Scenario.Name, "step", len(r.Steps)))
		}
		for i, s := range r.Steps {
			requests++
			if s.Response.Status >= http.StatusInternalServerError {
				c.fail(errors.New(strings.TrimSpace(string(s.Response.Body[:min(len(s.Response.Body), 300)]))), i18n.F(t.Answers, "scenario", r.Scenario.Name, "step", i+1, "request", s.Request, "status", s.Response.Status))
			}
			if s.Response.Status == http.StatusUnauthorized || s.Response.Status == http.StatusForbidden {
				refused++
			}
			if s.Unsettled {
				c.warn(t.BusyAdvice, i18n.F(t.StillBusy, "scenario", r.Scenario.Name, "step", i+1, "limit", cfg.Settle.Limit))
			}
		}
	}
	if requests > 0 {
		c.ok(m.N(t.Sent, requests))
	}
	if refused > 0 && refused*2 >= requests {
		c.warn(t.RefusedAdvice, m.N(t.Refused, requests, "refused", refused))
	}
	if len(cfg.Dependencies) > 0 && queries.Load() == 0 {
		c.problems++
		c.line("1;31", t.Fail, t.NoDatabase)
		c.advise(t.NoDatabaseAdvice)
	}
}
