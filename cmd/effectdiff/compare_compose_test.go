//go:build unix

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

const shopService = `package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

func main() {
	db, err := pgxpool.New(context.Background(), os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	opts, err := redis.ParseURL(os.Getenv("REDIS_URL"))
	if err != nil {
		log.Fatal(err)
	}
	cache := redis.NewClient(opts)
	http.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		conn, err := net.Dial("tcp", os.Getenv("CACHE_ADDR"))
		if err != nil || db.Ping(r.Context()) != nil || cache.Ping(r.Context()).Err() != nil {
			w.WriteHeader(503)
			return
		}
		conn.Close()
	})
	http.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
		var id int
		if err := db.QueryRow(r.Context(), "INSERT INTO orders DEFAULT VALUES RETURNING id").Scan(&id); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		db.Exec(r.Context(), "INSERT INTO items (order_id) VALUES ($1)", id)
		cache.Set(r.Context(), fmt.Sprintf("order:%d", id), "new", 0)
		fmt.Fprintf(w, "{\"id\":%d}", id)
	})
	log.Fatal(http.ListenAndServe(":"+os.Getenv("PORT"), nil))
}
`

const (
	shopTrigger = "CREATE TRIGGER audit AFTER INSERT ON orders FOR EACH ROW EXECUTE FUNCTION audit();\n"
	shopSchema  = `CREATE TABLE orders (id serial PRIMARY KEY);
CREATE TABLE items (id serial PRIMARY KEY, order_id int REFERENCES orders);
CREATE TABLE audit (id serial PRIMARY KEY, order_id int);
CREATE FUNCTION audit() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN INSERT INTO audit (order_id) VALUES (NEW.id); RETURN NEW; END';
` + shopTrigger
	shopCompose = `name: effectdiff
services:
  db:
    image: postgres:17
    environment: {POSTGRES_USER: shop, POSTGRES_PASSWORD: "p@ss:word", POSTGRES_DB: store}
    volumes:
      - data:/var/lib/postgresql/data
      - ./init.sql:/docker-entrypoint-initdb.d/init.sql:ro
    healthcheck: {test: [CMD, pg_isready, -h, 127.0.0.1, -U, shop, -d, store], interval: 1s, retries: 60}
  cache:
    image: redis:8
    command: redis-server --requirepass hunter2
  api:
    image: effectdiff-test-image-that-does-not-exist
    depends_on: [db, cache]
volumes:
  data: {}
`
	shopConfig = `compose: {file: compose.yaml, without: [api]}
service:
  build: go build -o bin/example .
  start: ./bin/example
  ready: /healthz
  env:
    DATABASE_URL: "{{ postgres.main.url }}"
    REDIS_URL: "{{ redis.main.url }}"
    CACHE_ADDR: "{{ compose.cache.6379 }}"
dependencies:
  postgres.main: {compose: db, setup: ["pwd >> '%s'"]}
  redis.main: {compose: cache}
scenarios: [order.yaml]
`
)

func TestCompareCompose(t *testing.T) {
	if os.Getenv(dockerEnv) == "" {
		t.Skipf("set %s=1 to run tests that need Docker", dockerEnv)
	}
	p := testProject{t, t.TempDir(), t.TempDir()}
	// Setup runs in the checkout, whose path has the id of the run.
	ran := filepath.Join(t.TempDir(), "ran")
	for name, content := range map[string]string{
		"main.go": shopService, "init.sql": shopSchema, "compose.yaml": shopCompose, "effectdiff.yaml": fmt.Sprintf(shopConfig, ran),
		"order.yaml": "name: orders\nsteps:\n  - request: POST /orders\n  - request: POST /orders\n",
	} {
		p.write(name, content)
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		p.write(name, string(data))
	}
	p.git("init", "-q", "-b", "main")
	p.commit()

	// The project of the user, running from the same file.
	project := fmt.Sprintf("effectdiff-usertest-%d", os.Getpid())
	user := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("docker", append([]string{"compose", "-p", project, "-f", "compose.yaml"}, args...)...)
		cmd.Dir = p.dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("docker compose %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	t.Cleanup(func() { user("down", "-v") })
	user("up", "-d", "--wait", "db", "cache")
	count := func() string {
		return user("exec", "-T", "db", "psql", "-U", "shop", "-d", "store", "-At", "-c", "SELECT count(*) FROM orders")
	}
	containers := func() string {
		return user("ps", "-a", "--format", "{{.ID}} {{.State}}")
	}
	before, rows := containers(), count()

	tests := []struct {
		name, file, old string
		want            []finding.Kind // without info
	}{
		{"no change", "main.go", "", nil},
		{"lost write", "main.go", `		db.Exec(r.Context(), "INSERT INTO items (order_id) VALUES ($1)", id)` + "\n", []finding.Kind{finding.WriteLost, finding.WriteLost}},
		{"missing trigger", "init.sql", shopTrigger, []finding.Kind{finding.WriteLost, finding.WriteLost}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p.t = t
			p.git("checkout", "-q", ".")
			if tt.old != "" {
				data, err := os.ReadFile(p.dir + "/" + tt.file)
				if err != nil {
					t.Fatal(err)
				}
				p.write(tt.file, strings.Replace(string(data), tt.old, "", 1))
			}
			r, _ := p.compare()
			var got []finding.Kind
			for _, f := range r.Findings {
				if f.Severity != finding.Info {
					got = append(got, f.Kind)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) || len(r.Unstable) > 0 || len(r.Warnings) > 0 {
				for _, f := range append(r.Findings, r.Unstable...) {
					t.Logf("%s request %d: %s", f.Severity, f.Step, f.Text())
				}
				t.Errorf("found %v, want %v, warnings %q", got, tt.want, r.Warnings)
			}
		})
	}
	p.t = t

	data, err := os.ReadFile(ran)
	if err != nil {
		t.Fatal(err)
	}
	runs := regexp.MustCompile(`effectdiff-([0-9a-f]{12})/`).FindAllStringSubmatch(string(data), -1)
	if len(runs) == 0 {
		t.Fatalf("no run id in %q", data)
	}
	for _, run := range runs {
		for _, kind := range [][]string{{"ps", "-a", "-q"}, {"volume", "ls", "-q"}, {"network", "ls", "-q"}, {"image", "ls", "-q"}} {
			out, err := exec.Command("docker", append(kind, "--filter", "label=effectdiff.run="+run[1])...).Output()
			if err != nil || len(out) > 0 {
				t.Errorf("run %s left behind (docker %s): %s %v", run[1], kind[0], out, err)
			}
		}
	}
	if after, now := containers(), count(); after != before || now != rows {
		t.Errorf("the project of the user changed: %q with %s orders, was %q with %s", after, now, before, rows)
	}
}
