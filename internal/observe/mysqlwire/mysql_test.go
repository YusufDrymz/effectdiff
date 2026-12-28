package mysqlwire_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/YusufDrymz/effectdiff/internal/docker"
)

func TestServers(t *testing.T) {
	for _, f := range flavors {
		t.Run(f.name, func(t *testing.T) {
			s := startServer(t, f)
			if f.name == "mysql" {
				t.Run("authentication", func(t *testing.T) { testAuth(t, s) })
			}
			s.root(t, "CREATE TABLE app.item (id int auto_increment primary key, name longtext, price decimal(8,2), at datetime(6))")
			t.Run("binary protocol", func(t *testing.T) { testDriver(t, s, "") })
			s.root(t, "TRUNCATE app.item")
			t.Run("interpolated", func(t *testing.T) { testDriver(t, s, "interpolateParams=true") })
			t.Run("multi statements", func(t *testing.T) { testMulti(t, s) })
			t.Run("autocommit off", func(t *testing.T) { testAutocommit(t, s) })
			t.Run("large packets", func(t *testing.T) { testLarge(t, s) })
			t.Run("load data", func(t *testing.T) { testLoad(t, s) })
			t.Run("cancel", func(t *testing.T) { testCancel(t, s) })
			t.Run("command line client", func(t *testing.T) { testClient(t, s) })
		})
	}
}

// testAuth shows what the package comment says about caching_sha2_password.
func testAuth(t *testing.T, s *server) {
	login := func() error {
		_, err := s.exec(t.Context(), "--protocol=tcp", "-h"+docker.HostName, "-P"+s.port, "-u"+user, "-e", "SELECT 1")
		return err
	}
	if err := login(); err == nil || !strings.Contains(err.Error(), "secure connection") {
		t.Errorf("login with an empty cache: %v", err)
	}
	s.warm(t)
	if err := login(); err != nil {
		t.Errorf("login with the password cached: %v", err)
	}
	s.take()
}

