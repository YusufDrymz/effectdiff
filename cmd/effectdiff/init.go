package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/hint"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
	"github.com/YusufDrymz/effectdiff/internal/project"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

func runInit(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", i18n.T().Flags.Dir)
	force := fs.Bool("force", false, i18n.T().Flags.ForceConfig)
	fs.Usage = usageOf(fs, i18n.F(i18n.T().Usage.Flags, "command", "init"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(i18n.F(i18n.T().Init.Unexpected, "arg", fmt.Sprintf("%q", fs.Arg(0))))
	}
	p, err := project.Detect(*dir)
	if err != nil {
		return err
	}
	file := filepath.Join(p.Dir, config.DefaultFile)
	if _, err := os.Stat(file); err == nil && !*force {
		return errors.New(i18n.F(i18n.T().Init.Exists, "file", file))
	}
	m := i18n.T()
	texts := m.Init
	_, _ = fmt.Fprintln(stdout, i18n.F(texts.Found, "language", p.Language, "dir", p.Dir))
	for _, note := range p.Notes {
		_, _ = fmt.Fprintln(stdout, i18n.F(m.Common.Note, "text", note))
	}

	t := trial{project: p, out: stdout, stderr: stderr}
	best, err := t.search(ctx)
	if ctx.Err() != nil {
		return errors.New(i18n.T().Common.Interrupted)
	}
	if err != nil {
		// The draft is a better start than an empty file.
		draft := file + ".draft"
		if writeErr := os.WriteFile(draft, []byte(p.Render(t.last)), 0o644); writeErr != nil {
			return errors.Join(err, writeErr)
		}
		return fmt.Errorf("%s\n%w", i18n.F(texts.NoneWorks, "file", draft), err)
	}

	if err := os.WriteFile(file, []byte(p.Render(best.choice)), 0o644); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, i18n.F(texts.Wrote, "file", file))
	scenario := filepath.Join(p.Dir, project.ScenarioDir, "smoke.yaml")
	if _, err := os.Stat(scenario); err != nil {
		if err := os.MkdirAll(filepath.Dir(scenario), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(scenario, []byte(project.RenderScenario(best.routes)), 0o644); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, m.N(texts.WroteScenario, len(best.routes), "file", scenario))
	}
	next := "effectdiff run"
	if p.Dir != "." {
		next = "cd " + p.Dir + " && " + next
	}
	_, _ = fmt.Fprintf(stdout, "\n%s\n", i18n.F(texts.Next, "command", next))
	return nil
}

// trial starts the service with one guess after the other.
type trial struct {
	project     *project.Project
	out, stderr io.Writer
	last        project.Choice
	extra       []project.Var
}

// result is a guess with which the service came up.
type result struct {
	choice project.Choice
	routes []string
	// complete is false when the database seems to lack its tables.
	complete bool
}

const maxMissing = 8 // variables to fill in one after the other

func (t *trial) search(ctx context.Context) (*result, error) {
	setups := [][]config.Step{nil}
	if t.project.Postgres != nil {
		setups = t.project.Postgres.Setups
	}
	starts := t.project.Starts
	if len(starts) == 0 {
		starts = []string{""}
	}
	var (
		best   *result
		first  error
		stages = map[string]int{"build": 0, "setup": 1, "start": 2}
		stage  = -1
	)
	for _, setup := range setups {
		for _, start := range starts {
			r, at, err := t.fill(ctx, project.Choice{Start: start, Setup: setup})
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil {
				if r.complete {
					return r, nil
				}
				if best == nil || len(r.routes) > len(best.routes) {
					best = r
				}
				_, _ = fmt.Fprintln(t.out, "  "+i18n.T().Init.TablesMissing)
				break
			}
			_, _ = fmt.Fprintf(t.out, "  %s\n", firstLine(err))
			// The failure that got furthest says most.
			if stages[at] > stage {
				first, stage = err, stages[at]
			}
			if at == "build" {
				return nil, err // no other guess would change that
			}
			if at == "setup" {
				break
			}
		}
	}
	if best != nil {
		return best, nil
	}
	return nil, first
}

