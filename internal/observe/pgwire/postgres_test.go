package pgwire_test

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/database"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == cleanup.WatchdogArg {
		_ = cleanup.Watch(os.Stdin)
		return
	}
	os.Exit(m.Run())
}

const container = "effectdiff-pgwire-base-postgres-main"

type server struct {
	direct, proxied string // connection strings
	port            string // of the proxy

	mu  sync.Mutex
	log []pgwire.Query
}

func startServer(tb testing.TB) *server {
	tb.Helper()
	if os.Getenv("EFFECTDIFF_TEST_DOCKER") == "" {
		tb.Skip("set EFFECTDIFF_TEST_DOCKER=1 to run tests that need Docker")
	}
	reg, err := cleanup.New()
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := reg.Close(); err != nil {
			tb.Error(err)
		}
	})
	db, err := database.StartPostgres(tb.Context(), reg, database.Spec{
		RunID: "pgwire", Version: "base", Key: "postgres.main",
		Dependency: config.Dependency{Version: "18"},
	})
	if err != nil {
		tb.Fatal(err)
	}
	l, err := docker.Listen(tb.Context())
	if err != nil {
		tb.Fatal(err)
	}
	s := &server{}
	p := &pgwire.Proxy{
		Upstream: db.Addr(),
		OnQuery: func(q pgwire.Query) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.log = append(s.log, q)
		},
		OnError: func(err error) { tb.Errorf("proxy: %v", err) },
	}
	go p.Serve(l)
	tb.Cleanup(func() {
		_ = l.Close()
		p.Close()
	})
	s.direct = db.Vars(db.Addr())["postgres.main.url"]
	s.proxied = db.Vars(l.Addr().String())["postgres.main.url"]
	_, s.port, _ = net.SplitHostPort(l.Addr().String())
	return s
}

// take returns what was seen since the last call.
func (s *server) take() (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, q := range s.log {
		line := q.SQL + " -> " + strings.Join(q.Tags, ",")
		if q.Code != "" {
			line += "!" + q.Code
		}
		if q.Aborted {
			line += "aborted"
		}
		out = append(out, line)
	}
	s.log = nil
	return out
}

func (s *server) expect(t *testing.T, want ...string) {
	t.Helper()
	if got := s.take(); !reflect.DeepEqual(got, want) {
		t.Errorf("saw\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestClients(t *testing.T) {
	s := startServer(t)
	t.Run("pgx", func(t *testing.T) { testPgx(t, s) })
	t.Run("pgx query modes", func(t *testing.T) { testPgxModes(t, s) })
	t.Run("cancel", func(t *testing.T) { testCancel(t, s) })
	t.Run("psql", func(t *testing.T) { testPsql(t, s) })
	t.Run("large values", func(t *testing.T) { testLarge(t, s) })
	t.Run("concurrent", func(t *testing.T) { testConcurrent(t, s) })
}

func (s *server) connect(t *testing.T, options string) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(t.Context(), s.proxied+options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func testPgx(t *testing.T, s *server) {
	ctx, c := t.Context(), s.connect(t, "")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := c.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec("CREATE TABLE item (id int PRIMARY KEY, name text)")
	exec("INSERT INTO item VALUES ($1, $2)", 1, "one")
	exec("INSERT INTO item VALUES ($1, $2)", 2, nil) // prepared by now
	s.mu.Lock()
	last := s.log[len(s.log)-1]
	s.mu.Unlock()
	if len(last.Params) != 2 || last.Params[0].OID != 23 || !last.Params[1].Null {
		t.Errorf("params = %+v", last.Params)
	}
	s.expect(t, "CREATE TABLE item (id int PRIMARY KEY, name text) -> CREATE TABLE",
		"INSERT INTO item VALUES ($1, $2) -> INSERT 0 1", "INSERT INTO item VALUES ($1, $2) -> INSERT 0 1")

	if _, err := c.CopyFrom(ctx, pgx.Identifier{"item"}, []string{"id", "name"}, pgx.CopyFromRows([][]any{{3, "c"}, {4, "d"}})); err != nil {
		t.Fatal(err)
	}
	if got := s.take(); len(got) == 0 || !strings.HasSuffix(got[len(got)-1], "-> COPY 2") {
		t.Errorf("copy: saw %q", got)
	}
	// The connection has to be usable after every kind of failure.
	if _, err := c.CopyFrom(ctx, pgx.Identifier{"item"}, []string{"id", "name"}, pgx.CopyFromRows([][]any{{1, "again"}})); err == nil {
		t.Error("duplicate key was accepted")
	}
	if got := s.take(); len(got) == 0 || !strings.HasSuffix(got[len(got)-1], "!23505") {
		t.Errorf("failed copy: saw %q", got)
	}
	_, err := c.Exec(ctx, "INSERT INTO item VALUES ($1, $2)", 1, "again")
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Errorf("error = %v", err)
	}
	_, _ = c.Exec(ctx, "SELECT * FROM missing WHERE id = $1", 1)
	s.expect(t, "INSERT INTO item VALUES ($1, $2) -> !23505", "SELECT * FROM missing WHERE id = $1 -> !42P01")

	b := &pgx.Batch{}
	b.Queue("SELECT 1")
	b.Queue("SELECT 1/$1::int", 0)
	b.Queue("SELECT 3")
	if err := c.SendBatch(ctx, b).Close(); err == nil {
		t.Error("batch succeeded")
	}
	s.expect(t, "SELECT 1 -> SELECT 1", "SELECT 1/$1::int -> !22012")

	tx, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "DELETE FROM item WHERE id = $1", 1); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	for _, q := range s.log {
		if q.Tx == 0 || q.Tx != s.log[0].Tx {
			t.Errorf("%s has transaction %d", q.SQL, q.Tx)
		}
	}
	s.mu.Unlock()
	s.expect(t, "begin -> BEGIN", "DELETE FROM item WHERE id = $1 -> DELETE 1", "commit -> COMMIT")
}

func testPgxModes(t *testing.T, s *server) {
	for _, mode := range []string{"cache_statement", "cache_describe", "describe_exec", "exec", "simple_protocol"} {
		c := s.connect(t, "&default_query_exec_mode="+mode)
		for range 2 {
			var n int
			if err := c.QueryRow(t.Context(), "SELECT $1::int + 1", 41).Scan(&n); err != nil || n != 42 {
				t.Errorf("%s: %d, %v", mode, n, err)
			}
		}
		got := s.take()
		if len(got) != 2 || !strings.HasSuffix(got[1], "-> SELECT 1") {
			t.Errorf("%s: saw %q", mode, got)
		}
	}
}

func testCancel(t *testing.T, s *server) {
	c := s.connect(t, "")
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = c.PgConn().CancelRequest(context.Background())
	}()
	start := time.Now()
	_, err := c.Exec(t.Context(), "SELECT pg_sleep(20)")
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "57014" || time.Since(start) > 10*time.Second {
		t.Errorf("error = %v after %s", err, time.Since(start))
	}
	s.expect(t, "SELECT pg_sleep(20) -> !57014")

	// A client that gives up closes the connection.
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := c.Exec(ctx, "SELECT pg_sleep(20)"); err == nil {
		t.Error("no error")
	}
	var got []string
	for deadline := time.Now().Add(5 * time.Second); len(got) == 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		got = s.take()
	}
	if len(got) != 1 || !strings.HasPrefix(got[0], "SELECT pg_sleep(20) -> ") {
		t.Errorf("saw %q", got)
	}
}

