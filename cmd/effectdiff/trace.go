package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

func runTrace(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff trace", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, "config `file`")
	ref := fs.String("ref", "", "`ref` to run (default: the working tree, uncommitted changes included)")
	record := fs.Bool("record", false, "call the services with \"mode: recorded\" for real and keep their answers")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: effectdiff trace [flags] [scenario file...]\n\nWithout files it runs the scenarios of the config.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*file)
	if err != nil {
		return err
	}
	scenarios, err := loadScenarios(*file, cfg, fs.Args())
	if err != nil {
		return err
	}
	err = withRun(func(reg *cleanup.Registry, runID, workDir string) error {
		opts := source.Options{Dir: filepath.Dir(*file), Head: *ref, WorkDir: workDir}
		shared, err := prepareOutgoing(cfg, stateOf(*file), workDir, *record)
		if err != nil {
			return err
		}
		if err := trace(ctx, reg, cfg, runID, opts, scenarios, shared, stdout, stderr); err != nil || !*record {
			return err
		}
		if err := errors.Join(stateOf(*file).prepare(), shared.store.Save()); err != nil {
			return err
		}
		_, err = fmt.Fprintf(stderr, "recorded, look through %s and commit it\n", stateOf(*file).recordings())
		return err
	})
	if ctx.Err() != nil {
		return errors.New("interrupted")
	}
	return err
}

func loadScenarios(configFile string, cfg *config.Config, files []string) ([]*scenario.Scenario, error) {
	secrets, err := stateOf(configFile).secrets()
	if err != nil {
		return nil, err
	}
	if len(files) > 0 {
		return scenario.Load(".", files, secrets)
	}
	if len(cfg.Scenarios) == 0 {
		return nil, fmt.Errorf(`no scenarios, add "scenarios:" to %s or name a file`, configFile)
	}
	return scenario.Load(filepath.Dir(configFile), cfg.Scenarios, secrets)
}

func trace(ctx context.Context, reg *cleanup.Registry, cfg *config.Config, runID string, opts source.Options, scenarios []*scenario.Scenario, shared *outgoing, stdout, stderr io.Writer) error {
	tree, err := source.Head(ctx, reg, opts)
	if err != nil {
		return err
	}
	if err := pullImages(ctx, cfg, stderr); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stderr, "starting %s...\n", describe(tree))
	v := newVersion("head", tree, runID, cfg, opts.WorkDir, stderr)
	defer v.close()
	events := &observe.Collector{Busy: v.busy, Settled: v.readRows}
	v.outgoing = shared
	v.onQuery, v.onRows, v.onCall = events.AddQuery, events.AddRows, events.AddCall
	v.onCommand = events.AddCommand
	if err := startAll(ctx, reg, cfg, []*version{v}); err != nil {
		return err
	}

	d := driver.Driver{URL: v.inst.URL, Collector: events, Quiet: cfg.Settle.Quiet, Limit: cfg.Settle.Limit}
	results, err := d.Run(ctx, scenarios)
	if err != nil {
		return err
	}
	stopped := 0
	for _, r := range results {
		printResult(stdout, r)
		if r.Stopped != "" {
			stopped++
		}
	}
	if other := events.Events(observe.NoStep); len(other) > 0 {
		_, _ = fmt.Fprintln(stdout, "outside of any request")
		printEvents(stdout, other)
	}
	select {
	case <-v.inst.Done():
		return v.inst.Err()
	default:
	}
	if stopped > 0 {
		return fmt.Errorf("%d of %d scenarios did not run to the end", stopped, len(results))
	}
	return nil
}

func printResult(w io.Writer, r driver.Result) {
	_, _ = fmt.Fprintln(w, r.Scenario.Name)
	for i, s := range r.Steps {
		answer := fmt.Sprint(s.Response.Status)
		if s.Response.Err != nil {
			answer = "no answer"
		}
		_, _ = fmt.Fprintf(w, "  %d. %s -> %s (%s)\n", i+1, s.Request, answer, s.Response.Duration.Round(100*time.Microsecond))
		printEvents(w, s.Events)
		if s.Unsettled {
			_, _ = fmt.Fprintln(w, "       still busy when the next request was sent, raise settle.limit if that is expected")
		}
	}
	if r.Stopped != "" {
		_, _ = fmt.Fprintf(w, "  stopped: %s\n", r.Stopped)
		if last := r.Steps[len(r.Steps)-1].Response; last.Err == nil {
			body := []rune(strings.TrimSpace(string(last.Body)))
			_, _ = fmt.Fprintf(w, "  the response was: %s\n", string(body[:min(len(body), 500)]))
		}
	}
	_, _ = fmt.Fprintln(w)
}

// printEvents folds repeated statements into one line.
func printEvents(w io.Writer, events []observe.Event) {
	for i := 0; i < len(events); {
		line := eventText(events[i])
		n := 1
		for i+n < len(events) && eventText(events[i+n]) == line {
			n++
		}
		if n > 1 {
			line = fmt.Sprintf("%s  (%d times)", line, n)
		}
		_, _ = fmt.Fprintln(w, "       "+line)
		i += n
	}
}

func eventText(e observe.Event) string {
	var text string
	switch {
	case e.Row != nil:
		return "  wrote: " + e.Row.Op + " " + e.Row.Table
	case e.Command != nil:
		text = commandText(*e.Command)
	case e.Call != nil:
		text = callText(*e.Call)
	default:
		text = queryText(*e.Query)
	}
	if e.Late {
		text = "after the response: " + text
	}
	return text
}

func commandText(c observe.Command) string {
	return strings.TrimSpace(c.Name+" "+strings.Join(c.Keys, " ")) + "  -> " + cmp.Or(c.Err, c.Reply)
}

func callText(c observe.Call) string {
	result := fmt.Sprint(c.Status)
	switch {
	case c.Unrecorded:
		result = "not recorded"
	case c.Err != "":
		result = c.Err
	}
	return c.Method + " " + c.URL + "  -> " + result
}
