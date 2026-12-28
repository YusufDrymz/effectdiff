// Package project looks at a repository and guesses how its service is built,
// started and connected. The guesses are candidates, "init" tries them out.
package project

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

// Project is a service that was found.
type Project struct {
	Dir      string // where the config file goes
	Language string
	Build    string
	Starts   []string // best guess first
	// Instead of Build and Starts
	Dockerfile string
	Port       int

	Env      []Var
	Postgres *Postgres
	Ready    []string // paths that look like health checks
	Routes   []string // GET routes without parameters
	Prefixes []string // of route groups, a route can be below one or two
	Notes    []string // what could not be taken care of
}

// Var is an environment variable for the config.
type Var struct {
	Name, Value string
	Comment     string
}

// Postgres describes the database.
type Postgres struct {
	Version string // or Image
	Image   string
	Guessed bool            // no compose file named the version
	Setups  [][]config.Step // best guess first, an empty one means the service migrates itself
}

// ErrNothing means no service was found.
var ErrNothing error = nothing{}

type nothing struct{}

func (nothing) Error() string { return i18n.T().Init.NothingDetected }

type detector func(dir string) (*Project, error)

// Detect looks in dir and, if there is nothing, in the directories below it.
func Detect(dir string) (*Project, error) {
	dirs := []string{dir}
	for _, pattern := range []string{"*", "*/*"} {
		below, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			return nil, err
		}
		for _, d := range below {
			if st, err := os.Stat(d); err == nil && st.IsDir() && !skipDir(filepath.Base(d)) {
				dirs = append(dirs, d)
			}
		}
	}
	// A backend is more likely in Go or Python than in a package.json, which
	// often belongs to a frontend.
	for _, detect := range []detector{detectGo, detectPython, detectNode, detectDocker} {
		for _, d := range dirs {
			p, err := detect(d)
			if err != nil {
				return nil, err
			}
			if p != nil {
				p.Dir = d
				p.connect(dir)
				return p, nil
			}
		}
	}
	return nil, ErrNothing
}

func skipDir(name string) bool {
	return strings.HasPrefix(name, ".") || slices.Contains([]string{
		"node_modules", "vendor", "dist", "build", "bin", "testdata", "venv", "env", "__pycache__", "coverage", "target",
	}, name)
}

func exists(elem ...string) bool {
	_, err := os.Stat(filepath.Join(elem...))
	return err == nil
}

func readFile(elem ...string) string {
	data, _ := os.ReadFile(filepath.Join(elem...))
	return string(data)
}

// sources reads the files with one of the extensions below dirs, without tests.
func sources(dirs []string, recursive bool, extensions ...string) string {
	const maxFile, maxTotal = 1 << 20, 64 << 20
	var b strings.Builder
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // unreadable directories are skipped
			}
			if d.IsDir() {
				if path != dir && (!recursive || skipDir(d.Name()) || d.Name() == "test" || d.Name() == "tests") {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !slices.Contains(extensions, filepath.Ext(name)) || strings.HasSuffix(name, "_test.go") ||
				strings.Contains(name, ".test.") || strings.Contains(name, ".spec.") || strings.HasPrefix(name, "test_") {
				return nil
			}
			if info, err := d.Info(); err != nil || info.Size() > maxFile || b.Len() > maxTotal {
				return nil //nolint:nilerr // same
			}
			b.WriteString(readFile(path))
			b.WriteByte('\n')
			return nil
		})
	}
	return b.String()
}

func firstGroups(pattern *regexp.Regexp, text string) []string {
	var out []string
	for _, m := range pattern.FindAllStringSubmatch(text, -1) {
		for _, group := range m[1:] {
			if group != "" && !slices.Contains(out, group) {
				out = append(out, group)
			}
		}
	}
	return out
}

var (
	healthPath = regexp.MustCompile("[\"'` ](/[A-Za-z0-9/_-]*(?:healthz?|readyz?|readiness|livez|ping|_health|status))[\"'`]")
	getRoute   = regexp.MustCompile("(?:\\.(?i:get)\\(\\s*|HandleFunc\\(\\s*|Handle\\(\\s*)[\"'`](?:GET )?(/[^\"'`\\s:{}*<>]*)[\"'`]")
	groupPath  = regexp.MustCompile("(?:Group|Route|Mount|\\.use|\\.register)\\(\\s*[\"'`](/[A-Za-z0-9/_-]+)[\"'`]|prefix\\s*[=:]\\s*[\"'](/[A-Za-z0-9/_-]+)[\"']")
	unsafe     = regexp.MustCompile(`(?i)logout|signout|callback|oauth|unsubscribe|stream|/ws|events|debug|metrics|delete|download`)
)

// read fills what the source code tells in every language.
func (p *Project) read(source string) {
	p.Ready = firstGroups(healthPath, source)
	slices.SortStableFunc(p.Ready, func(a, b string) int { return len(a) - len(b) })
	for _, prefix := range firstGroups(groupPath, source) {
		p.Prefixes = append(p.Prefixes, strings.TrimSuffix(prefix, "/"))
	}
	for _, r := range firstGroups(getRoute, source) {
		if !unsafe.MatchString(r) && !slices.Contains(p.Ready, r) {
			p.Routes = append(p.Routes, r)
		}
	}
}
