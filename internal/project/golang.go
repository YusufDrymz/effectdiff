package project

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

var (
	goServes = regexp.MustCompile(`ListenAndServe|\.Listen\(|http\.Serve\(|echo\.New\(|gin\.(New|Default)\(|fiber\.New\(|\.Run\(":`)
	goEnv    = regexp.MustCompile("(?:Getenv|LookupEnv|[eE]nv[A-Za-z]*|[gG]etEnv[A-Za-z]*|BindEnv)\\(\\s*\"([A-Z][A-Z0-9_]+)\"|env(?:config)?:\"([A-Z][A-Z0-9_]+)")
)

func detectGo(dir string) (*Project, error) {
	if !exists(dir, "go.mod") {
		return nil, nil
	}
	// go list prints paths below the directory it runs in, so that one is resolved.
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	if root, err = filepath.Abs(root); err != nil {
		return nil, err
	}
	list := func(args ...string) ([]string, error) {
		cmd := exec.Command("go", append([]string{"list"}, args...)...)
		cmd.Dir = root
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return strings.Fields(string(out)), nil
	}
	mains, err := list("-e", "-f", `{{if eq .Name "main"}}{{.Dir}}{{end}}`, "./...")
	if err != nil {
		return nil, err
	}

	type candidate struct {
		dir, source string
		score       int
	}
	var candidates []candidate
	for _, m := range mains {
		packages, err := list("-e", "-deps", "-f", `{{if not .Standard}}{{.Dir}}{{end}}`, m)
		if err != nil {
			return nil, err
		}
		packages = slices.DeleteFunc(packages, func(d string) bool { return d != root && !strings.HasPrefix(d, root+string(filepath.Separator)) })
		c := candidate{dir: m, source: sources(packages, false, ".go")}
		if !goServes.MatchString(c.source) {
			continue
		}
		c.score = goScore(m, root)
		if goServes.MatchString(sources([]string{m}, false, ".go")) {
			c.score += 2
		}
		candidates = append(candidates, c)
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int { return b.score - a.score })
	best := candidates[0]
	rel, err := filepath.Rel(root, best.dir)
	if err != nil {
		return nil, err
	}

	p := &Project{Language: "Go", Build: "go build -o bin/service ./" + filepath.ToSlash(rel), Starts: []string{"./bin/service"}}
	if len(candidates) > 1 {
		p.Notes = append(p.Notes, i18n.F(i18n.T().Init.ManyPrograms, "n", len(candidates), "path", filepath.ToSlash(rel)))
	}
	for _, sub := range []string{"serve", "server", "api", "http", "start"} {
		if strings.Contains(best.source, `case "`+sub+`"`) || regexp.MustCompile(`Use:\s*"`+sub+`[" ]`).MatchString(best.source) {
			p.Starts = append([]string{"./bin/service " + sub}, p.Starts...)
			break
		}
	}
	p.read(best.source)

	mod := readFile(dir, "go.mod")
	usesPostgres := regexp.MustCompile(`jackc/pgx|lib/pq|gorm.io/driver/postgres|uptrace/bun`).MatchString(mod)
	p.setEnv(firstGroups(goEnv, best.source), usesPostgres)
	if !usesPostgres {
		return p, nil
	}
	files := sqlSetups(dir)
	var setups [][]config.Step
	if strings.Contains(best.source, `case "migrate"`) || regexp.MustCompile(`Use:\s*"migrate`).MatchString(best.source) {
		setups = append(setups, []config.Step{{Run: "./bin/service migrate"}}, []config.Step{{Run: "./bin/service migrate up"}})
	}
	if regexp.MustCompile(`(?m)^//go:embed .*\.sql|AutoMigrate\(`).MatchString(best.source) || len(files) == 0 {
		setups = append([][]config.Step{{}}, setups...) // most likely migrates itself
	} else {
		setups = append(setups, files...)
		files = [][]config.Step{{}}
	}
	p.Postgres = &Postgres{Setups: append(setups, files...)}
	return p, nil
}

func goScore(dir, root string) int {
	name := strings.ToLower(filepath.Base(dir))
	switch {
	case strings.Contains(filepath.ToSlash(dir), "/example"):
		return -5
	case slices.Contains([]string{"api", "server", "http", "web", "backend", "service"}, name):
		return 5
	case dir == root || name == strings.ToLower(filepath.Base(root)):
		return 4
	case strings.Contains(name, "api") || strings.Contains(name, "server"):
		return 3
	case regexp.MustCompile(`worker|cron|job|migrat|seed|mock|fake|cli|tool|gen|load|test`).MatchString(name):
		return -3
	}
	return 0
}