func testDriver(t *testing.T, s *server, params string) {
	ctx, db := t.Context(), s.open(t, params)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	at := time.Date(2024, 3, 5, 14, 30, 9, 1500000, time.UTC)
	exec("INSERT INTO item (name, price, at) VALUES (?, ?, ?)", "pen", 1.5, at)
	exec("INSERT INTO item (name, price) VALUES (?, ?), (?, ?)", "ink", nil, "pad", -7)
	var name, price string
	if err := db.QueryRowContext(ctx, "SELECT name, price FROM item WHERE id = ?", 1).Scan(&name, &price); err != nil || name != "pen" || price != "1.50" {
		t.Fatal(name, price, err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO item (id) VALUES (?)", 1); err == nil {
		t.Fatal("duplicate key accepted")
	}
	if _, err := db.ExecContext(ctx, "SELECT nope"); err == nil {
		t.Fatal("unknown column accepted")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE item SET price = price + ? WHERE price IS NOT NULL", uint64(1)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	exec("DO 1")

	insert := "INSERT INTO item (name, price, at) VALUES (?, ?, ?)"
	two := "INSERT INTO item (name, price) VALUES (?, ?), (?, ?)"
	one := "SELECT name, price FROM item WHERE id = ?"
	dup := "INSERT INTO item (id) VALUES (?)"
	update := "UPDATE item SET price = price + ? WHERE price IS NOT NULL"
	a := [...]string{" [pen|1.5|2024-03-05 14:30:09.0015]", " [ink|NULL|pad|-7]", " [1]", " [1]", " [1]"}
	if params != "" {
		insert = "INSERT INTO item (name, price, at) VALUES ('pen', 1.5, '2024-03-05 14:30:09.0015')"
		two = "INSERT INTO item (name, price) VALUES ('ink', NULL), ('pad', -7)"
		one = "SELECT name, price FROM item WHERE id = 1"
		dup = "INSERT INTO item (id) VALUES (1)"
		update = "UPDATE item SET price = price + 1 WHERE price IS NOT NULL"
		a = [5]string{}
	}
	s.expect(t,
		insert+a[0]+" -> 1 id=1",
		two+a[1]+" -> 2 id=2",
		one+a[2]+" -> 1",
		dup+a[3]+" -> 0 !1062",
		"SELECT nope -> 0 !1054",
		"START TRANSACTION -> 0 tx",
		update+a[4]+" -> 2 tx",
		"COMMIT -> 0 tx",
		"DO 1 -> 0",
	)
}

func testMulti(t *testing.T, s *server) {
	db := s.open(t, "multiStatements=true")
	rows, err := db.QueryContext(t.Context(), "SELECT 1; SELECT 2 UNION SELECT 3; BEGIN; DELETE FROM item WHERE id > 1000; COMMIT")
	if err != nil {
		t.Fatal(err)
	}
	for more := true; more; more = rows.NextResultSet() {
		for rows.Next() {
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "SELECT 1; SELECT nope"); err == nil {
		t.Fatal("unknown column accepted")
	}
	s.expect(t,
		"SELECT 1; SELECT 2 UNION SELECT 3; BEGIN; DELETE FROM item WHERE id > 1000; COMMIT -> 3 tx",
		"SELECT 1; SELECT nope -> 1 !1054",
	)
}

func testAutocommit(t *testing.T, s *server) {
	db := s.open(t, "autocommit=0")
	for _, query := range []string{"UPDATE item SET price = 0 WHERE id = 1", "COMMIT", "UPDATE item SET price = 1 WHERE id = 1", "ROLLBACK"} {
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	got := s.take()
	want := []string{"SET autocommit = 0 -> 0", "UPDATE item SET price = 0 WHERE id = 1 -> 1 tx", "COMMIT -> 0 tx",
		"UPDATE item SET price = 1 WHERE id = 1 -> 1 tx", "ROLLBACK -> 0 tx"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("saw %q", got)
	}
}

func testLarge(t *testing.T, s *server) {
	s.root(t, "SET GLOBAL max_allowed_packet = 67108864")
	big := strings.Repeat("x", 17<<20)
	for _, params := range []string{"maxAllowedPacket=67108864", "maxAllowedPacket=67108864&interpolateParams=true"} {
		db := s.open(t, params)
		var got string
		if err := db.QueryRowContext(t.Context(), "SELECT ?", big).Scan(&got); err != nil || got != big {
			t.Fatal(len(got), err)
		}
		if _, err := db.ExecContext(t.Context(), "DO 2"); err != nil {
			t.Fatal(err)
		}
	}
	// With a small limit the driver sends the value ahead of the execution.
	db := s.open(t, "maxAllowedPacket=65536")
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT length(?)", strings.Repeat("y", 40000)+"").Scan(&n); err != nil || n != 40000 {
		t.Fatal(n, err)
	}
	s.expect(t,
		"SELECT ? -> 1 truncated", // more than is kept
		"DO 2 -> 0",
		"SELECT '"+big[:92]+" -> 1 truncated",
		"DO 2 -> 0",
		"SELECT length(?) [40000 bytes] -> 1",
	)
}

func testLoad(t *testing.T, s *server) {
	db := s.open(t, "")
	mysql.RegisterReaderHandler("lines", func() io.Reader { return strings.NewReader(strings.Repeat("row\n", 100000)) })
	defer mysql.DeregisterReaderHandler("lines")
	for _, query := range []string{"CREATE TEMPORARY TABLE line (s text)", "LOAD DATA LOCAL INFILE 'Reader::lines' INTO TABLE line", "DO 3"} {
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	s.expect(t, "CREATE TEMPORARY TABLE line (s text) -> 0",
		"LOAD DATA LOCAL INFILE 'Reader::lines' INTO TABLE line -> 100000", "DO 3 -> 0")
}

func testCancel(t *testing.T, s *server) {
	db := s.open(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, err := db.ExecContext(ctx, "DO SLEEP(3)"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	// The driver drops the connection, the server finishes the statement.
	var got []string
	for deadline := time.Now().Add(10 * time.Second); len(got) == 0 && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		got = s.take()
	}
	if len(got) != 1 || !strings.HasPrefix(got[0], "DO SLEEP(3) -> 0") {
		t.Errorf("saw %q", got)
	}
}

// testClient drives the text protocol and server side prepared statements the
// way the command line client does them.
func testClient(t *testing.T, s *server) {
	script := `CREATE TABLE cli (n int);
INSERT INTO cli VALUES (1),(2);
SELECT n FROM cli ORDER BY n;
SELECT nope;
PREPARE p FROM 'SELECT ?';
SET @a = 5;
EXECUTE p USING @a;
USE app;
SHOW TABLES LIKE 'cli';
BEGIN;
DELETE FROM cli;
ROLLBACK;
`
	args := []string{"exec", "-i", "-e", "MYSQL_PWD=" + password, s.container, s.client,
		"--protocol=tcp", "-h" + docker.HostName, "-P" + s.port, "-u" + user, "--force", "-N", "app"}
	cmd := exec.CommandContext(t.Context(), "docker", args...)
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got []string
	for _, line := range s.take() {
		// The client asks a few things of its own.
		if !strings.Contains(line, "@@") && !strings.HasPrefix(line, "select $$") && !strings.Contains(line, "DATABASE()") &&
			!strings.HasPrefix(strings.ToLower(line), "show databases") && !strings.HasPrefix(strings.ToLower(line), "show tables ->") {
			got = append(got, line)
		}
	}
	want := []string{
		"CREATE TABLE cli (n int) -> 0", "INSERT INTO cli VALUES (1),(2) -> 2", "SELECT n FROM cli ORDER BY n -> 2",
		"SELECT nope -> 0 !1054", "PREPARE p FROM 'SELECT ?' -> 0", "SET @a = 5 -> 0", "EXECUTE p USING @a -> 1",
		"SHOW TABLES LIKE 'cli' -> 1", "BEGIN -> 0 tx", "DELETE FROM cli -> 2 tx", "ROLLBACK -> 0 tx",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("saw\n  %s\noutput:\n%s", strings.Join(got, "\n  "), out)
	}
}

func BenchmarkRoundTrip(b *testing.B) {
	for _, f := range flavors {
		b.Run(f.name, func(b *testing.B) {
			s := startServer(b, f)
			s.warm(b)
			for _, target := range []struct{ name, dsn string }{{"direct", s.direct}, {"proxied", s.proxied}} {
				b.Run(target.name, func(b *testing.B) {
					db, err := sql.Open("mysql", target.dsn+"?interpolateParams=true")
					if err != nil {
						b.Fatal(err)
					}
					defer func() { _ = db.Close() }()
					for b.Loop() {
						var n int
						if err := db.QueryRowContext(b.Context(), "SELECT ?", 1).Scan(&n); err != nil {
							b.Fatal(err)
						}
						s.take()
					}
				})
			}
		})
	}
}
