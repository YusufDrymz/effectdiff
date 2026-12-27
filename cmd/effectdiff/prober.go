package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"time"
)

// prober finds out which paths of a running service exist.
type prober struct {
	ctx    context.Context
	client *http.Client
	base   string
	// fallback is the answer to a path that does not exist. Services with a web
	// interface often send their start page with status 200.
	fallback []byte
}

func newProber(ctx context.Context, base string) *prober {
	p := &prober{ctx: ctx, base: base, client: &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	p.fallback, _ = p.get("/effectdiff-no-such-page")
	return p
}

func (p *prober) get(path string) (body []byte, ok bool) {
	req, err := http.NewRequestWithContext(p.ctx, http.MethodGet, p.base+path, nil)
	if err != nil {
		return nil, false
	}
	res, err := p.client.Do(req)
	if err != nil {
		return nil, false
	}
	defer func() { _ = res.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil || res.StatusCode >= http.StatusMultipleChoices {
		return nil, false
	}
	return body, true
}

func (p *prober) ok(path string) bool {
	body, ok := p.get(path)
	return ok && (p.fallback == nil || !bytes.Equal(body, p.fallback))
}

// routes returns the paths that answer. The source does not say which group a
// route belongs to, so all combinations are tried, within limits.
func (p *prober) routes(routes, prefixes []string) (found []string) {
	const maxFound, maxRequests = 15, 5000
	requests := 0
	try := func(prefix string) bool {
		for _, r := range routes {
			if len(found) >= maxFound || requests >= maxRequests || p.ctx.Err() != nil {
				return false
			}
			requests++
			if p.ok(prefix + r) {
				found = append(found, prefix+r)
			}
		}
		return true
	}
	if !try("") {
		return found
	}
	for _, a := range prefixes {
		if !try(a) {
			return found
		}
	}
	for _, a := range prefixes {
		for _, b := range prefixes {
			if a != b && !try(a+b) {
				return found
			}
		}
	}
	return found
}
