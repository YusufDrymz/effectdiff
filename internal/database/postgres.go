// Package database runs the databases a service needs.
package database

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
)

const (
	user     = "postgres"
	password = "effectdiff" // only reachable from this machine, only for one run
	dbName   = "app"
	seedName = "app_seed"
	pgPort   = 5432

	startTimeout = time.Minute
)

// Spec describes one PostgreSQL server. Every version of the service gets its
// own: migrations create roles, and those are shared by a whole server.
type Spec struct {
	RunID      string
	Version    string // "base" or "head"
	Key        string // "postgres.main"
	Dependency config.Dependency
	Dir        string // checkout, setup runs here
	LogDir     string
}

// Postgres is a running server with one database for the service.
type Postgres struct {
	spec      Spec
	container string
	addr      string
}

// StartPostgres starts an empty server and waits until it accepts connections.
func StartPostgres(ctx context.Context, reg *cleanup.Registry, spec Spec) (*Postgres, error) {
	p := &Postgres{spec: spec, container: "effectdiff-" + spec.RunID + "-" + spec.Version + "-" + strings.ReplaceAll(spec.Key, ".", "-")}
	image := spec.Dependency.PostgresImage()
	if err := docker.Pull(ctx, image, nil); err != nil {
		return nil, err
	}
	err := docker.Start(ctx, reg, docker.Container{
		RunID: spec.RunID, Name: p.container, Image: image, Port: pgPort,
		Env:   []string{"POSTGRES_USER=" + user, "POSTGRES_PASSWORD=" + password, "POSTGRES_DB=" + dbName},
		Flags: []string{"--shm-size", "256m"},
		// Losing data in a crash is fine here, waiting for the disk is not.
		Args: []string{
			"postgres", "-c", "fsync=off", "-c", "synchronous_commit=off", "-c", "full_page_writes=off",
			"-c", "max_connections=200",
			// For WatchRows.
			"-c", "wal_level=logical", "-c", "max_replication_slots=20",
		},
	})
	if err != nil {
		return nil, err
	}
	if p.addr, err = docker.Address(ctx, p.container, pgPort); err != nil {
		return nil, p.failed(ctx, "did not start")
	}
	return p, p.wait(ctx)
}

