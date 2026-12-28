package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/database"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

// version is one side of the comparison with everything that belongs to it.
type version struct {
	spec    runtime.Spec
	onQuery func(source string, q pgwire.Query)
	onError func(error)

	// like is another version with the same checkout, its build is used.
	like     *version
	built    chan struct{}
	buildErr error
	seeded   time.Time // when the setup of the databases began
	stage    string    // what is going on: "build", "setup" or "start"

	databases []*database.Postgres
	proxies   []*pgwire.Proxy
	closers   []func()
	inst      *runtime.Instance
}

func newVersion(name string, tree source.Tree, runID string, cfg *config.Config, workDir string, stderr io.Writer) *version {
	return &version{
		built:   make(chan struct{}),
		spec:    runtime.Spec{RunID: runID, Name: name, Dir: tree.Dir, LogDir: workDir, Service: cfg.Service},
		onError: func(err error) { _, _ = fmt.Fprintf(stderr, "warning: %s: %v\n", name, err) },
	}
}

// busy reports whether a dependency is still working for the service.
func (v *version) busy() bool {
	return slices.ContainsFunc(v.proxies, (*pgwire.Proxy).Busy)
}

func (v *version) start(ctx context.Context, reg *cleanup.Registry, cfg *config.Config) error {
	// The servers come up while the service is being built.
	started := make(chan error, 1)
	buildCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		err := v.startDatabases(ctx, reg, cfg)
		if err != nil {
			cancel()
		}
		started <- err
	}()
	v.seeded = time.Now() // without a database it is as good as any other moment
	v.stage = "build"
	buildErr := v.build(buildCtx, reg)
	if err := <-started; err != nil {
		return err
	}
	if buildErr != nil {
		return buildErr
	}

	direct, proxied := map[string]string{}, map[string]string{}
	for _, db := range v.databases {
		maps.Copy(direct, db.Vars(db.Addr()))
		addr, err := v.observe(ctx, db)
		if err != nil {
			return err
		}
		maps.Copy(proxied, db.Vars(addr))
	}
	env, err := v.spec.Env(direct)
	if err != nil {
		return err
	}
	direct[config.PortVar] = "0"
	v.stage = "setup"
	v.seeded = time.Now()
	for _, db := range v.databases {
		if err := db.Setup(ctx, reg, env, direct); err != nil {
			return err
		}
	}
	v.spec.Vars, v.stage = proxied, "start"
	v.inst, err = runtime.Start(ctx, reg, v.spec)
	return err
}

func (v *version) build(ctx context.Context, reg *cleanup.Registry) error {
	if v.like != nil {
		select {
		case <-v.like.built:
			return v.like.buildErr
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer close(v.built)
	v.buildErr = runtime.Build(ctx, reg, v.spec)
	return v.buildErr
}

func (v *version) startDatabases(ctx context.Context, reg *cleanup.Registry, cfg *config.Config) error {
	for _, key := range slices.Sorted(maps.Keys(cfg.Dependencies)) {
		db, err := database.StartPostgres(ctx, reg, database.Spec{
			RunID: v.spec.RunID, Version: v.spec.Name, Key: key, Dependency: cfg.Dependencies[key],
			Dir: v.spec.Dir, LogDir: v.spec.LogDir,
		})
		if err != nil {
			return err
		}
		v.databases = append(v.databases, db)
	}
	return nil
}

// observe puts a proxy in front of db and returns the address for the service.
func (v *version) observe(ctx context.Context, db *database.Postgres) (string, error) {
	inContainer := v.spec.Service.Dockerfile != ""
	listen := func() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }
	if inContainer {
		listen = func() (net.Listener, error) { return docker.Listen(ctx) }
	}
	l, err := listen()
	if err != nil {
		return "", err
	}
	p := &pgwire.Proxy{Upstream: db.Addr(), OnQuery: func(q pgwire.Query) { v.onQuery(db.Key(), q) }, OnError: v.onError}
	go p.Serve(l)
	v.proxies = append(v.proxies, p)
	v.closers = append(v.closers, func() {
		_ = l.Close()
		p.Close()
	})
	addr := l.Addr().String()
	if inContainer {
		_, port, _ := net.SplitHostPort(addr)
		addr = net.JoinHostPort(docker.HostName, port)
	}
	return addr, nil
}

func (v *version) close() {
	for _, c := range v.closers {
		c()
	}
}

// printer keeps lines from different goroutines apart.
type printer struct {
	mu      sync.Mutex
	w       io.Writer
	queries bool
}

func (p *printer) printf(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintf(p.w, format, args...)
}

func (p *printer) query(version string, q pgwire.Query) {
	if !p.queries {
		return
	}
	p.printf("%s  %8s  %s\n", version, q.Duration.Round(10*time.Microsecond), queryText(q))
}

// queryText shows a statement on one line, with its result.
func queryText(q pgwire.Query) string {
	result := strings.Join(q.Tags, ", ")
	switch {
	case q.Aborted:
		result = "connection closed"
	case q.Code != "":
		result = "error " + q.Code + ": " + q.Message
	}
	return strings.Join(strings.Fields(q.SQL), " ") + "  -> " + result
}
