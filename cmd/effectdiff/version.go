package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/compose"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/database"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/httpegress"
	"github.com/YusufDrymz/effectdiff/internal/observe/mysqlwire"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
	"github.com/YusufDrymz/effectdiff/internal/observe/respwire"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

// version is one side of the comparison with everything that belongs to it.
type version struct {
	spec      runtime.Spec
	onQuery   func(source string, q pgwire.Query)
	onRows    func(source string, changes []observe.RowChange) // nil: not needed
	onCall    func(source string, c observe.Call)
	onCommand func(source string, c observe.Command)
	onError   func(error)

	// like is another version with the same checkout, its build is used.
	like     *version
	built    chan struct{}
	buildErr error
	seeded   time.Time // when the setup of the databases began
	stage    string    // what is going on: "build", "setup" or "start"
	stderr   io.Writer

	copied   *compose.Project // the private copy of the compose environment, if any
	copiedAt time.Time        // when its init scripts began to run

	databases []server
	proxies   []proxy
	outgoing  *outgoing
	calls     *httpegress.Proxy
	watchers  []*watcher
	closers   []func()
	inst      *runtime.Instance
}

func newVersion(name string, tree source.Tree, runID string, cfg *config.Config, workDir string, stderr io.Writer) *version {
	return &version{
		built:     make(chan struct{}),
		stderr:    stderr,
		spec:      runtime.Spec{RunID: runID, Name: name, Dir: tree.Dir, LogDir: workDir, Service: cfg.Service},
		onCall:    func(string, observe.Call) {},
		onCommand: func(string, observe.Command) {},
		onError: func(err error) {
			_, _ = fmt.Fprintln(stderr, i18n.F(i18n.T().Common.Warning, "text", fmt.Sprintf("%s: %v", name, err)))
		},
	}
}

// busy reports whether a dependency is still working for the service.
func (v *version) busy() bool {
	return v.calls != nil && v.calls.Busy() || slices.ContainsFunc(v.proxies, proxy.Busy)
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
	composed, composedProxied, err := v.composeVars(ctx, cfg)
	if err != nil {
		return err
	}
	maps.Copy(direct, composed)
	maps.Copy(proxied, composedProxied)
	calls, err := v.answerCalls(ctx)
	if err != nil {
		return err
	}
	maps.Copy(direct, calls)
	maps.Copy(proxied, calls)
	env, err := v.spec.Env(direct)
	if err != nil {
		return err
	}
	direct[config.PortVar] = "0"
	v.stage = "setup"
	v.seeded = time.Now()
	if v.copied != nil {
		v.seeded = v.copiedAt // the init scripts are part of the setup
	}
	for _, db := range v.databases {
		if err := db.Setup(ctx, reg, env, direct); err != nil {
			return err
		}
	}
	v.watchRows(ctx)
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
	if err := v.startCompose(ctx, reg, cfg); err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(cfg.Dependencies)) {
		if !config.IsDatabase(key) {
			continue
		}
		spec := database.Spec{
			RunID: v.spec.RunID, Version: v.spec.Name, Key: key, Dependency: cfg.Dependencies[key],
			Dir: v.spec.Dir, LogDir: v.spec.LogDir,
		}
		var (
			db  server
			err error
		)
		if spec.Dependency.Compose != "" {
			db, err = v.composeServer(ctx, spec)
		} else {
			db, err = startServer(ctx, reg, spec)
		}
		if err != nil {
			return err
		}
		v.databases = append(v.databases, db)
	}
	return nil
}

func (v *version) proxyFor(db server) proxy {
	onQuery := func(q pgwire.Query) { v.onQuery(db.Key(), q) }
	switch db.(type) {
	case *database.MySQL:
		var convert observe.MySQL
		return &mysqlwire.Proxy{Upstream: db.Addr(), OnError: v.onError, OnQuery: func(q mysqlwire.Query) {
			for _, q := range convert.Convert(q) {
				onQuery(q)
			}
		}}
	case *database.Redis:
		return &respwire.Proxy{Upstream: db.Addr(), OnError: v.onError, OnCommand: func(c respwire.Command) {
			cmd := observe.Command{Start: c.Start, Name: c.Name, Keys: c.Keys, Write: c.Write, Reply: c.Reply, Err: c.Err, Lost: c.Discarded || c.Aborted, Truncated: c.Truncated, Dropped: c.Dropped}
			for _, arg := range c.Args {
				cmd.Args = append(cmd.Args, string(arg))
			}
			v.onCommand(db.Key(), cmd)
		}}
	}
	return &pgwire.Proxy{Upstream: db.Addr(), OnQuery: onQuery, OnError: v.onError}
}

// server is a database of the service.
type server interface {
	Key() string
	Addr() string
	Vars(addr string) map[string]string
	Setup(ctx context.Context, reg *cleanup.Registry, env []string, vars map[string]string) error
	Tables(ctx context.Context) (int, error)
}

// proxy sees what the service sends to a database.
type proxy interface {
	Serve(net.Listener)
	Busy() bool
	Close()
}

func startServer(ctx context.Context, reg *cleanup.Registry, spec database.Spec) (server, error) {
	switch config.KindOf(spec.Key) {
	case config.Postgres:
		return database.StartPostgres(ctx, reg, spec)
	case config.Redis, config.Valkey:
		return database.StartRedis(ctx, reg, spec)
	}
	return database.StartMySQL(ctx, reg, spec)
}

// observe puts a proxy in front of db and returns the address for the service.
func (v *version) observe(ctx context.Context, db server) (string, error) {
	l, addr, err := v.listen(ctx)
	if err != nil {
		return "", err
	}
	p := v.proxyFor(db)
	go p.Serve(l)
	v.proxies = append(v.proxies, p)
	v.closers = append(v.closers, func() {
		_ = l.Close()
		p.Close()
	})
	return addr, nil
}

func (v *version) close() {
	for _, c := range v.closers {
		c()
	}
}
