package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/project"
	"github.com/YusufDrymz/effectdiff/internal/record"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

func runRecord(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff record", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, "config `file`")
	port := fs.Int("port", 0, "`port` to listen on, for a frontend that expects the service there (default: any)")
	ref := fs.String("ref", "", "`ref` to run (default: the working tree)")
	force := fs.Bool("force", false, "replace an existing scenario")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: effectdiff record [flags] [name]\n\nStarts the service with fresh test data. Use it at the printed address, then press\nCtrl-C, and what you did is a scenario.")
		fs.PrintDefaults()
	}
	names, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	name, err := oneName(names, "recorded")
	if err != nil {
		return err
	}
	cfg, err := config.Load(*file)
	if err != nil {
		return err
	}
	target, err := scenarioFile(*file, name, *force)
	if err != nil {
		return err
	}
	opts := source.Options{Dir: filepath.Dir(*file), Head: *ref}

	// Ctrl-C ends the recording, not the work that follows. A second one ends the
	// process, see main.
	var r *record.Recording
	work := context.WithoutCancel(ctx)
	err = withLive(ctx, cfg, opts, stderr, func(v *version, _ *observe.Collector) error {
		r, err = recordFrom(ctx, v, *port, name, stdout)
		return err
	})
	if err != nil {
		return err
	}
	if err := saveScenario(*file, target, r, stdout); err != nil {
		return err
	}

	_, _ = fmt.Fprintln(stdout, "checking that it can be repeated...")
	secrets, err := stateOf(*file).secrets()
	if err != nil {
		return err
	}
	s, err := scenario.Parse(target, r.Scenario, secrets)
	if err != nil {
		return err
	}
	return withLive(work, cfg, opts, stderr, func(v *version, events *observe.Collector) error {
		d := driver.Driver{URL: v.inst.URL, Collector: events, Quiet: cfg.Settle.Quiet, Limit: cfg.Settle.Limit}
		results, err := d.Run(work, []*scenario.Scenario{s})
		if err != nil {
			return err
		}
		return checkReplay(stdout, results[0], r.Statuses)
	})
}

func checkReplay(w io.Writer, result driver.Result, recorded []int) error {
	different := 0
	for i, s := range result.Steps {
		if s.Response.Status != recorded[i] {
			different++
			_, _ = fmt.Fprintf(w, "  request %d, %s: status %d, it was %d\n", i+1, result.Scenario.Steps[i].Request, s.Response.Status, recorded[i])
		}
	}
	if result.Stopped != "" {
		return fmt.Errorf("the scenario stops at request %d: %s", len(result.Steps), result.Stopped)
	}
	if different > 0 {
		return fmt.Errorf("%d of %d requests are answered differently when repeated, a value may have to be saved from an earlier response", different, len(recorded))
	}
	_, _ = fmt.Fprintf(w, "ok, all %d requests are answered as before\n", len(recorded))
	return nil
}

// withLive starts one version for fn. ctx only cancels the start.
func withLive(ctx context.Context, cfg *config.Config, opts source.Options, stderr io.Writer, fn func(*version, *observe.Collector) error) error {
	return withRun(func(reg *cleanup.Registry, runID, workDir string) error {
		opts.WorkDir = workDir
		tree, err := source.Head(ctx, reg, opts)
		if err != nil {
			return err
		}
		if err := pullImages(ctx, cfg, stderr); err != nil {
			return err
		}
		v := newVersion("head", tree, runID, cfg, workDir, stderr)
		if v.outgoing, err = prepareOutgoing(cfg, stateOf(filepath.Join(opts.Dir, config.DefaultFile)), workDir, false); err != nil {
			return err
		}
		defer v.close()
		events := &observe.Collector{Busy: v.busy}
		v.onQuery = events.AddQuery

		live, cancel := context.WithCancel(context.WithoutCancel(ctx))
		defer cancel()
		detach := context.AfterFunc(ctx, cancel)
		if err := startAll(live, reg, cfg, []*version{v}); err != nil {
			if ctx.Err() != nil {
				return errors.New("interrupted")
			}
			return err
		}
		detach()
		return fn(v, events)
	})
}

