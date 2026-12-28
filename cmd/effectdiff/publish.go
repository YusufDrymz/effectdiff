package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/YusufDrymz/effectdiff/internal/cireport"
	"github.com/YusufDrymz/effectdiff/internal/config"
)

func runReport(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, "config `file`")
	format := fs.String("format", "markdown", "markdown, junit or json")
	output := fs.String("output", "", "write to `file` instead of the terminal")
	key := fs.String("key", "", "`name` of the service, when a repository has several comments")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: effectdiff report [flags]\n\nWrites the result of the last run for CI: a pull request comment or a test report.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("report: unexpected argument %q", fs.Arg(0))
	}
	r, err := stateOf(*file).load()
	if err != nil {
		return err
	}
	data, err := r.publish(*format, *key)
	if err != nil {
		return fmt.Errorf("report: %w", err)
	}
	if *output != "" {
		return os.WriteFile(*output, data, 0o644)
	}
	_, err = stdout.Write(data)
	return err
}

func (r *report) publish(format, key string) ([]byte, error) {
	in := cireport.Result{
		Requests: r.Requests, Findings: r.Findings, Accepted: r.Accepted,
		Unused: r.Unused, Unstable: r.Unstable, Warnings: r.Warnings, Groups: r.Groups,
	}
	for _, s := range r.Steps {
		in.Steps = append(in.Steps, cireport.Step{Scenario: s.Scenario, Step: s.Step, Request: s.Request})
	}
	switch format {
	case "markdown":
		return cireport.Markdown(in, key)
	case "junit":
		return cireport.JUnit(in)
	case "json":
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		err := enc.Encode(r)
		return b.Bytes(), err
	}
	return nil, errors.New("--format is markdown, junit or json")
}
