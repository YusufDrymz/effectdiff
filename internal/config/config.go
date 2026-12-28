// Package config reads effectdiff.yaml.
package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/YusufDrymz/effectdiff/internal/strictyaml"
)

// DefaultFile is the config file looked up in the current directory.
const DefaultFile = "effectdiff.yaml"

const (
	defaultReadyTimeout = time.Minute
	defaultQuiet        = 50 * time.Millisecond
	defaultLimit        = 2 * time.Second
)

// Config is the content of effectdiff.yaml.
type Config struct {
	Service      Service               `yaml:"service"`
	Dependencies map[string]Dependency `yaml:"dependencies"`
	Compose      Compose               `yaml:"compose"`
	Scenarios    []string              `yaml:"scenarios"`
	Settle       Settle                `yaml:"settle"`
}

// Settle says when a step is over. Work can go on after the response, so a step
// ends once nothing happened for Quiet, or after Limit.
type Settle struct {
	Quiet time.Duration `yaml:"quiet"`
	Limit time.Duration `yaml:"limit"`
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
	return Parse(path, data)
}

// Parse checks the content of a config file. file is only used in errors.
func Parse(file string, data []byte) (*Config, error) {
	var cfg Config
	root, err := strictyaml.Decode(file, data, &cfg)
	if err != nil {
		return nil, err
	}
	errs := append(cfg.checkCompose(file, root), cfg.checkDependencies(file, root)...)
	if s := cfg.Settle; s.Quiet < 0 || s.Limit < 0 || s.Limit != 0 && s.Limit < s.Quiet {
		errs = append(errs, &strictyaml.Error{File: file, Line: strictyaml.LineOf(root, "settle"), Msg: "settle needs a quiet time that is not longer than its limit"})
	}
	if errs = append(errs, cfg.Service.check(file, root, cfg.variables())...); len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if cfg.Service.ReadyTimeout == 0 {
		cfg.Service.ReadyTimeout = defaultReadyTimeout
	}
	if cfg.Settle.Quiet == 0 {
		cfg.Settle.Quiet = defaultQuiet
	}
	if cfg.Settle.Limit == 0 {
		cfg.Settle.Limit = max(defaultLimit, cfg.Settle.Quiet)
	}
	return &cfg, nil
}

func (s *Service) check(file string, root *yaml.Node, known map[string]string) []error {
	var errs []error
	fail := func(msg string, path ...string) {
		errs = append(errs, &strictyaml.Error{File: file, Line: strictyaml.LineOf(root, append([]string{"service"}, path...)...), Msg: msg})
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
