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

func (c *checkup) ok(format string, args ...any) {
	_, _ = fmt.Fprintf(c.out, "%s  %s\n", c.st.paint("32", "ok  "), fmt.Sprintf(format, args...))
}

func (c *checkup) warn(advice, format string, args ...any) {
	_, _ = fmt.Fprintf(c.out, "%s  %s\n", c.st.paint("33", "warn"), fmt.Sprintf(format, args...))
	c.advise(advice)
}

func (c *checkup) fail(err error, format string, args ...any) {
	c.problems++
	_, _ = fmt.Fprintf(c.out, "%s  %s: %v\n", c.st.paint("1;31", "FAIL"), fmt.Sprintf(format, args...), err)
	c.advise(hint.For(err.Error()))
}

func (c *checkup) advise(advice string) {
	if advice != "" {
		_, _ = fmt.Fprintf(c.out, "      %s\n", advice)
	}
}

func runDoctor(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, "config `file`")
	base := fs.String("base", "", "`ref` you want to compare with (default: the default branch)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c := &checkup{out: stdout, st: styleFor(stdout)}
	c.examine(ctx, *file, *base, stderr)
	if ctx.Err() != nil {
		return errors.New("interrupted")
	}
	if c.problems > 0 {
		return fmt.Errorf("doctor found %d problems", c.problems)
	}
	return nil
}

// examine goes from cheap to expensive and stops where the next check could
// not work any more.
func (c *checkup) examine(ctx context.Context, file, base string, stderr io.Writer) {
	cfg, err := config.Load(file)
	if err != nil {
		c.fail(err, "config")
		return
	}
	c.ok("config")

	var scenarios []*scenario.Scenario
	if scenarios, err = loadScenarios(file, cfg, nil); err != nil {
		c.fail(err, "scenarios")
	} else {
		c.ok("scenarios: %d", len(scenarios))
	}

	if cfg.Service.Dockerfile != "" || len(cfg.Dependencies) > 0 {
		if _, err := docker.Run(ctx, "version", "--format", "{{.Server.Version}}"); err != nil {
			c.fail(err, "docker")
			return
		}
		c.ok("docker")
	}

	err = withRun(func(reg *cleanup.Registry, runID, workDir string) error {
		opts := source.Options{Dir: filepath.Dir(file), Base: base, WorkDir: workDir}
		from, tree, err := source.Prepare(ctx, reg, opts)
		if err != nil {
			c.fail(err, "git")
			return nil
		}
		c.ok("git: compares %s with %s", describe(from), describe(tree))
		if err := pullImages(ctx, cfg, stderr); err != nil {
			c.fail(err, "image")
			return nil
		}
		v := newVersion("head", tree, runID, cfg, workDir, stderr)
		if v.outgoing, err = prepareOutgoing(cfg, stateOf(file), workDir, false); err != nil {
			c.fail(err, "recordings")
			return nil
		}
		defer v.close()
		c.live(ctx, reg, cfg, v, scenarios)
		return nil
	})
	if err != nil {
		c.fail(err, "cleanup")
	}
}

func (c *checkup) live(ctx context.Context, reg *cleanup.Registry, cfg *config.Config, v *version, scenarios []*scenario.Scenario) {
	events := &observe.Collector{Busy: v.busy}
	var queries atomic.Int64
	v.onQuery = func(name string, q pgwire.Query) {
		queries.Add(1)
		events.AddQuery(name, q)
	}
	if err := startAll(ctx, reg, cfg, []*version{v}); err != nil {
		c.fail(err, "%s", v.stage)
		return
	}
	c.ok("build, setup and start")
	if cfg.Service.Ready == "" {
		c.warn(`Set it to a health check that also covers the database, otherwise early requests can fail by chance.`, `"ready" is not set`)
	}

	d := driver.Driver{URL: v.inst.URL, Collector: events, Quiet: cfg.Settle.Quiet, Limit: cfg.Settle.Limit}
	results, err := d.Run(ctx, scenarios)
	if err != nil {
		c.fail(err, "requests")
		return
	}
	requests, refused := 0, 0
	for _, r := range results {
		if r.Stopped != "" {
			c.fail(errors.New(r.Stopped), "%s stops at request %d", r.Scenario.Name, len(r.Steps))
		}
		for i, s := range r.Steps {
			requests++
			if s.Response.Status >= http.StatusInternalServerError {
				c.fail(errors.New(strings.TrimSpace(string(s.Response.Body[:min(len(s.Response.Body), 300)]))), "%s, request %d: %s answers %d", r.Scenario.Name, i+1, s.Request, s.Response.Status)
			}
			if s.Response.Status == http.StatusUnauthorized || s.Response.Status == http.StatusForbidden {
				refused++
			}
			if s.Unsettled {
				c.warn("Raise settle.limit if the service has long work to do, or look for a transaction that stays open.", "%s, request %d: still busy after %s", r.Scenario.Name, i+1, cfg.Settle.Limit)
			}
		}
	}
	if requests > 0 {
		c.ok("requests: %d sent", requests)
	}
	if refused > 0 && refused*2 >= requests {
		c.warn(`Log in with a first step and pass the token on with "save".`, "%d of %d requests are refused with 401 or 403", refused, requests)
	}
	if len(cfg.Dependencies) > 0 && queries.Load() == 0 {
		c.problems++
		_, _ = fmt.Fprintf(c.out, "%s  the service never used the database that was started for it\n", c.st.paint("1;31", "FAIL"))
		c.advise(`It probably connects to a fixed address. Pass {{ postgres.main.url }} in "env".`)
	}
}
