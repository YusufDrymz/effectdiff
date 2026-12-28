package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/compare"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/httpegress"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
)

// trustDir is where a container finds the certificates.
const trustDir = "/effectdiff-trust"

const (
	bundleFile     = "ca.pem"
	truststoreFile = "ca.jks"
)

// outgoing is what the versions share to answer calls to other services. It is
// nil when the config names none, the service then runs as it always does.
type outgoing struct {
	targets []httpegress.Target
	store   *httpegress.Store
	ca      *httpegress.CA
	trust   string // directory with the certificates
	record  bool
}

func prepareOutgoing(cfg *config.Config, st state, workDir string, record bool) (*outgoing, error) {
	o := &outgoing{trust: filepath.Join(workDir, "trust"), record: record}
	for _, key := range slices.Sorted(maps.Keys(cfg.Dependencies)) {
		if config.KindOf(key) != config.HTTP {
			continue
		}
		t, err := target(key, cfg.Dependencies[key])
		if err != nil {
			return nil, err
		}
		o.targets = append(o.targets, t)
	}
	if len(o.targets) == 0 {
		if record {
			return nil, errors.New(i18n.T().Trace.NothingToRecord)
		}
		return nil, nil
	}
	var err error
	if o.store, err = httpegress.Open(st.recordings()); err != nil {
		return nil, err
	}
	if o.ca, err = httpegress.NewCA(); err != nil {
		return nil, err
	}
	if err := os.Mkdir(o.trust, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	return o, errors.Join(o.ca.WriteBundle(filepath.Join(o.trust, bundleFile)), o.ca.WriteTruststore(filepath.Join(o.trust, truststoreFile)))
}

func target(key string, dep config.Dependency) (httpegress.Target, error) {
	t := httpegress.Target{Name: strings.TrimPrefix(key, config.HTTP+"."), Mode: httpegress.Mode(dep.Mode)}
	// Stubs work without an address, the calls then carry the name.
	u, err := url.Parse(cmp.Or(dep.Upstream, "http://"+t.Name))
	if err != nil {
		return t, fmt.Errorf("%s: %w", key, err)
	}
	t.Upstream = u
	for _, s := range dep.Stubs {
		method, pattern, _ := strings.Cut(s.Request, " ")
		stub := httpegress.Stub{Method: method, Path: pattern, Status: s.Status, Header: maps.Clone(s.Headers)}
		switch body := s.Body.(type) {
		case nil:
		case string:
			stub.Body = []byte(body)
		default:
			data, err := json.Marshal(body)
			if err != nil {
				return t, fmt.Errorf("%s: the body of %q: %w", key, s.Request, err)
			}
			stub.Body = data
			if stub.Header == nil {
				stub.Header = map[string]string{}
			}
			if stub.Header["Content-Type"] == "" {
				stub.Header["Content-Type"] = "application/json"
			}
		}
		t.Stubs = append(t.Stubs, stub)
	}
	return t, nil
}

// answerCalls puts proxies between the service and the services it calls. It
// returns the addresses of those for the config.
func (v *version) answerCalls(ctx context.Context) (map[string]string, error) {
	o := v.outgoing
	if o == nil {
		return nil, nil
	}
	p := &httpegress.Proxy{
		Targets: o.targets, Store: o.store, CA: o.ca, Record: o.record, OnError: v.onError,
		OnCall: func(name string, c httpegress.Call) {
			if name != "" {
				name = config.HTTP + "." + name
			}
			v.onCall(name, observe.Call{
				Start: c.Start, End: c.Start.Add(c.Duration), Method: c.Method, URL: c.URL, Header: c.Header,
				Body: c.Body, Status: c.Status, Err: c.Err, Unrecorded: c.Unrecorded, Truncated: c.Truncated,
			})
		},
	}
	v.calls = p
	v.closers = append(v.closers, func() { p.Close() })

	serve := func(run func(net.Listener) error) (string, error) {
		l, addr, err := v.listen(ctx)
		if err != nil {
			return "", err
		}
		v.closers = append(v.closers, func() { _ = l.Close() })
		go func() {
			if err := run(l); err != nil && !errors.Is(err, net.ErrClosed) {
				v.onError(err)
			}
		}()
		return addr, nil
	}
	vars := map[string]string{}
	for _, t := range o.targets {
		addr, err := serve(func(l net.Listener) error { return p.ServeTarget(l, t.Name) })
		if err != nil {
			return nil, err
		}
		host, port, _ := net.SplitHostPort(addr)
		k := config.HTTP + "." + t.Name + "."
		vars[k+"url"], vars[k+"host"], vars[k+"port"] = "http://"+addr, host, port
	}
	forward, err := serve(p.ServeForward)
	if err != nil {
		return nil, err
	}
	dir, join := o.trust, filepath.Join
	if v.inContainer() {
		dir, join = trustDir, path.Join
		v.spec.Mounts = []runtime.Mount{{From: o.trust, To: trustDir}}
	}
	v.spec.Extra = httpegress.Env(join(dir, bundleFile), join(dir, truststoreFile), "http://"+forward, docker.HostName)
	return vars, nil
}

func (v *version) inContainer() bool { return v.spec.Service.Dockerfile != "" }

// listen returns a listener the service can reach, and its address for it.
func (v *version) listen(ctx context.Context) (l net.Listener, addr string, err error) {
	if !v.inContainer() {
		if l, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return nil, "", err
		}
		return l, l.Addr().String(), nil
	}
	if l, err = docker.Listen(ctx); err != nil {
		return nil, "", err
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return l, net.JoinHostPort(docker.HostName, port), nil
}

// unanswered names the calls that nothing could answer in base. They fail in
// both versions, so they are not a difference, but the run says less.
func unanswered(r compare.Run) (out []string) {
	for _, result := range r.Results {
		for _, s := range result.Steps {
			for _, e := range s.Events {
				if e.Call == nil || !e.Call.Unrecorded {
					continue
				}
				address, _, _ := strings.Cut(e.Call.URL, "?")
				advice := `run "effectdiff trace --record"`
				if e.Source == "" {
					advice = "add the service to the dependencies in the config"
				}
				line := fmt.Sprintf("no answer for %s %s, %s", e.Call.Method, address, advice)
				if !slices.Contains(out, line) {
					out = append(out, line)
				}
			}
		}
	}
	return out
}
