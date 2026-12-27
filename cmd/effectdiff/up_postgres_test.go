//go:build unix

package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The same answer with one query per order instead of a join.
const queryPerOrder = `
func list(ctx context.Context, db *pgxpool.Pool) ([]order, error) {
	rows, err := db.Query(ctx, "SELECT id, NULL::text[] FROM orders ORDER BY id")
	if err != nil {
		return nil, err
	}
	orders, err := pgx.CollectRows(rows, pgx.RowToStructByPos[order])
	for i := range orders {
		if err := db.QueryRow(ctx, "SELECT array_agg(sku ORDER BY id) FROM items WHERE order_id = $1", orders[i].ID).Scan(&orders[i].Items); err != nil {
			return nil, err
		}
	}
	return orders, err
}
`

func newPostgresProject(t *testing.T) testProject {
	t.Helper()
	if os.Getenv(dockerEnv) == "" {
		t.Skipf("set %s=1 to run tests that need Docker", dockerEnv)
	}
	p := testProject{t, t.TempDir(), t.TempDir()}
	copyFile := func(from, to string) string {
		data, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		p.write(to, string(data))
		return string(data)
	}
	source := copyFile("../../examples/go-postgres/main.go", "main.go")
	copyFile("../../examples/go-postgres/schema.sql", "schema.sql")
	config := copyFile("../../examples/go-postgres/effectdiff.yaml", "effectdiff.yaml")
	copyFile("../../go.mod", "go.mod")
	copyFile("../../go.sum", "go.sum")
	p.write("effectdiff.yaml", strings.Replace(config, "version: 17", "version: 17-alpine", 1))
	p.git("init", "-q", "-b", "main")
	p.commit()
	before, _, _ := strings.Cut(source, "func list(")
	p.write("main.go", before+queryPerOrder)
	return p
}

// queriesOf starts both versions, asks each for the orders once and returns the
// statements they ran for it.
func (p testProject) queriesOf(sig syscall.Signal) map[string][]string {
	p.t.Helper()
	cmd, stderr := p.command("--queries")
	out, err := cmd.StdoutPipe()
	if err != nil {
		p.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { _ = cmd.Process.Kill() })

	lines := make(chan string)
	go func() {
		defer close(lines)
		for s := bufio.NewScanner(out); s.Scan(); {
			lines <- s.Text()
		}
	}()
	var urls []string
	for line := range lines {
		if f := strings.Fields(line); strings.HasPrefix(f[1], "http://") {
			if urls = append(urls, f[1]); len(urls) == 2 {
				break
			}
		}
	}
	if len(urls) != 2 {
		_ = cmd.Wait()
		p.t.Fatalf("services did not start:\n%s", stderr)
	}
	answers := make(chan [2]string, 1)
	go func() { answers <- [2]string{get(p.t, urls[0]+"/orders"), get(p.t, urls[1]+"/orders")} }()

	seen := map[string][]string{}
	for quiet := time.NewTimer(10 * time.Second); ; {
		select {
		case line := <-lines:
			if f := strings.Fields(line); strings.Contains(line, "FROM") {
				seen[f[0]] = append(seen[f[0]], strings.Join(f[2:], " "))
			}
			continue
		case a := <-answers:
			if a[0] != a[1] || !strings.Contains(a[0], "SKU-3-2") {
				p.t.Errorf("answers differ:\n%s%s", a[0], a[1])
			}
			quiet.Reset(300 * time.Millisecond)
			continue
		case <-quiet.C:
		}
		break
	}
	_ = cmd.Process.Signal(sig)
	for range lines { //nolint:revive // drain until the process is gone
	}
	_ = cmd.Wait()
	p.nothingLeft(urls...)
	return seen
}

func (p testProject) checkQueries(seen map[string][]string) {
	p.t.Helper()
	if len(seen["base"]) != 1 || len(seen["head"]) != 4 {
		p.t.Errorf("base ran %d queries, head %d, want 1 and 4:\n%v", len(seen["base"]), len(seen["head"]), seen)
	}
}

func TestUpShowsQueries(t *testing.T) {
	t.Parallel()
	p := newPostgresProject(t)
	p.checkQueries(p.queriesOf(syscall.SIGINT))
}

func TestUpShowsQueriesFromAContainer(t *testing.T) {
	t.Parallel()
	p := newPostgresProject(t)
	config, err := os.ReadFile(filepath.Join(p.dir, "effectdiff.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	inContainer := strings.Replace(string(config), "  build: go build -o bin/example .\n  start: ./bin/example\n", "  dockerfile: Dockerfile\n  port: 8080\n", 1)
	changed, err := os.ReadFile(filepath.Join(p.dir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	p.git("checkout", "-q", "main.go")
	p.write("effectdiff.yaml", inContainer)
	p.write("Dockerfile", "FROM scratch\nCOPY example /example\nCMD [\"/example\"]\n")
	p.build()
	p.commit()
	p.write("main.go", string(changed))
	p.build()
	p.checkQueries(p.queriesOf(syscall.SIGKILL))
}
