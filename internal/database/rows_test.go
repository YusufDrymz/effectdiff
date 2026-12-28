package database

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
)

const rowsSchema = `
CREATE TABLE orders (id serial PRIMARY KEY, note text, total numeric(10,2), at timestamptz,
	tags text[], meta jsonb, raw bytea, ok boolean, ratio float8,
	double numeric GENERATED ALWAYS AS (total * 2) STORED);
CREATE TABLE items (id int PRIMARY KEY, order_id int REFERENCES orders ON DELETE CASCADE);
CREATE TABLE nokey (a int, b text);
CREATE TABLE "Odd ""Name""" ("Key B" int, "key a" text, v text, PRIMARY KEY ("key a", "Key B") INCLUDE (v));
CREATE TABLE big (id int PRIMARY KEY, body text, n int);
ALTER TABLE big ALTER body SET STORAGE EXTERNAL;
CREATE TABLE parts (id int, day int, PRIMARY KEY (id, day)) PARTITION BY RANGE (day);
CREATE TABLE parts_1 PARTITION OF parts FOR VALUES FROM (0) TO (10);
CREATE TABLE parent (id int PRIMARY KEY);
CREATE TABLE child (extra int) INHERITS (parent);
CREATE TABLE audit (what text);
CREATE FUNCTION log_order() RETURNS trigger LANGUAGE plpgsql AS
	$$ BEGIN INSERT INTO audit VALUES (TG_OP || ' ' || NEW.id); RETURN NEW; END $$;
CREATE TRIGGER log_order AFTER INSERT ON orders FOR EACH ROW EXECUTE FUNCTION log_order();
CREATE TABLE ddl (tag text);
CREATE FUNCTION log_ddl() RETURNS event_trigger LANGUAGE plpgsql AS
	$$ BEGIN INSERT INTO public.ddl VALUES (tg_tag); END $$;
CREATE EVENT TRIGGER log_ddl ON ddl_command_end EXECUTE FUNCTION log_ddl();
ALTER DATABASE app SET timezone = 'Asia/Tokyo';
ALTER DATABASE app SET datestyle = 'German';
ALTER DATABASE app SET bytea_output = 'escape';
ALTER DATABASE app SET statement_timeout = '7s';
`

