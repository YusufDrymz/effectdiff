package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/compare"
	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
)

// urlVariable tells the test command where the service is.
const urlVariable = "EFFECTDIFF_URL"

// testRun is the test command of the project, as an alternative to scenarios.
type testRun struct {
	line string
	dir  string // the tests of head are used for both versions
}

// commandLine quotes the arguments for the shell.
func commandLine(args []string) string {
	if stdruntime.GOOS == "windows" {
		return strings.Join(args, " ")
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

// drive runs the tests against v. failure is how they ended, nil if they passed.
func (t *testRun) drive(ctx context.Context, c *comparison, v *version, events *observe.Collector) (r driver.Result, failure, err error) {
	d := driver.Driver{URL: v.inst.URL, Collector: events, Quiet: c.cfg.Settle.Quiet, Limit: c.cfg.Settle.Limit}
	in, err := d.NewIngress(ctx)
	if err != nil {
		return r, nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return r, nil, err
	}
	srv := &http.Server{Handler: in, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()

	failure = runtime.Command{
		Title: "the test command", Line: t.line, Dir: t.dir, Log: filepath.Join(c.workDir, v.spec.Name+"-tests.log"),
		Env: []string{urlVariable + "=http://" + l.Addr().String()},
	}.Run(ctx, c.reg)
	if ctx.Err() != nil {
		return r, nil, ctx.Err()
	}
	r, err = in.Finish(ctx)
	return r, failure, err
}

// judgeTests adds what the exit codes of the test command say.
func (c *comparison) judgeTests(r *report, bases, heads []compare.Run) error {
	count := func(runs []compare.Run) (failed int, last error) {
		for i := range runs {
			if err := c.failures[runs[i].Started]; err != nil {
				failed, last = failed+1, err
			}
		}
		return failed, last
	}
	failedBase, baseErr := count(bases)
	failedHead, headErr := count(heads)
	if len(bases[0].Results[0].Steps) == 0 {
		return errors.New(i18n.F(i18n.T().Run.NoTestRequest, "variable", urlVariable) + detail(baseErr))
	}
	switch {
	case failedBase == len(bases) && failedHead == len(heads):
		r.Warnings = append(r.Warnings, "the test command fails with both versions: "+firstLine(baseErr))
	case failedBase == 0 && failedHead == len(heads):
		f := finding.Finding{
			Kind: finding.Tests, Severity: finding.Tests.Severity(), Scenario: "tests", Request: c.tests.line, Count: 1,
			Base: "passes", Head: c.exitStatus(headErr),
		}
		f.Sign(true)
		r.Findings = append([]finding.Finding{f}, r.Findings...)
	case failedBase > 0 || failedHead > 0:
		r.Warnings = append(r.Warnings, "the test command does not always end the same way: "+firstLine(errors.Join(baseErr, headErr)))
	}
	return nil
}

// exitStatus is what a report may say about a failed test command. What the
// command printed can hold secrets and only goes to the terminal or CI log.
func (c *comparison) exitStatus(err error) string {
	var failed *runtime.LogError
	if !errors.As(err, &failed) {
		return strings.TrimSpace(err.Error())
	}
	_, _ = fmt.Fprintln(c.stderr, strings.TrimSpace(failed.Error()))
	return failed.Msg
}

func detail(err error) string {
	if err == nil {
		return ""
	}
	return "\n" + err.Error()
}
