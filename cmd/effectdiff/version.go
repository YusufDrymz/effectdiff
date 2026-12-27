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
)

// version is one side of the comparison with everything that belongs to it.
type version struct {
	spec    runtime.Spec
	onQuery func(pgwire.Query)
	onError func(error)

	databases []*database.Postgres
	closers   []func()
	inst      *runtime.Instance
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
	buildErr := runtime.Build(buildCtx, reg, v.spec)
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
	for _, db := range v.databases {
		if err := db.Setup(ctx, reg, env, direct); err != nil {
			return err
		}
	}
	v.spec.Vars = proxied
	v.inst, err = runtime.Start(ctx, reg, v.spec)
	return err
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
	p := &pgwire.Proxy{Upstream: db.Addr(), OnQuery: v.onQuery, OnError: v.onError}
	go p.Serve(l)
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
	result := strings.Join(q.Tags, ", ")
	switch {
	case q.Aborted:
		result = "connection closed"
	case q.Code != "":
		result = "error " + q.Code + ": " + q.Message
	}
	p.printf("%s  %8s  %s  -> %s\n", version, q.Duration.Round(10*time.Microsecond), strings.Join(strings.Fields(q.SQL), " "), result)
}
