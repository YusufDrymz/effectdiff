package config

import (
	"fmt"
	"maps"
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

// The name ends up in container names and variables.
var dependencyName = regexp.MustCompile(`^postgres\.[a-z][a-z0-9_]*$`)

func (c *Config) variables() map[string]string {
	vars := map[string]string{PortVar: ""}
	for key := range c.Dependencies {
		for _, name := range PostgresVars {
			vars[key+"."+name] = ""
		}
	}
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
			fail(fmt.Sprintf(`invalid dependency %q, expected a name like "postgres.main"`, key))
		}
		switch {
		case dep.Version == "" && dep.Image == "":
			fail(fmt.Sprintf(`%s needs "version", the PostgreSQL version you run in production, or "image"`, key))
		case dep.Version != "" && dep.Image != "":
			fail(`use either "version" or "image", not both`, "image")
		}
		for i, step := range dep.Setup {
			if (step.Run == "") == (step.SQL == "") {
				fail(fmt.Sprintf(`setup step %d has to be a command or "sql: <file>"`, i+1), "setup")
			}
			if _, err := Expand(step.Run, c.variables()); err != nil {
				fail(err.Error(), "setup")
			}
		}
	}
	return errs
}

// PostgresImage returns the image to run.
func (d Dependency) PostgresImage() string {
	if d.Image != "" {
		return d.Image
	}
	return "postgres:" + strings.TrimSpace(d.Version)
}