func startRows(t *testing.T, id, version, schema string) *Postgres {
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
	if err := os.WriteFile(dir+"/schema.sql", []byte(schema), 0o600); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	p, err := StartPostgres(t.Context(), reg, Spec{
		RunID: "test" + id, Version: "base", Key: "postgres.main", Dir: dir, LogDir: dir,
		Dependency: config.Dependency{Version: version, Setup: []config.Step{{SQL: "schema.sql"}}},
	})
	if err == nil {
		err = p.Setup(t.Context(), reg, nil, p.Vars(p.Addr()))
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("start and setup: %s", time.Since(started))
	return p
}

func watch(t *testing.T, p *Postgres) *RowWatcher {
	t.Helper()
	started := time.Now()
	w, err := p.WatchRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("WatchRows: %s", time.Since(started))
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func exec(t *testing.T, c *pgx.Conn, statements ...string) {
	t.Helper()
	for _, s := range statements {
		if _, err := c.Exec(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

func next(t *testing.T, w *RowWatcher) []Change {
	t.Helper()
	changes, err := w.Next(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return changes
}

// render is one line per change: "op schema.table [key] old{...} new{...}".
func render(changes []Change) []string {
	columns := func(name string, cs []Column) string {
		if cs == nil {
			return ""
		}
		var parts []string
		for _, c := range cs {
			v := c.Text
			if len(v) > 100 {
				v = fmt.Sprintf("%d×%s", len(v), v[:1])
			}
			if c.Null {
				v = "NULL"
			}
			if c.Unchanged {
				v += "(unchanged)"
			}
			parts = append(parts, c.Name+"="+v)
		}
		return " " + name + "{" + strings.Join(parts, " ") + "}"
	}
	var out []string
	for _, c := range changes {
		out = append(out, fmt.Sprintf("%s %s.%s %v%s%s", c.Op, c.Schema, c.Table, c.Key, columns("old", c.Old), columns("new", c.New)))
	}
	return out
}

func expect(t *testing.T, w *RowWatcher, want ...string) {
	t.Helper()
	if got := render(next(t, w)); !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRowChanges(t *testing.T) {
	t.Parallel()
	p := startRows(t, "rows", "17-alpine", rowsSchema)
	c := connect(t, p)
	ddl := scan(t, c, "SELECT count(*)::text FROM ddl")
	w := watch(t, p)
	if got := scan(t, c, "SELECT count(*)::text FROM ddl"); got != ddl {
		t.Errorf("event trigger of the user ran: %s rows, had %s", got, ddl)
	}
	expect(t, w)

	exec(t, c, `INSERT INTO orders (note, total, at, tags, meta, raw, ok, ratio) VALUES
		('', 12.5, '2026-01-02 12:00:00.25+02', '{a,"b c",NULL}', '{"a": "it''s"}', '\x00ff', true, 'NaN')`)
	first := next(t, w)
	want := []string{
		`insert public.orders [id] new{id=1 note= total=12.50 at=2026-01-02 10:00:00.25+00 tags={a,"b c",NULL} meta={"a": "it's"} raw=\x00ff ok=t ratio=NaN double=25.00}`,
		`insert public.audit [] new{what=INSERT 1}`,
	}
	if got := render(first); !slices.Equal(got, want) {
		t.Fatalf("insert:\n%s", strings.Join(got, "\n"))
	}
	if first[0].XID == 0 || first[0].XID != first[1].XID || time.Since(first[0].Commit).Abs() > time.Minute {
		t.Errorf("xid %d and %d, commit %s", first[0].XID, first[1].XID, first[0].Commit)
	}
	var oids []uint32
	for _, col := range first[0].New[:5] {
		oids = append(oids, col.OID)
	}
	if !slices.Equal(oids, []uint32{23, 25, 1700, 1184, 1009}) {
		t.Errorf("oids = %v", oids)
	}

	exec(t, c, `UPDATE orders SET note = NULL, total = NULL, tags = NULL, meta = NULL, raw = NULL, ok = false, ratio = NULL, at = NULL`,
		`UPDATE orders SET note = 'x'`)
	expect(t, w,
		`update public.orders [id] old{id=1 note= total=12.50 at=2026-01-02 10:00:00.25+00 tags={a,"b c",NULL} meta={"a": "it's"} raw=\x00ff ok=t ratio=NaN double=25.00} new{id=1 note=NULL total=NULL at=NULL tags=NULL meta=NULL raw=NULL ok=f ratio=NULL double=NULL}`,
		`update public.orders [id] old{id=1 note=NULL total=NULL at=NULL tags=NULL meta=NULL raw=NULL ok=f ratio=NULL double=NULL} new{id=1 note=x total=NULL at=NULL tags=NULL meta=NULL raw=NULL ok=f ratio=NULL double=NULL}`)

	exec(t, c, "INSERT INTO items VALUES (7, 1)")
	next(t, w)
	exec(t, c, "DELETE FROM orders")
	expect(t, w,
		`delete public.orders [id] old{id=1 note=x total=NULL at=NULL tags=NULL meta=NULL raw=NULL ok=f ratio=NULL double=NULL}`,
		`delete public.items [id] old{id=7 order_id=1}`)

	exec(t, c, "INSERT INTO nokey VALUES (1, NULL)", "UPDATE nokey SET a = 2", "DELETE FROM nokey")
	expect(t, w,
		"insert public.nokey [] new{a=1 b=NULL}",
		"update public.nokey [] old{a=1 b=NULL} new{a=2 b=NULL}",
		"delete public.nokey [] old{a=2 b=NULL}")

	exec(t, c, `INSERT INTO "Odd ""Name""" VALUES (1, E'two\nlines', 'v')`)
	expect(t, w, "insert public.Odd \"Name\" [key a Key B] new{Key B=1 key a=two\nlines v=v}")

	exec(t, c, "INSERT INTO big VALUES (1, repeat('z', 100000), 1)")
	next(t, w)
	exec(t, c, "UPDATE big SET n = 2")
	expect(t, w, "update public.big [id] old{id=1 body=100000×z n=1} new{id=1 body=100000×z(unchanged) n=2}")

	exec(t, c, "INSERT INTO parts VALUES (1, 2)", "INSERT INTO child VALUES (3, 4)", "UPDATE parent SET id = 5")
	expect(t, w,
		"insert public.parts_1 [id day] new{id=1 day=2}",
		"insert public.child [] new{id=3 extra=4}",
		"update public.child [] old{id=3 extra=4} new{id=5 extra=4}")

	// Rolled back work and savepoints, and commit order with two sessions.
	other := connect(t, p)
	exec(t, c, "BEGIN", "INSERT INTO nokey VALUES (1, 'gone')", "ROLLBACK",
		"BEGIN", "INSERT INTO nokey VALUES (2, 'kept')", "SAVEPOINT s", "INSERT INTO nokey VALUES (3, 'gone')", "ROLLBACK TO s")
	exec(t, other, "INSERT INTO nokey VALUES (4, 'first')")
	expect(t, w, "insert public.nokey [] new{a=4 b=first}")
	exec(t, c, "INSERT INTO nokey VALUES (5, 'after')", "COMMIT")
	expect(t, w, "insert public.nokey [] new{a=2 b=kept}", "insert public.nokey [] new{a=5 b=after}")

	exec(t, c, "TRUNCATE orders CASCADE")
	expect(t, w, "truncate public.orders [id]", "truncate public.items [id]")
	exec(t, c, "TRUNCATE parts")
	expect(t, w, "truncate public.parts [id day]", "truncate public.parts_1 [id day]")

	// Tables made while the service runs must stay writable.
	exec(t, c, "CREATE TABLE late (a int)", "INSERT INTO late VALUES (1)", "UPDATE late SET a = 2", "DELETE FROM late",
		"CREATE TABLE late_key (id int PRIMARY KEY, v int)", "INSERT INTO late_key VALUES (1, 1)", "UPDATE late_key SET v = 2", "DELETE FROM late_key")
	got := render(next(t, w))
	got = slices.DeleteFunc(got, func(s string) bool { return strings.HasPrefix(s, "insert public.ddl") })
	if want := []string{
		"insert public.late [] new{a=1}", "update public.late [] new{a=2}", "delete public.late []",
		"insert public.late_key [id] new{id=1 v=1}", "update public.late_key [id] new{id=1 v=2}", "delete public.late_key [id] old{id=1}",
	}; !slices.Equal(got, want) {
		t.Errorf("late tables:\n%s", strings.Join(got, "\n"))
	}
	exec(t, c, "CREATE TEMP TABLE tmp (a int)", "INSERT INTO tmp VALUES (1)", "CREATE TABLE short (a int)",
		"INSERT INTO short VALUES (1)", "DROP TABLE short")
	got = slices.DeleteFunc(render(next(t, w)), func(s string) bool { return strings.HasPrefix(s, "insert public.ddl") })
	if !slices.Equal(got, []string{"insert public.short [] new{a=1}"}) {
		t.Errorf("temporary and dropped tables: %q", got)
	}

	var took []time.Duration
	for range 50 {
		started := time.Now()
		expect(t, w)
		took = append(took, time.Since(started))
	}
	slices.Sort(took)
	t.Logf("Next with nothing new: median %s, max %s", took[25], took[49])
}

func TestResetWithAWatcher(t *testing.T) {
	t.Parallel()
	p := startRows(t, "rowsreset", "17-alpine", "CREATE TABLE t (id int PRIMARY KEY);")
	w := watch(t, p)
	// A slot the service left behind must not keep the database alive either.
	c := connect(t, p)
	exec(t, c, "INSERT INTO t VALUES (1)", "SELECT pg_create_logical_replication_slot('own', 'test_decoding')")
	for i := range 3 {
		if err := p.Reset(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Next(t.Context()); err == nil {
			t.Error("the old watcher still works")
		}
		if err := w.Close(); err != nil {
			t.Error(err)
		}
		w = watch(t, p)
		exec(t, connect(t, p), fmt.Sprintf("INSERT INTO t VALUES (%d)", i))
		expect(t, w, fmt.Sprintf("insert public.t [id] new{id=%d}", i))
	}
	// Close leaves no slot behind.
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := scan(t, connect(t, p), "SELECT count(*)::text FROM pg_replication_slots"); got != "0" {
		t.Errorf("%s slots left", got)
	}
}

func TestRowChangesAcrossVersions(t *testing.T) {
	for _, version := range []string{"12-alpine", "18-alpine"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			schema := "CREATE TABLE t (id int PRIMARY KEY, v text);"
			want := []string{"insert public.t [id] new{id=1 v=a}", "update public.t [id] old{id=1 v=a} new{id=1 v=NULL}",
				"delete public.t [id] old{id=1 v=NULL}", "truncate public.t [id]"}
			if version == "18-alpine" { // virtual columns are not in the log
				schema = "CREATE TABLE t (id int PRIMARY KEY, v text, twice int GENERATED ALWAYS AS (id * 2) VIRTUAL);"
			}
			p := startRows(t, "rows"+version[:2], version, schema)
			w := watch(t, p)
			exec(t, connect(t, p), "INSERT INTO t VALUES (1, 'a')", "UPDATE t SET v = NULL", "DELETE FROM t", "TRUNCATE t")
			expect(t, w, want...)
			if err := p.Reset(context.Background()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A server that cannot decode gives an error and keeps working.
func TestWatchRowsUnavailable(t *testing.T) {
	t.Parallel()
	p := startRows(t, "rowsno", "17-alpine", "CREATE TABLE t (id int);")
	exec(t, connect(t, p), "SELECT pg_create_physical_replication_slot('p' || g) FROM generate_series(1, 20) g")
	_, err := p.WatchRows(t.Context())
	if err == nil || !strings.Contains(err.Error(), "postgres.main: row changes: ") {
		t.Fatalf("error = %v", err)
	}
	exec(t, connect(t, p), "INSERT INTO t VALUES (1)", "UPDATE t SET id = 2")
}
