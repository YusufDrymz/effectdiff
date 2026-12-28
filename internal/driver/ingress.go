package driver

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/record"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
)

// Ingress stands in front of the service while the tests of the project run. It
// lets one request through at a time, otherwise nobody could say which of them
// caused a statement.
type Ingress struct {
	driver *Driver
	proxy  *record.Proxy

	mu      sync.Mutex
	result  Result
	pending bool // the last request may still have work going on
}

// NewIngress returns a handler for the tests to talk to.
func (d *Driver) NewIngress(ctx context.Context) (*Ingress, error) {
	target, err := url.Parse(d.URL)
	if err != nil {
		return nil, err
	}
	if _, err := d.Collector.Settle(ctx, d.Quiet, d.Limit); err != nil {
		return nil, err
	}
	in := &Ingress{driver: d, proxy: record.NewProxy(target), result: Result{Scenario: &scenario.Scenario{Name: "tests"}}}
	in.proxy.MaxBody = MaxAnswer
	in.proxy.OnExchange = func(e record.Exchange) {
		s := &in.result.Steps[len(in.result.Steps)-1]
		s.Response = Response{Status: e.Status, Header: e.ResponseHeader, Body: e.ResponseBody, Duration: time.Since(s.Start), TooLarge: e.ResponseCut}
		if e.ResponseCut {
			s.Response.Body = nil
		}
	}
	return in, nil
}

func (in *Ingress) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.settle(r.Context()) != nil {
		return // the client gave up
	}
	address := r.URL.RequestURI()
	in.result.Scenario.Steps = append(in.result.Scenario.Steps, scenario.Step{Request: r.Method + " " + generalize(address)})
	in.result.Steps = append(in.result.Steps, Step{
		Request: r.Method + " " + address, index: in.driver.Collector.Begin(), Start: time.Now(),
	})
	in.pending = true
	in.proxy.ServeHTTP(w, r)
	in.driver.Collector.Responded()
}

func (in *Ingress) settle(ctx context.Context) error {
	if !in.pending {
		return nil
	}
	settled, err := in.driver.Collector.Settle(ctx, in.driver.Quiet, in.driver.Limit)
	if err != nil {
		return err
	}
	in.result.Steps[len(in.result.Steps)-1].Unsettled = !settled
	in.pending = false
	return nil
}

// Finish returns what the tests did, when they are done.
func (in *Ingress) Finish(ctx context.Context) (Result, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if err := in.settle(ctx); err != nil {
		return in.result, err
	}
	for i := range in.result.Steps {
		in.result.Steps[i].Events = in.driver.Collector.Events(in.result.Steps[i].index)
	}
	return in.result, nil
}

var idSegment = regexp.MustCompile(`^([0-9]+|[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}|[A-Za-z0-9_-]*[0-9][A-Za-z0-9_-]{15,})$`)

// generalize replaces ids in an address, they differ from run to run.
func generalize(address string) string {
	path, _, hasQuery := strings.Cut(address, "?")
	segments := strings.Split(path, "/")
	for i, s := range segments {
		if idSegment.MatchString(s) {
			segments[i] = "{id}"
		}
	}
	out := strings.Join(segments, "/")
	if hasQuery {
		out += "?…"
	}
	return out
}