func (p *Postgres) wait(ctx context.Context) error {
	deadline := time.Now().Add(startTimeout)
	for {
		// Over TCP, because during initialization the server only has a socket.
		_, err := docker.Run(ctx, "exec", p.container, "pg_isready", "-q", "-h", "127.0.0.1", "-U", user)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		running, _ := docker.Run(ctx, "container", "inspect", "--format", "{{.State.Running}}", p.container)
		if strings.TrimSpace(running) != "true" {
			return p.failed(ctx, "did not start")
		}
		if time.Now().After(deadline) {
			return p.failed(ctx, fmt.Sprintf("was not ready after %s", startTimeout))
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (p *Postgres) failed(ctx context.Context, what string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	out, _ := docker.Run(ctx, "logs", "--tail", "20", p.container)
	return &runtime.LogError{Msg: p.spec.Key + " " + what, Log: strings.TrimSpace(out)}
}

// Key is the name of the dependency in the config.
func (p *Postgres) Key() string { return p.spec.Key }

// Addr is where the server listens, without the proxy.
func (p *Postgres) Addr() string { return p.addr }

// Vars returns the values for {{ postgres.<name>.* }} with the server at addr.
func (p *Postgres) Vars(addr string) map[string]string {
	host, port, _ := net.SplitHostPort(addr)
	k := p.spec.Key + "."
	return map[string]string{
		k + "url":  fmt.Sprintf("postgres://%s:%s@%s/%s?sslmode=disable", user, password, addr, dbName),
		k + "host": host, k + "port": port, k + "user": user, k + "password": password, k + "database": dbName,
	}
}

// Setup runs the setup steps and keeps the result as the starting point of every
// run. env is what the service will get, with the direct address of the server.
func (p *Postgres) Setup(ctx context.Context, reg *cleanup.Registry, env []string, vars map[string]string) error {
	host, port, _ := net.SplitHostPort(p.addr)
	env = append(env, "PGHOST="+host, "PGPORT="+port, "PGUSER="+user, "PGPASSWORD="+password, "PGDATABASE="+dbName, "PGSSLMODE=disable")
	for i, step := range p.spec.Dependency.Setup {
		if err := p.step(ctx, reg, i+1, step, env, vars); err != nil {
			return err
		}
	}
	if err := p.sql(ctx,
		disconnect(dbName),
		"ALTER DATABASE "+dbName+" RENAME TO "+seedName,
	); err != nil {
		return err
	}
	return p.Reset(ctx)
}

func (p *Postgres) step(ctx context.Context, reg *cleanup.Registry, n int, step config.Step, env []string, vars map[string]string) error {
	title := fmt.Sprintf("%s setup step %d", p.spec.Key, n)
	if step.SQL == "" {
		line, err := config.Expand(step.Run, vars)
		if err != nil {
			return err
		}
		log := filepath.Join(p.spec.LogDir, fmt.Sprintf("%s-%s-setup-%d.log", p.spec.Version, p.spec.Key, n))
		return runtime.Command{Title: title + " (" + step.Run + ")", Line: line, Dir: p.spec.Dir, Env: env, Log: log}.Run(ctx, reg)
	}
	pattern := step.SQL
	if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(p.spec.Dir, pattern)
	}
	files := []string{pattern}
	if strings.ContainsAny(step.SQL, "*?[") {
		var err error
		if files, err = filepath.Glob(pattern); err != nil {
			return fmt.Errorf("%s: %s: %w", title, step.SQL, err)
		}
		if len(files) == 0 {
			return fmt.Errorf("%s: no file matches %s", title, step.SQL)
		}
	}
	for _, path := range files { // sorted by name
		if err := p.runFile(ctx, title, path); err != nil {
			return err
		}
	}
	return nil
}

func (p *Postgres) runFile(ctx context.Context, title, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%s: %w", title, err)
	}
	defer func() { _ = f.Close() }()
	// psql from the image, so it does not have to be installed here.
	_, err = docker.Cmd{Args: append([]string{"exec", "-i"}, p.psql(dbName, "-f", "-")...), Stdin: f}.Run(ctx)
	return p.psqlError(ctx, title+" ("+filepath.Base(path)+")", err)
}

// Reset puts the database back to the state after setup. Open connections are
// closed, so the service has to be started again.
func (p *Postgres) Reset(ctx context.Context) error {
	return p.sql(ctx,
		disconnect(dbName, seedName),
		dropSlots(dbName),
		"DROP DATABASE IF EXISTS "+dbName,
		"CREATE DATABASE "+dbName+" TEMPLATE "+seedName,
		// A template does not pass on ALTER DATABASE ... SET, and migrations use it
		// for search_path and time zone.
		`DO $$
		DECLARE r record;
		BEGIN
			FOR r IN
				SELECT split_part(c, '=', 1) AS name, substr(c, strpos(c, '=') + 1) AS value, s.setrole
				FROM pg_db_role_setting s JOIN pg_database d ON d.oid = s.setdatabase, unnest(s.setconfig) c
				WHERE d.datname = '`+seedName+`'
			LOOP
				PERFORM set_config(r.name, r.value, true);
				IF r.setrole = 0 THEN
					EXECUTE format('ALTER DATABASE `+dbName+` SET %I FROM CURRENT', r.name);
				ELSE
					EXECUTE format('ALTER ROLE %s IN DATABASE `+dbName+` SET %I FROM CURRENT', r.setrole::regrole, r.name);
				END IF;
			END LOOP;
		END $$`,
	)
}

// Tables returns the number of tables in the database of the service.
func (p *Postgres) Tables(ctx context.Context) (int, error) {
	out, err := docker.Run(ctx, "exec", p.container, "psql", "-X", "-q", "-A", "-t", "-h", "/var/run/postgresql", "-U", user, "-d", dbName,
		"-c", "SELECT count(*) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

func disconnect(names ...string) string {
	return "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname IN ('" + strings.Join(names, "','") + "')"
}

// dropSlots removes the replication slots of a database, which would keep it from
// being dropped. A slot in use goes away only after its session has ended.
func dropSlots(name string) string {
	return `DO $$
	BEGIN
		FOR i IN 1..500 LOOP
			PERFORM pg_terminate_backend(active_pid) FROM pg_replication_slots WHERE database = '` + name + `' AND active_pid IS NOT NULL;
			PERFORM pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE database = '` + name + `' AND active_pid IS NULL;
			EXIT WHEN NOT EXISTS (SELECT 1 FROM pg_replication_slots WHERE database = '` + name + `');
			PERFORM pg_sleep(0.01);
		END LOOP;
	END $$`
}

func (p *Postgres) sql(ctx context.Context, statements ...string) error {
	args := append([]string{"exec"}, p.psql("postgres")...)
	for _, s := range statements {
		args = append(args, "-c", s)
	}
	_, err := docker.Run(ctx, args...)
	return p.psqlError(ctx, p.spec.Key, err)
}

func (p *Postgres) psql(db string, args ...string) []string {
	return append([]string{
		p.container, "psql", "-X", "-q", "-o", "/dev/null", "-v", "ON_ERROR_STOP=1",
		"-h", "/var/run/postgresql", "-p", strconv.Itoa(pgPort), "-U", user, "-d", db,
	}, args...)
}

func (p *Postgres) psqlError(ctx context.Context, title string, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%s: %w", title, err)
}