func testPsql(t *testing.T, s *server) {
	script := `\set ON_ERROR_STOP 0
CREATE TABLE line (n int);
COPY line FROM stdin;
1
2
\.
COPY line TO STDOUT;
SELECT count(*) FROM line \; SELECT 2;
SELECT nope;
SELECT $1::int \bind 5 \g
SELECT $1::int + 1 AS x \parse named
\bind_named named 7 \g
BEGIN;
\set FETCH_COUNT 1
SELECT n FROM line ORDER BY n;
COMMIT;
`
	// prefer makes psql ask for encryption first, which the proxy declines.
	cmd := exec.Command("docker", "exec", "-i", "-e", "PGPASSWORD=effectdiff", "-e", "PGSSLMODE=prefer", container,
		"psql", "-X", "-q", "-A", "-t", "-h", docker.HostName, "-p", s.port, "-U", "postgres", "-d", "app")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	lines = slices.DeleteFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "ERROR") || strings.HasPrefix(l, "LINE") || strings.TrimSpace(l) == "^"
	})
	if got := strings.Join(lines, " "); got != "1 2 2 2 5 8 1 2" {
		t.Errorf("psql printed %q\n%s", got, out)
	}
	got := s.take()
	want := []string{
		"CREATE TABLE line (n int); -> CREATE TABLE", "COPY line FROM stdin; -> COPY 2", "COPY line TO STDOUT; -> COPY 2",
		"SELECT count(*) FROM line ; SELECT 2; -> SELECT 1,SELECT 1", "SELECT nope; -> !42703",
		"SELECT $1::int  -> SELECT 1", "SELECT $1::int + 1 AS x  -> SELECT 1", "BEGIN; -> BEGIN",
	}
	if len(got) < len(want) || !reflect.DeepEqual(got[:len(want)], want) {
		t.Errorf("saw\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if got[len(got)-1] != "COMMIT; -> COMMIT" {
		t.Errorf("last was %q", got[len(got)-1])
	}
}

func testLarge(t *testing.T, s *server) {
	c := s.connect(t, "")
	in := strings.Repeat("0123456789", 2<<20) // more than the proxy keeps
	var out string
	if err := c.QueryRow(t.Context(), "SELECT $1::text", in).Scan(&out); err != nil {
		t.Fatal(err)
	}
	if in != out {
		t.Error("value changed on the way")
	}
	s.mu.Lock()
	if len(s.log) != 1 || !s.log[0].Truncated {
		t.Error("query is not marked as truncated")
	}
	s.mu.Unlock()
	s.take()
}

func testConcurrent(t *testing.T, s *server) {
	const workers, each = 20, 50
	var wg sync.WaitGroup
	for range workers {
		c := s.connect(t, "")
		wg.Go(func() {
			for i := range each {
				var n int
				if err := c.QueryRow(t.Context(), "SELECT $1::int", i).Scan(&n); err != nil || n != i {
					t.Errorf("got %d, %v", n, err)
				}
			}
		})
	}
	wg.Wait()
	if got := len(s.take()); got != workers*each {
		t.Errorf("saw %d queries, want %d", got, workers*each)
	}
}

func BenchmarkRoundTrip(b *testing.B) {
	s := startServer(b)
	for _, target := range []struct{ name, url string }{{"direct", s.direct}, {"proxied", s.proxied}} {
		b.Run(target.name, func(b *testing.B) {
			c, err := pgx.Connect(b.Context(), target.url)
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = c.Close(context.Background()) }()
			for b.Loop() {
				var n int
				if err := c.QueryRow(b.Context(), "SELECT $1::int", 1).Scan(&n); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
