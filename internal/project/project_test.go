package project

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/config"
)

func write(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const goMain = `package main

import (
	"net/http"
	"os"

	"example/web"
)

func main() {
	switch os.Args[1] {
	case "serve":
	case "migrate":
	}
	_ = os.Getenv("DATABASE_URL") + os.Getenv("HTTP_ADDR") + os.Getenv("STRIPE_API_KEY") + os.Getenv("SESSION_SECRET") + os.Getenv("LOG_LEVEL")
	web.Routes()
	_ = http.ListenAndServe(os.Getenv("HTTP_ADDR"), nil)
}
`

func TestDetectGoInASubdirectory(t *testing.T) {
	dir := write(t, map[string]string{
		"frontend/package.json":       `{"scripts":{"start":"vite"},"dependencies":{"react":"1"}}`,
		"backend/go.mod":              "module example\n\ngo 1.24\n\n// jackc/pgx\n",
		"backend/cmd/api/main.go":     goMain,
		"backend/cmd/worker/main.go":  "package main\n\nimport \"net/http\"\n\nfunc main() { _ = http.ListenAndServe(\":1\", nil) }\n",
		"backend/web/web.go":          "package web\n\nfunc Routes() {\n\tg := e.Group(\"/api\")\n\tg.GET(\"/orders\", nil)\n\tg.GET(\"/orders/:id\", nil)\n\tg.GET(\"/logout\", nil)\n\te.GET(\"/healthz\", nil)\n}\n",
		"backend/other/unused.go":     "package other\n\nimport \"os\"\n\nvar _ = os.Getenv(\"UNUSED_TOKEN\")\n",
		"backend/migrations/001.sql":  "-- +goose Up\nCREATE TABLE a (b int);\n",
		"deploy/docker-compose.yml":   "services:\n  metrics: {image: \"prometheuscommunity/postgres-exporter:v1\"}\n  db: {image: \"postgres:16.3-alpine@sha256:abc\"}\n",
		"node_modules/x/package.json": `{}`,
	})
	p, err := Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p.Dir != filepath.Join(dir, "backend") || p.Build != "go build -o bin/service ./cmd/api" || p.Starts[0] != "./bin/service serve" {
		t.Errorf("project = %+v", p)
	}
	want := map[string]string{
		"DATABASE_URL": "{{ postgres.main.url }}", "HTTP_ADDR": ":{{ service.port }}", "STRIPE_API_KEY": "", "SESSION_SECRET": Placeholder("SESSION_SECRET"),
	}
	got := map[string]string{}
	for _, v := range p.Env {
		got[v.Name] = v.Value
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("env = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(p.Routes, []string{"/orders"}) || !reflect.DeepEqual(p.Ready, []string{"/healthz"}) || !reflect.DeepEqual(p.Prefixes, []string{"/api"}) {
		t.Errorf("routes = %v, ready = %v, prefixes = %v", p.Routes, p.Ready, p.Prefixes)
	}
	if p.Postgres.Version != "16.3-alpine" || p.Postgres.Guessed {
		t.Errorf("postgres = %+v", p.Postgres)
	}
	if first := p.Postgres.Setups[0]; len(first) != 1 || first[0].Run != "./bin/service migrate" {
		t.Errorf("first setup = %+v", first)
	}
}

func TestDetectNode(t *testing.T) {
	p, err := Detect(write(t, map[string]string{
		"package.json":         `{"scripts":{"build":"tsc","start":"node dist/index.js"},"dependencies":{"fastify":"5","@prisma/client":"6"}}`,
		"pnpm-lock.yaml":       "",
		"prisma/schema.prisma": `datasource db { provider = "postgresql" url = env("DATABASE_URL") }`,
		"src/index.ts":         "app.get('/health', x); app.get('/users', x); app.listen(process.env.APP_PORT); process.env['STRIPE_API_KEY']",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if p.Build != "pnpm install --frozen-lockfile && pnpm run build" || p.Starts[0] != "pnpm run start" {
		t.Errorf("project = %+v", p)
	}
	if p.Postgres == nil || !p.Postgres.Guessed || p.Postgres.Setups[0][0].Run != "npx prisma migrate deploy" {
		t.Errorf("postgres = %+v", p.Postgres)
	}
	if len(p.Env) != 3 {
		t.Errorf("env = %+v", p.Env)
	}
}

func TestDetectPython(t *testing.T) {
	for name, tt := range map[string]struct {
		files map[string]string
		start string
		setup config.Step
	}{
		"fastapi": {map[string]string{
			"requirements.txt": "fastapi\nasyncpg\n", "app/main.py": "api = FastAPI()\n", "alembic.ini": "",
		}, ".venv/bin/uvicorn app.main:api --port {{ service.port }}", config.Step{Run: ".venv/bin/alembic upgrade head"}},
		"flask": {map[string]string{
			"pyproject.toml": "dependencies = ['flask', 'psycopg2']\n", "web.py": "def create_app():\n", "sql/schema.sql": "create table x (y int);",
		}, ".venv/bin/flask --app web run --port {{ service.port }}", config.Step{SQL: "sql/schema.sql"}},
		"django": {map[string]string{
			"requirements.txt": "django\npsycopg\n", "manage.py": "",
		}, ".venv/bin/python manage.py runserver --noreload 127.0.0.1:{{ service.port }}", config.Step{Run: ".venv/bin/python manage.py migrate"}},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := Detect(write(t, tt.files))
			if err != nil {
				t.Fatal(err)
			}
			if p.Starts[0] != tt.start || p.Postgres.Setups[0][0] != tt.setup {
				t.Errorf("start = %q, setup = %+v", p.Starts[0], p.Postgres.Setups[0])
			}
		})
	}
}

func TestDetectDockerAndNothing(t *testing.T) {
	p, err := Detect(write(t, map[string]string{"Dockerfile": "FROM ruby\nEXPOSE 3000\n"}))
	if err != nil || p.Port != 3000 || len(p.Notes) == 0 {
		t.Errorf("project = %+v, err = %v", p, err)
	}
	if _, err := Detect(write(t, map[string]string{"README.md": "hello"})); err == nil {
		t.Error("found a service in an empty project")
	}
}

func TestSQLSetups(t *testing.T) {
	const table = "CREATE TABLE a (b int);"
	for name, tt := range map[string]struct {
		files map[string]string
		want  config.Step
	}{
		"golang-migrate": {map[string]string{"db/1_a.up.sql": table, "db/1_a.down.sql": "DROP TABLE a"}, config.Step{SQL: "db/*.up.sql"}},
		"numbered":       {map[string]string{"m/001_a.sql": table, "m/002_b.sql": table}, config.Step{SQL: "m/*.sql"}},
		"one of many":    {map[string]string{"sql/seed.sql": table, "migrations/001.sql": table}, config.Step{SQL: "migrations/001.sql"}},
		"dbmate":         {map[string]string{"db/1.sql": "-- migrate:up\n" + table}, config.Step{Run: `dbmate --no-dump-schema -d db -u "{{ postgres.main.url }}" up`}},
	} {
		if got := sqlSetups(write(t, tt.files)); len(got) == 0 || got[0][0] != tt.want {
			t.Errorf("%s: %+v, want %+v", name, got, tt.want)
		}
	}
}

// Whatever is chosen, the result has to be a valid config.
func TestRenderIsValid(t *testing.T) {
	p := &Project{
		Build: `echo "a: b" && make`, Env: []Var{{"A", "", "note"}, {"B", ":{{ service.port }}", ""}, {"C", "{{ postgres.main.url }}", ""}, {"D", "yes", ""}},
		Postgres: &Postgres{Version: "17", Guessed: true},
	}
	text := p.Render(Choice{Start: "./x # y", Ready: "/ok", Extra: []Var{{"E", "#1: 'x'", "placeholder"}}, Setup: []config.Step{{Run: `a "{{ postgres.main.url }}" up`}, {SQL: "m/*.sql"}}})
	cfg, err := config.Parse("f", []byte(text))
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	if cfg.Service.Build != p.Build || cfg.Service.Start != "./x # y" || cfg.Service.Env["D"] != "yes" || cfg.Service.Env["E"] != "#1: 'x'" || len(cfg.Dependencies["postgres.main"].Setup) != 2 {
		t.Errorf("config = %+v\n%s", cfg, text)
	}
	docker := &Project{Dockerfile: "Dockerfile", Port: 80, Postgres: &Postgres{Image: "postgis/postgis:17-3.5"}}
	if _, err := config.Parse("f", []byte(docker.Render(Choice{}))); err != nil {
		t.Error(err)
	}
	if s := RenderScenario([]string{"/a", "/b?c=d: e"}); !strings.Contains(s, "GET /a") {
		t.Error(s)
	}
}