func recordFrom(ctx context.Context, v *version, port int, name string, stdout io.Writer) (*record.Recording, error) {
	target, err := url.Parse(v.inst.URL)
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return nil, err
	}
	out := &printer{w: stdout}
	p := record.NewProxy(target)
	p.OnExchange = func(e record.Exchange) { out.printf("  %s %s -> %d\n", e.Method, e.URL.Path, e.Status) }
	srv := &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()

	out.printf("recording, use the service at http://localhost:%d and press Ctrl-C when you are done\n", l.Addr().(*net.TCPAddr).Port)
	select {
	case <-ctx.Done():
	case <-v.inst.Done():
		return nil, v.inst.Err()
	}
	// Requests that are on their way still belong to the recording.
	wait, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(wait)
	return record.Convert(name, p.Exchanges())
}

func runImport(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, "config `file`")
	host := fs.String("host", "", "`host` whose requests to take from a HAR file (default: the one with most API calls)")
	force := fs.Bool("force", false, "replace an existing scenario")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: effectdiff import har|openapi <file> [name]\n\nA HAR file is what the network tab of a browser exports. From an OpenAPI file only\nGET operations are taken.")
		fs.PrintDefaults()
	}
	rest, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if len(rest) < 2 || rest[0] != "har" && rest[0] != "openapi" {
		return errors.New(`import: expected "har <file>" or "openapi <file>"`)
	}
	data, err := os.ReadFile(rest[1])
	if err != nil {
		return err
	}
	name, err := oneName(rest[2:], strings.TrimSuffix(filepath.Base(rest[1]), filepath.Ext(rest[1])))
	if err != nil {
		return err
	}
	target, err := scenarioFile(*file, name, *force)
	if err != nil {
		return err
	}
	var r *record.Recording
	if rest[0] == "har" {
		exchanges, chosen, err := record.ReadHAR(data, *host)
		if err != nil {
			return err
		}
		if r, err = record.Convert(name, exchanges); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "took the requests to %s\n", chosen)
	} else {
		text, count, skipped, err := record.FromOpenAPI(name, data)
		if err != nil {
			return err
		}
		r = &record.Recording{Scenario: text, Statuses: make([]int, count)}
		if len(skipped) > 0 {
			r.Notes = append(r.Notes, fmt.Sprintf("%d GET operations were left out, they need an example for a parameter: %s", len(skipped), strings.Join(skipped, ", ")))
		}
	}
	if err := saveScenario(*file, target, r, stdout); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "try it: effectdiff trace %s\n", target)
	return err
}

// parseMixed allows flags after the other arguments.
func parseMixed(fs *flag.FlagSet, args []string) (rest []string, err error) {
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func oneName(names []string, fallback string) (string, error) {
	switch len(names) {
	case 0:
		return fallback, nil
	case 1:
		return names[0], nil
	}
	return "", fmt.Errorf("one name is enough, quote it when it has spaces: %q", strings.Join(names, " "))
}

var notInFileName = regexp.MustCompile(`[^\p{L}\p{N}]+`)

func scenarioFile(configFile, name string, force bool) (string, error) {
	slug := strings.ToLower(strings.Trim(notInFileName.ReplaceAllString(name, "-"), "-"))
	if slug == "" {
		return "", fmt.Errorf("%q cannot be a file name", name)
	}
	path := filepath.Join(filepath.Dir(configFile), project.ScenarioDir, slug+".yaml")
	if _, err := os.Stat(path); err == nil && !force {
		return "", fmt.Errorf("%s exists already, choose another name or use --force", path)
	}
	return path, nil
}

func saveScenario(configFile, path string, r *record.Recording, stdout io.Writer) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, r.Scenario, 0o644); err != nil {
		return err
	}
	st := stateOf(configFile)
	if err := st.addSecrets(r.Secrets); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "wrote %s with %d requests\n", path, len(r.Statuses))
	if len(r.Secrets) > 0 {
		_, _ = fmt.Fprintf(stdout, "%d passwords or keys are not in it but in %s, which git ignores. In CI, set them as environment variables\n", len(r.Secrets), st.secretsFile())
	}
	for _, note := range r.Notes {
		_, _ = fmt.Fprintf(stdout, "note: %s\n", note)
	}
	return nil
}
