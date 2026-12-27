package project

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/config"
)

var (
	nodeServes = regexp.MustCompile(`"(express|fastify|koa|@nestjs/core|@hapi/hapi|hono|@hono/node-server|restify|polka)"`)
	nodeEnv    = regexp.MustCompile(`process\.env(?:\.([A-Z][A-Z0-9_]+)|\[['"]([A-Z][A-Z0-9_]+)['"]\])`)
	nodeListen = regexp.MustCompile(`\.listen\(|createServer\(`)
)

func detectNode(dir string) (*Project, error) {
	if !exists(dir, "package.json") {
		return nil, nil
	}
	text := readFile(dir, "package.json")
	var pkg struct {
		Main         string            `json:"main"`
		Scripts      map[string]string `json:"scripts"`
		Dependencies map[string]string `json:"dependencies"`
	}
	if json.Unmarshal([]byte(text), &pkg) != nil {
		return nil, nil
	}
	source := sources([]string{dir}, true, ".js", ".mjs", ".cjs", ".ts")
	if !nodeServes.MatchString(text) && !nodeListen.MatchString(source) {
		return nil, nil
	}

	p := &Project{Language: "Node.js"}
	manager, install := "npm", "npm install --no-audit --no-fund"
	switch {
	case exists(dir, "pnpm-lock.yaml"):
		manager, install = "pnpm", "pnpm install --frozen-lockfile"
	case exists(dir, "yarn.lock"):
		manager, install = "yarn", "yarn install --frozen-lockfile"
	case exists(dir, "package-lock.json"):
		install = "npm ci --no-audit --no-fund"
	}
	p.Build = install
	if pkg.Scripts["build"] != "" {
		p.Build += " && " + manager + " run build"
	}
	for _, script := range []string{"start:prod", "start", "serve"} {
		if pkg.Scripts[script] != "" {
			p.Starts = append(p.Starts, manager+" run "+script)
		}
	}
	for _, file := range []string{pkg.Main, "server.js", "index.js", "app.js", "src/server.js", "src/index.js", "src/app.js"} {
		if file != "" && exists(dir, file) {
			p.Starts = append(p.Starts, "node "+file)
			break
		}
	}
	if len(p.Starts) == 0 {
		return nil, nil
	}
	p.read(source)

	has := func(names ...string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return pkg.Dependencies[n] != "" })
	}
	prisma := readFile(dir, "prisma", "schema.prisma")
	names := append(firstGroups(nodeEnv, source), firstGroups(regexp.MustCompile(`env\("([A-Z][A-Z0-9_]+)"\)`), prisma)...)
	usesPostgres := has("pg", "postgres", "pg-promise", "@vercel/postgres") || strings.Contains(prisma, `"postgresql"`)
	p.setEnv(names, usesPostgres)
	if usesPostgres {
		p.Postgres = &Postgres{Setups: scriptSetups(dir, manager, pkg.Scripts, prisma != "")}
	}
	return p, nil
}

func scriptSetups(dir, manager string, scripts map[string]string, prisma bool) (out [][]config.Step) {
	if prisma {
		out = append(out, []config.Step{{Run: "npx prisma migrate deploy"}}, []config.Step{{Run: "npx prisma db push --skip-generate"}})
	}
	for _, name := range []string{"migrate", "db:migrate", "migrate:up", "migration:run", "migrate:deploy", "db:push"} {
		if scripts[name] != "" {
			out = append(out, []config.Step{{Run: manager + " run " + name}})
		}
	}
	return append(append(out, sqlSetups(dir)...), []config.Step{})
}

var (
	pyEnv     = regexp.MustCompile(`(?:os\.environ(?:\.get)?[\[(]|os\.getenv\(|\bconfig\(|\benv(?:\.[a-z]+)?\()\s*['"]([A-Z][A-Z0-9_]+)['"]`)
	pyFastAPI = regexp.MustCompile(`(?m)^(\w+)\s*(?::\s*FastAPI\s*)?=\s*(?:FastAPI|Starlette)\(`)
	pyFlask   = regexp.MustCompile(`(?m)^(\w+)\s*=\s*Flask\(|def (create_app)\(`)
)

func detectPython(dir string) (*Project, error) {
	requirements, pyproject := readFile(dir, "requirements.txt"), readFile(dir, "pyproject.toml")
	if requirements == "" && pyproject == "" {
		return nil, nil
	}
	p := &Project{Language: "Python"}
	run := ".venv/bin/"
	switch {
	case exists(dir, "uv.lock"):
		p.Build = "uv sync --frozen"
	case requirements != "":
		p.Build = "python3 -m venv .venv && .venv/bin/pip install -q -r requirements.txt"
	default:
		p.Build = "python3 -m venv .venv && .venv/bin/pip install -q ."
	}

	const port = "{{ service.port }}"
	if exists(dir, "manage.py") {
		p.Starts = []string{run + "python manage.py runserver --noreload 127.0.0.1:" + port}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.py"))
	for _, pattern := range []string{"*/*.py", "*/*/*.py"} {
		more, _ := filepath.Glob(filepath.Join(dir, pattern))
		files = append(files, more...)
	}
	for _, file := range files {
		rel, err := filepath.Rel(dir, file)
		if err != nil || skipDir(strings.Split(filepath.ToSlash(rel), "/")[0]) || len(p.Starts) > 0 {
			continue
		}
		module := strings.ReplaceAll(strings.TrimSuffix(filepath.ToSlash(rel), ".py"), "/", ".")
		text := readFile(file)
		if m := pyFastAPI.FindStringSubmatch(text); m != nil {
			p.Starts = append(p.Starts, run+"uvicorn "+module+":"+m[1]+" --port "+port)
		} else if pyFlask.MatchString(text) {
			p.Starts = append(p.Starts, run+"flask --app "+module+" run --port "+port)
		}
	}
	if len(p.Starts) == 0 {
		return nil, nil
	}
	source := sources([]string{dir}, true, ".py")
	p.read(source)

	usesPostgres := regexp.MustCompile(`(?i)psycopg|asyncpg|pg8000`).MatchString(requirements + pyproject)
	p.setEnv(firstGroups(pyEnv, source), usesPostgres)
	if usesPostgres {
		var setups [][]config.Step
		if exists(dir, "alembic.ini") {
			setups = append(setups, []config.Step{{Run: run + "alembic upgrade head"}})
		}
		if exists(dir, "manage.py") {
			setups = append(setups, []config.Step{{Run: run + "python manage.py migrate"}})
		}
		p.Postgres = &Postgres{Setups: append(append(setups, sqlSetups(dir)...), []config.Step{})}
	}
	return p, nil
}

var exposed = regexp.MustCompile(`(?mi)^EXPOSE\s+(\d+)`)

func detectDocker(dir string) (*Project, error) {
	m := exposed.FindStringSubmatch(readFile(dir, "Dockerfile"))
	if m == nil {
		return nil, nil
	}
	port, err := strconv.Atoi(m[1])
	if err != nil {
		return nil, nil //nolint:nilerr // too large to be a port
	}
	p := &Project{Language: "Docker", Dockerfile: "Dockerfile", Port: port}
	p.Notes = append(p.Notes, "the language is unknown, so environment variables and databases have to be added by hand")
	return p, nil
}
