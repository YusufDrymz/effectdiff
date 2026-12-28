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
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/httpegress"
	"github.com/YusufDrymz/effectdiff/internal/observe/mysqlwire"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
	"github.com/YusufDrymz/effectdiff/internal/source"
)

// version is one side of the comparison with everything that belongs to it.
type version struct {
	spec    runtime.Spec
	onQuery func(source string, q pgwire.Query)
	onRows  func(source string, changes []observe.RowChange) // nil: not needed
	onCall  func(source string, c observe.Call)
	onError func(error)

	// like is another version with the same checkout, its build is used.
	like     *version
	built    chan struct{}
	buildErr error
	seeded   time.Time // when the setup of the databases began
	stage    string    // what is going on: "build", "setup" or "start"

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
		built:   make(chan struct{}),
		spec:    runtime.Spec{RunID: runID, Name: name, Dir: tree.Dir, LogDir: workDir, Service: cfg.Service},
		onCall:  func(string, observe.Call) {},
		onError: func(err error) { _, _ = fmt.Fprintf(stderr, "warning: %s: %v\n", name, err) },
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
	for _, key := range slices.Sorted(maps.Keys(cfg.Dependencies)) {
		if !config.IsDatabase(key) {
			continue
		}
		db, err := startServer(ctx, reg, database.Spec{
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
	if config.KindOf(spec.Key) == config.Postgres {
		return database.StartPostgres(ctx, reg, spec)
	}
	return database.StartMySQL(ctx, reg, spec)
}

// observe puts a proxy in front of db and returns the address for the service.
func (v *version) observe(ctx context.Context, db server) (string, error) {
	l, addr, err := v.listen(ctx)
	if err != nil {
		return "", err
	}
	onQuery := func(q pgwire.Query) { v.onQuery(db.Key(), q) }
	var p proxy = &pgwire.Proxy{Upstream: db.Addr(), OnQuery: onQuery, OnError: v.onError}
	if _, ok := db.(*database.MySQL); ok {
		var convert observe.MySQL
		p = &mysqlwire.Proxy{Upstream: db.Addr(), OnError: v.onError, OnQuery: func(q mysqlwire.Query) {
			for _, q := range convert.Convert(q) {
				onQuery(q)
			}
		}}
	}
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

// watcher reads the rows that change in one database. It is dropped after an
// error, the statements are still there to compare.
type watcher struct {
	source string
	rows   *database.RowWatcher
	failed bool
}

func (v *version) watchRows(ctx context.Context) {
	if v.onRows == nil {
		return
	}
	for _, db := range v.databases {
		w := &watcher{source: db.Key()}
		v.watchers = append(v.watchers, w)
		pg, ok := db.(*database.Postgres)
		if !ok {
			w.failed = true // the statements have to do
			continue
		}
		rows, err := pg.WatchRows(ctx)
		if err != nil {
			w.failed = true
			v.onError(err)
			continue
		}
		w.rows = rows
		v.closers = append(v.closers, func() { _ = rows.Close() })
	}
}

// readRows passes on what changed since the last call.
func (v *version) readRows(ctx context.Context) {
	for _, w := range v.watchers {
		if w.failed {
			continue
		}
		changes, err := w.rows.Next(ctx)
		if err != nil {
			w.failed = true
			if ctx.Err() == nil {
				v.onError(err)
			}
			continue
		}
		v.onRows(w.source, rowChanges(changes))
	}
}

// knowsRows reports whether every change was seen.
func (v *version) knowsRows() bool {
	return len(v.watchers) > 0 && !slices.ContainsFunc(v.watchers, func(w *watcher) bool { return w.failed })
}

func rowChanges(in []database.Change) []observe.RowChange {
	columns := func(in []database.Column) []observe.Column {
		var out []observe.Column
		for _, c := range in {
			out = append(out, observe.Column{Name: c.Name, Text: c.Text, Null: c.Null, Unchanged: c.Unchanged})
		}
		return out
	}
	out := make([]observe.RowChange, len(in))
	for i, c := range in {
		out[i] = observe.RowChange{Commit: c.Commit, Table: c.Table, Op: c.Op, Old: columns(c.Old), New: columns(c.New), Key: c.Key}
	}
	return out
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

func (p *printer) call(version string, c observe.Call) {
	if p.queries {
		p.printf("%s  %8s  %s\n", version, c.End.Sub(c.Start).Round(10*time.Microsecond), callText(c))
	}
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
