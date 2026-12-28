package config

import (
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/YusufDrymz/effectdiff/internal/strictyaml"
)

// Dependency is something the service talks to. Its key is "<kind>.<name>".
type Dependency struct {
	Version string `yaml:"version"`
	Image   string `yaml:"image"`
	Setup   []Step `yaml:"setup"`
	Compose string `yaml:"compose"` // a service of the compose file, instead of version and image

	Upstream string `yaml:"upstream"`
	Mode     string `yaml:"mode"`
	Stubs    []Stub `yaml:"stubs"`
}

// The kinds of dependencies, the first part of the key.
const (
	Postgres = "postgres"
	MySQL    = "mysql"
	MariaDB  = "mariadb"
	Redis    = "redis"
	Valkey   = "valkey"
	HTTP     = "http"
)

// KindOf returns the first part of the key of a dependency.
func KindOf(key string) string {
	kind, _, _ := strings.Cut(key, ".")
	return kind
}

// What answers the calls to an HTTP dependency.
const (
	Recorded = "recorded" // a recording, the default
	Live     = "live"     // the real service, with all consequences
	Stubbed  = "stub"     // the answers in the config
)

// Stub is an answer to the calls that match Request, "GET /customers/*".
type Stub struct {
	Request string            `yaml:"request"`
	Status  int               `yaml:"status"`
	Headers map[string]string `yaml:"headers"`
	Body    any               `yaml:"body"` // text, or anything else as JSON
}

// Step prepares a database: a shell command, or a file with SQL.
type Step struct {
	Run string `yaml:"run"`
	SQL string `yaml:"sql"`
}

// UnmarshalYAML accepts a plain string as a shell command.
func (s *Step) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&s.Run)
	}
	type plain Step
	return node.Decode((*plain)(s))
}

// PostgresVars are the values a PostgreSQL dependency offers, as in
// {{ postgres.main.url }}.
var PostgresVars = []string{"url", "host", "port", "user", "password", "database"}

// MySQLVars are the values a MySQL or MariaDB dependency offers.
var MySQLVars = append([]string{"dsn"}, PostgresVars...)

// HTTPVars are the values an HTTP service or a key value store offers.
var HTTPVars = []string{"url", "host", "port"}

// The name ends up in container names and variables.
var dependencyName = regexp.MustCompile(`^(postgres|mysql|mariadb|redis|valkey|http)\.[a-z][a-z0-9_]*$`)

func (c *Config) variables() map[string]string {
	vars := map[string]string{PortVar: ""}
	for key := range c.Dependencies {
		names := PostgresVars
		switch KindOf(key) {
		case HTTP, Redis, Valkey:
			names = HTTPVars
		case MySQL, MariaDB:
			names = MySQLVars
		}
		for _, name := range names {
			vars[key+"."+name] = ""
		}
	}
	c.addComposeVars(vars)
	return vars
}

func (c *Config) checkDependencies(file string, root *yaml.Node) []error {
	var errs []error
	for _, key := range slices.Sorted(maps.Keys(c.Dependencies)) {
		fail := func(msg string, path ...string) {
			errs = append(errs, &strictyaml.Error{File: file, Line: strictyaml.LineOf(root, append([]string{"dependencies", key}, path...)...), Msg: msg})
		}
		dep := c.Dependencies[key]
		if !dependencyName.MatchString(key) {
			fail(fmt.Sprintf(`invalid dependency %q, expected a name like "postgres.main" or "http.payments"`, key))
			continue
		}
		if KindOf(key) == HTTP {
			dep.checkHTTP(key, fail)
			c.Dependencies[key] = dep
			continue
		}
		switch {
		case dep.Upstream != "" || dep.Mode != "" || dep.Stubs != nil:
			fail(fmt.Sprintf(`"upstream", "mode" and "stubs" are for HTTP services, %s is a database`, key))
		case dep.Compose != "":
			c.checkComposeDependency(key, dep, fail)
		case dep.Version == "" && dep.Image == "":
			fail(fmt.Sprintf(`%s needs "version", the one you run in production, or "image"`, key))
		case dep.Version != "" && dep.Image != "":
			fail(`use either "version" or "image", not both`, "image")
		}
		for i, step := range dep.Setup {
			if (step.Run == "") == (step.SQL == "") {
				fail(fmt.Sprintf(`setup step %d has to be a command or "sql: <file>"`, i+1), "setup")
			}
			if step.SQL != "" && (KindOf(key) == Redis || KindOf(key) == Valkey) {
				fail(fmt.Sprintf(`setup step %d: there is no SQL in %s, use a command`, i+1, key), "setup")
			}
			if _, err := Expand(step.Run, c.variables()); err != nil {
				fail(err.Error(), "setup")
			}
		}
	}
	return errs
}

// IsDatabase reports whether the dependency runs in a container of its own.
func IsDatabase(key string) bool { return KindOf(key) != HTTP }

// ImageOf returns the image to run, the official ones are called like the kinds.
func (d Dependency) ImageOf(key string) string {
	if d.Image != "" {
		return d.Image
	}
	if KindOf(key) == Valkey {
		return "valkey/valkey:" + strings.TrimSpace(d.Version)
	}
	return KindOf(key) + ":" + strings.TrimSpace(d.Version)
}

func (d *Dependency) checkHTTP(key string, fail func(msg string, path ...string)) {
	if d.Version != "" || d.Image != "" || d.Setup != nil || d.Compose != "" {
		fail(fmt.Sprintf(`"version", "image", "compose" and "setup" are for databases, %s is an HTTP service`, key))
	}
	if d.Mode == "" {
		d.Mode = Recorded
		if len(d.Stubs) > 0 {
			d.Mode = Stubbed
		}
	}
	if !slices.Contains([]string{Recorded, Live, Stubbed}, d.Mode) {
		fail(fmt.Sprintf(`mode %q is not one of recorded, live and stub`, d.Mode), "mode")
	}
	u, err := url.Parse(d.Upstream)
	switch {
	case d.Upstream == "" && d.Mode != Stubbed:
		fail(fmt.Sprintf(`%s needs "upstream", the address the service calls in production or a sandbox`, key))
	case d.Upstream != "" && (err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == ""):
		fail(`upstream must be an address like https://api.example.com`, "upstream")
	}
	if (d.Mode == Stubbed) != (len(d.Stubs) > 0) {
		fail(`"stubs" and "mode: stub" belong together`, "stubs")
	}
	for i := range d.Stubs {
		s := &d.Stubs[i]
		method, pattern, ok := strings.Cut(s.Request, " ")
		if _, err := path.Match(pattern, ""); !ok || method != strings.ToUpper(method) || !strings.HasPrefix(pattern, "/") || err != nil {
			fail(fmt.Sprintf(`stub %d needs a request like "GET /customers/*"`, i+1), "stubs")
		}
		if s.Status == 0 {
			s.Status = http.StatusOK
		}
		if s.Status < 200 || s.Status > 599 {
			fail(fmt.Sprintf(`stub %d has the invalid status %d`, i+1, s.Status), "stubs")
		}
	}
}
