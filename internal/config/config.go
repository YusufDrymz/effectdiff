// Package config reads effectdiff.yaml.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// DefaultFile is the config file looked up in the current directory.
const DefaultFile = "effectdiff.yaml"

const defaultReadyTimeout = time.Minute

// Config is the content of effectdiff.yaml.
type Config struct {
	Service      Service               `yaml:"service"`
	Dependencies map[string]Dependency `yaml:"dependencies"`
}

// Service describes how one version of the service is built and started.
type Service struct {
	Build        string            `yaml:"build"`
	Start        string            `yaml:"start"`
	Dockerfile   string            `yaml:"dockerfile"`
	Port         int               `yaml:"port"`
	Ready        string            `yaml:"ready"`
	ReadyTimeout time.Duration     `yaml:"ready_timeout"`
	Env          map[string]string `yaml:"env"`
}

// Load reads and checks the config file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no config file at %s, use --config to point to it", path)
	}
	if err != nil {
		return nil, err
	}
	return parse(path, data)
}

func parse(file string, data []byte) (*Config, error) {
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return nil, &Error{file, 1, "the file is empty"}
	} else if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, &Error{file, root.Line, `expected "service:" at the top level`}
	}
	if errs := unknownKeys(file, root, reflect.TypeFor[Config]()); len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	var cfg Config
	if err := root.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	errs := cfg.checkDependencies(file, root)
	if errs = append(errs, cfg.Service.check(file, root, cfg.variables())...); len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if cfg.Service.ReadyTimeout == 0 {
		cfg.Service.ReadyTimeout = defaultReadyTimeout
	}
	return &cfg, nil
}

func (s *Service) check(file string, root *yaml.Node, known map[string]string) []error {
	var errs []error
	fail := func(msg string, path ...string) {
		errs = append(errs, &Error{file, lineOf(root, append([]string{"service"}, path...)...), msg})
	}

	switch {
	case s.Start == "" && s.Dockerfile == "":
		fail(`service needs "start" (a command) or "dockerfile"`)
	case s.Start != "" && s.Dockerfile != "":
		fail(`use either "start" or "dockerfile", not both`, "dockerfile")
	case s.Dockerfile != "" && s.Build != "":
		fail(`"build" has no effect with "dockerfile"`, "build")
	}
	if s.Port < 0 || s.Port > 65535 {
		fail("port must be between 1 and 65535", "port")
	} else if s.Dockerfile != "" && s.Port == 0 {
		fail(`"dockerfile" needs "port", the port the container listens on`, "dockerfile")
	}
	if s.Ready != "" && !strings.HasPrefix(s.Ready, "/") {
		fail(`ready must be a path that starts with "/"`, "ready")
	}
	if s.ReadyTimeout != 0 && s.ReadyTimeout < time.Second {
		fail(`ready_timeout must be at least 1s`, "ready_timeout")
	}

	if _, err := Expand(s.Start, known); err != nil {
		fail(err.Error(), "start")
	}
	for _, name := range slices.Sorted(maps.Keys(s.Env)) {
		if name == "" || strings.Contains(name, "=") {
			fail(fmt.Sprintf("invalid environment variable name %q", name), "env", name)
		}
		if _, err := Expand(s.Env[name], known); err != nil {
			fail(err.Error(), "env", name)
		}
	}
	return errs
}
