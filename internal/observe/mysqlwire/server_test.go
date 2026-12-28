package mysqlwire_test

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/observe/mysqlwire"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == cleanup.WatchdogArg {
		_ = cleanup.Watch(os.Stdin)
		return
	}
	os.Exit(m.Run())
}

const (
	password = "effectdiff"
	user     = "app"
)

type flavor struct {
	name, image, client, envPrefix string
}

var flavors = []flavor{
	{"mysql", "mysql:8.4", "mysql", "MYSQL"},
	{"mariadb", "mariadb:11", "mariadb", "MARIADB"},
}

type server struct {
	flavor
	container, direct, proxied, port string

	mu   sync.Mutex
	log  []mysqlwire.Query
	errs []error
}

func startServer(tb testing.TB, f flavor) *server {
	tb.Helper()
	if os.Getenv("EFFECTDIFF_TEST_DOCKER") == "" {
		tb.Skip("set EFFECTDIFF_TEST_DOCKER=1 to run tests that need Docker")
	}
	ctx := tb.Context()
	reg, err := cleanup.New()
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := reg.Close(); err != nil {
			tb.Error(err)
		}
	})
	s := &server{flavor: f, container: "effectdiff-mysqlwire-base-" + f.name}
	if err := docker.Pull(ctx, f.image, nil); err != nil {
		tb.Fatal(err)
	}
	err = docker.Start(ctx, reg, docker.Container{
		RunID: "mysqlwire", Name: s.container, Image: f.image, Port: 3306,
		Env: []string{f.envPrefix + "_ROOT_PASSWORD=" + password, f.envPrefix + "_DATABASE=app"},
	})
	if err != nil {
		tb.Fatal(err)
	}
	addr, err := docker.Address(ctx, s.container, 3306)
	if err != nil {
		tb.Fatal(err)
	}
	// Over TCP, because during initialization the server only has a socket.
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(500 * time.Millisecond) {
		if _, err = s.exec(ctx, "--protocol=tcp", "-h127.0.0.1", "-uroot", "-e", "SELECT 1"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			tb.Fatal(err)
		}
	}
	s.root(tb, "CREATE USER "+user+" IDENTIFIED BY '"+password+"'; GRANT ALL ON app.* TO "+user+"; SET GLOBAL local_infile = 1")

	l, err := docker.Listen(ctx)
	if err != nil {
		tb.Fatal(err)
	}
	p := &mysqlwire.Proxy{
		Upstream: addr,
		OnQuery: func(q mysqlwire.Query) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.log = append(s.log, q)
		},
		OnError: func(err error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.errs = append(s.errs, err)
		},
	}
	go p.Serve(l)
	tb.Cleanup(func() {
		_ = l.Close()
		p.Close()
		for _, err := range s.errs {
			tb.Errorf("proxy: %v", err)
		}
	})
	dsn := func(addr string) string { return user + ":" + password + "@tcp(" + addr + ")/app" }
	s.direct, s.proxied = dsn(addr), dsn(l.Addr().String())
	_, s.port, _ = net.SplitHostPort(l.Addr().String())
	return s
}

// exec runs the command line client of the image.
func (s *server) exec(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", append([]string{"exec", "-i", "-e", "MYSQL_PWD=" + password, s.container, s.client}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, out)
	}
	return string(out), nil
}

func (s *server) root(tb testing.TB, statements string) {
	tb.Helper()
	if _, err := s.exec(tb.Context(), "-uroot", "-e", statements); err != nil {
		tb.Fatal(err)
	}
}

// warm logs in once over the socket, which fills the password cache of MySQL.
func (s *server) warm(tb testing.TB) {
	tb.Helper()
	if _, err := s.exec(tb.Context(), "--protocol=socket", "-u"+user, "-e", "SELECT 1"); err != nil {
		tb.Fatal(err)
	}
}

func (s *server) open(t *testing.T, params string) *sql.DB {
	t.Helper()
	db, err := sql.Open("mysql", s.proxied+"?"+params)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// take returns what was seen since the last call.
func (s *server) take() (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, q := range s.log {
		line := q.SQL
		if len(line) > 100 {
			line = line[:100]
		}
		if len(q.Params) > 0 {
			var p []string
			for _, v := range q.Params {
				switch {
				case v.Null:
					p = append(p, "NULL")
				case len(v.Text) > 40:
					p = append(p, fmt.Sprintf("%d bytes", len(v.Text)))
				default:
					p = append(p, v.Text)
				}
			}
			line += " [" + strings.Join(p, "|") + "]"
		}
		line += fmt.Sprintf(" -> %d", q.Rows)
		if q.InsertID > 0 {
			line += fmt.Sprintf(" id=%d", q.InsertID)
		}
		if q.Tx > 0 {
			line += " tx"
		}
		if q.Code != "" {
			line += " !" + q.Code
		}
		if q.Aborted {
			line += " aborted"
		}
		if q.Truncated {
			line += " truncated"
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
