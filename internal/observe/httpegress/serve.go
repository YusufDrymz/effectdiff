package httpegress

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

const headerTimeout = 30 * time.Second

// ServeTarget serves the local address of one target: the service calls it with
// plain HTTP instead of the upstream. It returns when l or the proxy is closed.
func (p *Proxy) ServeTarget(l net.Listener, name string) error {
	t := p.byName(name)
	if t == nil {
		return fmt.Errorf("no target named %q", name)
	}
	return p.serve(l, p.server(func(w http.ResponseWriter, r *http.Request) {
		p.handle(w, r, route{target: t, local: true})
	}))
}

// ServeForward serves as the HTTP and HTTPS proxy of the service. It returns
// when l or the proxy is closed.
func (p *Proxy) ServeForward(l net.Listener) error {
	return p.serve(l, p.server(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodConnect:
			p.connect(w, r)
		case r.URL.Scheme == "http" || r.URL.Scheme == "https":
			u := *r.URL
			p.handle(w, r, route{target: p.match(&u), url: &u})
		default:
			http.Error(w, "effectdiff: this address is an HTTP proxy", http.StatusBadRequest)
		}
	}))
}

func (p *Proxy) byName(name string) *Target {
	for i := range p.Targets {
		if p.Targets[i].Name == name {
			return &p.Targets[i]
		}
	}
	return nil
}

// server makes a server whose handlers Close waits for.
func (p *Proxy) server(h http.HandlerFunc) *http.Server {
	return &http.Server{
		ReadHeaderTimeout: headerTimeout,
		ErrorLog:          log.New(errorWriter{p}, "", 0),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !p.enter() {
				panic(http.ErrAbortHandler)
			}
			defer p.wg.Done()
			h(w, r)
		}),
	}
}

// serve runs s until it is closed. Close closes it.
func (p *Proxy) serve(l net.Listener, s *http.Server) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.servers = append(p.servers, s)
	p.mu.Unlock()
	err := s.Serve(l)
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// errorWriter passes on what a server logs, such as a client that does not
// trust the certificate.
type errorWriter struct{ p *Proxy }

func (w errorWriter) Write(b []byte) (int, error) {
	w.p.report(errors.New(strings.TrimSpace(string(b))))
	return len(b), nil
}