func firstLine(err error) string {
	line, _, _ := strings.Cut(err.Error(), "\n")
	return line
}

// fill tries a choice and adds variables the service asks for.
func (t *trial) fill(ctx context.Context, c project.Choice) (*result, string, error) {
	for range maxMissing {
		c.Extra, t.last = t.extra, c
		_, _ = fmt.Fprintln(t.out, i18n.F(i18n.T().Init.Trying, "choice", describeChoice(c)))
		r, stage, err := t.attempt(ctx, c)
		name := ""
		if err != nil {
			name = hint.MissingVariable(err.Error())
		}
		if name == "" || !t.placeholder(name) {
			return r, stage, err
		}
		_, _ = fmt.Fprintln(t.out, "  "+i18n.F(i18n.T().Init.NeedsVariable, "name", name))
	}
	return nil, "start", errors.New(i18n.T().Init.TooManyVariables)
}

// placeholder reports false when the variable already has a value.
func (t *trial) placeholder(name string) bool {
	v := project.Var{Name: name, Value: project.Placeholder(name), Comment: "placeholder"}
	if i := slices.IndexFunc(t.project.Env, func(v project.Var) bool { return v.Name == name }); i >= 0 {
		if t.project.Env[i].Value != "" {
			return false
		}
		t.project.Env[i] = v
		return true
	}
	if slices.ContainsFunc(t.extra, func(v project.Var) bool { return v.Name == name }) {
		return false
	}
	t.extra = append(slices.Clone(t.extra), v)
	return true
}

func describeChoice(c project.Choice) string {
	text := i18n.T().Init.It
	if c.Start != "" {
		text = c.Start
	}
	for i, s := range c.Setup {
		if i == 0 {
			text = i18n.F(i18n.T().Init.DatabaseFrom, "start", text, "step", s.Run+s.SQL)
		} else {
			text = i18n.F(i18n.T().Init.And, "list", text, "step", s.Run+s.SQL)
		}
	}
	return text
}

func (t *trial) attempt(ctx context.Context, choice project.Choice) (r *result, stage string, err error) {
	cfg, err := config.Parse(config.DefaultFile, []byte(t.project.Render(choice)))
	if err != nil {
		return nil, "", err
	}
	cfg.Service.ReadyTimeout = 30 * time.Second
	stage = "setup"
	err = withRun(func(reg *cleanup.Registry, runID, workDir string) error {
		tree, err := source.Head(ctx, reg, source.Options{Dir: t.project.Dir, WorkDir: workDir})
		if err != nil {
			stage = "build"
			return err
		}
		if err := pullImages(ctx, cfg, t.stderr); err != nil {
			return err
		}
		v := newVersion("head", tree, runID, cfg, workDir, t.stderr)
		defer v.close()
		var missingTables atomic.Bool
		v.onQuery = func(_ string, q pgwire.Query) {
			if q.Code == "42P01" {
				missingTables.Store(true)
			}
		}
		if err := startAll(ctx, reg, cfg, []*version{v}); err != nil {
			stage = v.stage
			return err
		}
		stage = "start"
		// Only now: tools that migrate look for their own table first and fail.
		missingTables.Store(false)
		pr := newProber(ctx, v.inst.URL)
		r = &result{choice: choice, complete: true}
		for _, path := range t.project.Ready {
			if pr.ok(path) {
				r.choice.Ready = path
				break
			}
		}
		r.routes = pr.routes(t.project.Routes, t.project.Prefixes)
		if len(r.routes) == 0 {
			r.routes = []string{"/"}
			if r.choice.Ready != "" {
				r.routes = []string{r.choice.Ready}
			}
		}
		for _, db := range v.databases {
			n, err := db.Tables(ctx)
			if err != nil {
				return err
			}
			r.complete = n > 0 || len(t.project.Postgres.Setups) == 1
		}
		r.complete = r.complete && !missingTables.Load()
		select {
		case <-v.inst.Done():
			return v.inst.Err()
		default:
			return nil
		}
	})
	return r, stage, err
}
