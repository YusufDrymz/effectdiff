// Package driver sends the requests of the scenarios to one version.
package driver

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path/filepath"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
)

const requestTimeout = 30 * time.Second

// MaxAnswer bounds an answer, it is kept in memory and parsed as a whole.
const MaxAnswer = 64 << 20

// Driver runs scenarios one request at a time.
type Driver struct {
	URL       string
	Collector *observe.Collector
	Quiet     time.Duration
	Limit     time.Duration
}

// Result is what one scenario did.
type Result struct {
	Scenario *scenario.Scenario
	Steps    []Step
	// Stopped says why the remaining steps were not sent, empty if all were.
	Stopped string
}

// Step is a request that was sent.
type Step struct {
	Request  string // with the variables replaced
	Start    time.Time
	Response Response
	Events   []observe.Event
	// Unsettled means the service was still busy when the next request went out.
	Unsettled bool

	index int
}

// Response is the answer to a request.
type Response struct {
	Status   int
	Header   http.Header
	Body     []byte
	Duration time.Duration
	Err      error // no complete answer
	// TooLarge means the body was over MaxAnswer and is not kept.
	TooLarge bool
}

// Run sends every request of every scenario. An error means the run itself is
// broken. A service that misbehaves is a result.
func (d *Driver) Run(ctx context.Context, scenarios []*scenario.Scenario) ([]Result, error) {
	// What the service does on its own after starting belongs to no request.
	if _, err := d.Collector.Settle(ctx, d.Quiet, d.Limit); err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(scenarios))
	for _, s := range scenarios {
		r, err := d.scenario(ctx, s)
		if err != nil {
			return nil, err
		}
		results = append(results, r)
	}
	// The last request has no successor that would leave its late work some time.
	if _, err := d.Collector.Settle(ctx, 4*d.Quiet, d.Limit); err != nil {
		return nil, err
	}
	// Only now, a transaction can end after the next request was sent.
	for _, r := range results {
		for i := range r.Steps {
			r.Steps[i].Events = d.Collector.Events(r.Steps[i].index)
		}
	}
	return results, nil
}

func (d *Driver) scenario(ctx context.Context, s *scenario.Scenario) (Result, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return Result{}, err
	}
	transport := &http.Transport{DisableCompression: true} // no proxy, no surprises
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Jar: localJar{jar}, Transport: transport, Timeout: requestTimeout,
		// A redirect is an answer like any other.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	result := Result{Scenario: s}
	vars := s.Vars()
	for i := range s.Steps {
		req, err := newRequest(ctx, d.URL, filepath.Dir(s.File), &s.Steps[i], vars)
		if err != nil {
			return result, err
		}
		step := Step{Request: req.Method + " " + req.URL.RequestURI(), index: d.Collector.Begin(), Start: time.Now()}
		step.Response = send(client, req)
		d.Collector.Responded()
		settled, err := d.Collector.Settle(ctx, d.Quiet, d.Limit)
		if err != nil {
			return result, err
		}
		step.Unsettled = !settled
		result.Steps = append(result.Steps, step)

		if step.Response.Err != nil {
			result.Stopped = "no answer: " + step.Response.Err.Error()
			break
		}
		if err := s.Steps[i].Extract(step.Response.Header, step.Response.Body, vars); err != nil {
			result.Stopped = err.Error()
			if step.Response.TooLarge {
				result.Stopped += " (the answer is too large)"
			}
			break
		}
	}
	return result, nil
}

// localJar accepts cookies meant for production. The service runs on plain HTTP
// under another name, and browsers make the same exception for localhost.
type localJar struct{ http.CookieJar }

func (j localJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	for _, c := range cookies {
		c.Secure, c.Domain = false, ""
	}
	j.CookieJar.SetCookies(u, cookies)
}

func send(client *http.Client, req *http.Request) (r Response) {
	start := time.Now()
	defer func() { r.Duration = time.Since(start) }()
	res, err := client.Do(req)
	if err != nil {
		return Response{Err: err}
	}
	defer func() { _ = res.Body.Close() }()
	r = Response{Status: res.StatusCode, Header: res.Header}
	r.Body, r.Err = io.ReadAll(io.LimitReader(res.Body, MaxAnswer+1))
	if len(r.Body) > MaxAnswer {
		r.Body, r.TooLarge = nil, true
	}
	return r
}
