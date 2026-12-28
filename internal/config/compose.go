package config

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"

	"go.yaml.in/yaml/v3"

	"github.com/YusufDrymz/effectdiff/internal/strictyaml"
)

// Compose is the docker compose environment of the user. Every version of the
// service gets a private copy of it.
type Compose struct {
	File    Files    `yaml:"file"`
	Without []string `yaml:"without"` // the service under test and what else must not start
}

// Files are one or more files.
type Files []string

// UnmarshalYAML accepts a plain string as a single file.
func (f *Files) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		var one string
		err := node.Decode(&one)
		*f = Files{one}
		return err
	}
	return node.Decode((*[]string)(f))
}

// ComposeRef is {{ compose.<service>.<port> }}: where a port of a service of the
// copy is reachable.
type ComposeRef struct {
	Service string
	Port    int
}

// Name is what stands between the braces.
func (r ComposeRef) Name() string { return "compose." + r.Service + "." + strconv.Itoa(r.Port) }

var composeName = regexp.MustCompile(`^compose\.(.+)\.([0-9]+)$`)

// ComposeRefs returns the references to compose services in the config.
func (c *Config) ComposeRefs() []ComposeRef {
	texts := []string{c.Service.Start}
	texts = slices.AppendSeq(texts, maps.Values(c.Service.Env))
	for _, dep := range c.Dependencies {
		for _, step := range dep.Setup {
			texts = append(texts, step.Run)
		}
	}
	found := map[string]ComposeRef{}
	for _, text := range texts {
		for _, m := range placeholder.FindAllStringSubmatch(text, -1) {
			if ref := composeName.FindStringSubmatch(m[1]); ref != nil {
				if port, err := strconv.Atoi(ref[2]); err == nil && port > 0 && port <= 65535 {
					r := ComposeRef{ref[1], port}
					found[m[1]] = r
				}
			}
		}
	}
	var out []ComposeRef
	for _, name := range slices.Sorted(maps.Keys(found)) {
		out = append(out, found[name])
	}
	return out
}

// Which services and ports exist is only known once the compose files are read,
// so any reference is accepted here.
func (c *Config) addComposeVars(vars map[string]string) {
	if len(c.Compose.File) == 0 {
		return
	}
	for _, ref := range c.ComposeRefs() {
		vars[ref.Name()] = ""
	}
}

func (c *Config) checkCompose(file string, root *yaml.Node) []error {
	present := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		present = present || root.Content[i].Value == "compose"
	}
	if !present || len(c.Compose.File) > 0 && !slices.Contains(c.Compose.File, "") {
		return nil
	}
	return []error{&strictyaml.Error{File: file, Line: strictyaml.LineOf(root, "compose"), Msg: `compose needs "file", your compose file or a list of them`}}
}

func (c *Config) checkComposeDependency(key string, dep Dependency, fail func(msg string, path ...string)) {
	switch {
	case dep.Version != "" || dep.Image != "":
		fail(fmt.Sprintf(`%s takes its image from the compose file, remove "version" and "image"`, key), "compose")
	case len(c.Compose.File) == 0:
		fail(fmt.Sprintf(`%s uses "compose", which needs a "compose" section with the "file"`, key), "compose")
	case slices.Contains(c.Compose.Without, dep.Compose):
		fail(fmt.Sprintf(`%s is the service %q, which "compose.without" leaves out`, key, dep.Compose), "compose")
	}
	for _, other := range slices.Sorted(maps.Keys(c.Dependencies)) {
		if other < key && c.Dependencies[other].Compose == dep.Compose {
			fail(fmt.Sprintf(`%s and %s are both the service %q, name it once`, other, key, dep.Compose), "compose")
		}
	}
}
