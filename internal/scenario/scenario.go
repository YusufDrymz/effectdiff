// Package scenario reads the requests that are sent to both versions.
package scenario

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/YusufDrymz/effectdiff/internal/strictyaml"
)

// Scenario is a list of requests that build on each other. Cookies are kept
// from one step to the next.
type Scenario struct {
	Name  string `yaml:"name"`
	Steps []Step `yaml:"steps"`

	File string `yaml:"-"`
	// Env has the values of {{ env.NAME }}, for secrets that do not belong in the
	// file.
	Env map[string]string `yaml:"-"`
}

// Step is one request.
type Step struct {
	Request string            `yaml:"request"` // "POST /orders"
	Headers map[string]string `yaml:"headers"`
	Body    yaml.Node         `yaml:"body"` // sent as JSON
	Text    string            `yaml:"text"`
	Form    map[string]string `yaml:"form"`
	Files   map[string]string `yaml:"files"` // field: path, sent with form as multipart
	GraphQL *GraphQL          `yaml:"graphql"`
	Save    map[string]string `yaml:"save"` // variable: where to find it in the response
}

// GraphQL is a GraphQL operation, sent as JSON.
type GraphQL struct {
	Query     string    `yaml:"query"`
	Operation string    `yaml:"operation"`
	Variables yaml.Node `yaml:"variables"`
}

var (
	methods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
	varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// Vars returns the variables a run begins with.
func (s *Scenario) Vars() Vars {
	vars := make(Vars, len(s.Env))
	for name, value := range s.Env {
		vars[envPrefix+name] = value
	}
	return vars
}

const envPrefix = "env."

// Method returns the HTTP method.
func (s *Step) Method() string {
	method, _, _ := strings.Cut(s.Request, " ")
	return method
}

// Path returns path and query, variables not replaced.
func (s *Step) Path() string {
	_, path, _ := strings.Cut(s.Request, " ")
	return strings.TrimSpace(path)
}

// Load reads all files that match the patterns, which are relative to dir. The
// order is that of the patterns, and by name within one. secrets are used for
// {{ env.NAME }} when the environment has no such variable.
func Load(dir string, patterns []string, secrets map[string]string) ([]*Scenario, error) {
	var (
		all  []*Scenario
		errs []error
		seen = map[string]bool{}
		name = map[string]string{}
	)
	for _, pattern := range patterns {
		if !filepath.IsAbs(pattern) {
			pattern = filepath.Join(dir, pattern)
		}
		files, err := filepath.Glob(pattern)
		if err != nil {
			return nil, fmt.Errorf("scenarios: %q: %w", pattern, err)
		}
		if len(files) == 0 {
			errs = append(errs, fmt.Errorf("scenarios: nothing matches %s", pattern))
		}
		for _, file := range files {
			if seen[file] {
				continue
			}
			seen[file] = true
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			s, err := Parse(file, data, secrets)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			// Reports and accepted differences refer to a scenario by its name.
			if other, ok := name[s.Name]; ok {
				errs = append(errs, fmt.Errorf("%s: the name %q is already used in %s", file, s.Name, other))
			}
			name[s.Name] = file
			all = append(all, s)
		}
	}
	return all, errors.Join(errs...)
}

// Parse reads one scenario.
func Parse(file string, data []byte, secrets map[string]string) (*Scenario, error) {
	s := &Scenario{File: file, Env: map[string]string{}}
	root, err := strictyaml.Decode(file, data, s)
	if err != nil {
		return nil, err
	}
	if s.Name == "" {
		s.Name = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	}
	if len(s.Steps) == 0 {
		return nil, &strictyaml.Error{File: file, Line: strictyaml.LineOf(root, "steps"), Msg: "a scenario needs at least one step"}
	}
	var steps *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "steps" {
			steps = root.Content[i+1]
		}
	}
	if steps.Kind == yaml.AliasNode {
		steps = steps.Alias
	}
	known := map[string]string{}
	var errs []error
	for i, line := range strings.Split(string(data), "\n") {
		for _, m := range placeholder.FindAllStringSubmatch(line, -1) {
			name, ok := strings.CutPrefix(m[1], envPrefix)
			if !ok {
				continue
			}
			value, found := os.LookupEnv(name)
			if !found {
				value, found = secrets[name]
			}
			if !found {
				errs = append(errs, &strictyaml.Error{File: file, Line: i + 1, Msg: fmt.Sprintf("the environment variable %s is not set", name)})
			}
			s.Env[name], known[m[1]] = value, ""
		}
	}
	for i := range s.Steps {
		errs = append(errs, s.Steps[i].check(file, steps.Content[i], known)...)
	}
	return s, errors.Join(errs...)
}

// check looks at one step. known has the variables of the steps before it.
func (s *Step) check(file string, node *yaml.Node, known map[string]string) []error {
	var errs []error
	fail := func(msg string, path ...string) {
		errs = append(errs, &strictyaml.Error{File: file, Line: strictyaml.LineOf(node, path...), Msg: msg})
	}
	if !slices.Contains(methods, s.Method()) || !strings.HasPrefix(s.Path(), "/") && !strings.HasPrefix(s.Path(), "{{") {
		fail(fmt.Sprintf(`request must look like "GET /path", got %q`, s.Request), "request")
	}

	var bodies []string
	for _, b := range []struct {
		key string
		set bool
	}{
		{"body", !s.Body.IsZero()}, {"text", s.Text != ""}, {"form", s.Form != nil || s.Files != nil}, {"graphql", s.GraphQL != nil},
	} {
		if b.set {
			bodies = append(bodies, b.key)
		}
	}
	if len(bodies) > 1 {
		fail("a request has one body, but there are "+strings.Join(bodies, " and "), bodies[1])
	}
	if s.GraphQL != nil && s.GraphQL.Query == "" {
		fail(`graphql needs a "query"`, "graphql")
	}

	uses := func(text string, path ...string) {
		if _, err := expand(text, known, func(v string) string { return v }); err != nil {
			fail(err.Error(), path...)
		}
	}
	uses(s.Request, "request")
	uses(s.Text, "text")
	for key, m := range map[string]map[string]string{"headers": s.Headers, "form": s.Form, "files": s.Files} {
		for _, name := range slices.Sorted(maps.Keys(m)) {
			uses(m[name], key, name)
		}
	}
	documents := map[string]*yaml.Node{"body": &s.Body}
	if s.GraphQL != nil {
		documents["graphql"] = &s.GraphQL.Variables
	}
	for key, doc := range documents {
		if doc.IsZero() {
			continue
		}
		vars := make(Vars, len(known))
		for name := range known {
			vars[name] = ""
		}
		if _, err := value(doc, vars, 0); err != nil {
			var at *strictyaml.Error
			if errors.As(err, &at) {
				at.File = file
				errs = append(errs, at)
			} else {
				fail(err.Error(), key)
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(s.Save)) {
		if !varName.MatchString(name) {
			fail(fmt.Sprintf("invalid variable name %q", name), "save", name)
		}
		if _, err := parseSelector(s.Save[name]); err != nil {
			fail(err.Error(), "save", name)
		}
		known[name] = ""
	}
	return errs
}
