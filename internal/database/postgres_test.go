package database

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == cleanup.WatchdogArg {
		_ = cleanup.Watch(os.Stdin)
		return
	}
	os.Exit(m.Run())
}

func start(t *testing.T, id string, setup ...config.Step) (*Postgres, error) {
	t.Helper()
	if os.Getenv("EFFECTDIFF_TEST_DOCKER") == "" {
		t.Skip("set EFFECTDIFF_TEST_DOCKER=1 to run tests that need Docker")
	}
	reg, err := cleanup.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reg.Close(); err != nil {
			t.Error(err)
		}
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(`
		CREATE ROLE app_reader;
		CREATE SCHEMA shop;
		CREATE TABLE shop.orders (id serial PRIMARY KEY, note text);
		COPY shop.orders (note) FROM stdin;
first
second
\.
		ALTER DATABASE app SET search_path = shop, public;
		ALTER DATABASE app SET timezone = 'Asia/Tokyo';
		ALTER ROLE app_reader IN DATABASE app SET statement_timeout = '7s';
	`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := StartPostgres(t.Context(), reg, Spec{
		RunID: "test" + id, Version: "base", Key: "postgres.main", Dir: dir, LogDir: dir,
		Dependency: config.Dependency{Version: "17-alpine", Setup: setup},
	})
	if err != nil {
		return nil, err
	}
	return p, p.Setup(t.Context(), reg, []string{"NOTE=third"}, p.Vars(p.Addr()))
}

func connect(t *testing.T, p *Postgres) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(t.Context(), p.Vars(p.Addr())["postgres.main.url"])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func scan(t *testing.T, c *pgx.Conn, sql string) (out string) {
	t.Helper()
	if err := c.QueryRow(t.Context(), sql).Scan(&out); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return out
}

func TestResetRestoresTheSeed(t *testing.T) {
	t.Parallel()
	p, err := start(t, "reset", config.Step{SQL: "*.sql"})
	if err != nil {
		t.Fatal(err)
	}
	const state = `SELECT string_agg(id || note, ',' ORDER BY id) || ' next ' || (SELECT last_value FROM orders_id_seq) FROM orders`
	c := connect(t, p)
	want := scan(t, c, state)
	if want != "1first,2second next 2" {
		t.Fatalf("seed = %q", want)
	}
	if _, err := c.Exec(t.Context(), "DELETE FROM orders; INSERT INTO orders (note) VALUES ('x')"); err != nil {
		t.Fatal(err)
	}
	// c is still open, as a service would be.
	if err := p.Reset(t.Context()); err != nil {
		t.Fatal(err)
	}
	c = connect(t, p)
	if got := scan(t, c, state); got != want {
		t.Errorf("after reset %q, want %q", got, want)
	}
	for sql, want := range map[string]string{
		"SHOW search_path": "shop, public",
		"SHOW timezone":    "Asia/Tokyo",
		"SELECT setconfig::text FROM pg_db_role_setting WHERE setrole = 'app_reader'::regrole AND setdatabase = (SELECT oid FROM pg_database WHERE datname = 'app')": "{statement_timeout=7s}",
	} {
		if got := scan(t, c, sql); got != want {
			t.Errorf("%s = %q, want %q", sql, got, want)
		}
	}
}

func TestSetupErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		step config.Step
		want []string
	}{
		{"command", config.Step{Run: "echo $PGDATABASE $NOTE {{ postgres.main.user }}; exit 3"}, []string{"setup step 1", "exit status 3", "app third postgres"}},
		{"nothing matches", config.Step{SQL: "none/*.sql"}, []string{"no file matches none/*.sql"}},
		{"sql", config.Step{SQL: "bad.sql"}, []string{"setup step 1", "bad.sql"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := start(t, "err"+strings.ReplaceAll(tt.name, " ", ""), tt.step)
			if err == nil {
				t.Fatal("no error")
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want %q in it", err, want)
				}
			}
		})
	}
}
