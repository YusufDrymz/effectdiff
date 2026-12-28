package compose

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

// transform turns the model of the user's project into the model of a private
// copy, in place.
type transform struct {
	runID    string
	dir      string // relative bind sources are below it
	model    map[string]any
	warnings []string
}

func (t *transform) warn(format string, args ...any) {
	t.warnings = append(t.warnings, fmt.Sprintf(format, args...))
}

func (t *transform) apply(without []string) error {
	services := object(t.model["services"])
	for _, name := range without {
		if _, ok := services[name]; !ok {
			t.warn("there is no active service %s to leave out", name)
		}
		delete(services, name)
	}
	if len(services) == 0 {
		return fmt.Errorf("no service is left to start in the compose file")
	}
	for _, name := range sortedKeys(services) {
		if setting := hostAccess(object(services[name])); setting != "" {
			return errors.New(i18n.F(i18n.T().Common.HostAccess, "service", name, "setting", setting))
		}
		if err := t.service(name, object(services[name])); err != nil {
			return err
		}
	}
	t.topLevel()
	t.nameBuilds()
	return nil
}

func (t *transform) service(name string, svc map[string]any) error {
	if svc["provider"] != nil {
		return fmt.Errorf("service %s uses a provider, which can create things outside this machine and cannot be copied", name)
	}
	services := object(t.model["services"])
	present := func(s string) bool { _, ok := services[s]; return ok }

	if deps := object(svc["depends_on"]); deps != nil {
		for dep := range deps {
			if !present(dep) {
				delete(deps, dep)
			}
		}
	}
	if links := list(svc["links"]); links != nil {
		svc["links"] = slices.DeleteFunc(links, func(v any) bool {
			target, _, _ := strings.Cut(str(v), ":")
			return !present(target)
		})
	}
	if svc["external_links"] != nil {
		t.warn("service %s: external_links removed, they lead to containers outside the copy", name)
		delete(svc, "external_links")
	}
	t.networkMode(name, svc, present)
	t.alias(svc)
	for _, v := range object(svc["networks"]) {
		for _, key := range []string{"ipv4_address", "ipv6_address", "link_local_ips", "mac_address"} {
			delete(object(v), key) // two copies cannot have the same address
		}
	}
	for _, key := range []string{"container_name", "mac_address", "profiles", "logging", "use_api_socket"} {
		delete(svc, key)
	}
	svc["restart"] = "no"
	delete(object(svc["deploy"]), "restart_policy")
	svc["pull_policy"] = "missing" // both versions get the same image
	addLabel(svc, t.runID)
	t.ports(svc, declaredPorts(svc))
	t.volumes(name, svc, present)
	return nil
}

// networkMode moves services that would share the network of the host or of a
// foreign container into the network of the copy.
func (t *transform) networkMode(name string, svc map[string]any, present func(string) bool) {
	mode := str(svc["network_mode"])
	switch other, isService := strings.CutPrefix(mode, "service:"); {
	case mode == "" || mode == "none" || isService && present(other):
		return
	case mode == "bridge":
	default:
		t.warn("service %s: network_mode %s replaced by the network of the copy", name, mode)
	}
	delete(svc, "network_mode")
	svc["networks"] = map[string]any{"default": nil}
	child(t.model, "networks")["default"] = map[string]any{}
}

// alias keeps a container_name resolvable for the other services.
func (t *transform) alias(svc map[string]any) {
	name := str(svc["container_name"])
	networks := object(svc["networks"])
	if name == "" {
		return
	}
	for key, v := range networks {
		n := object(v)
		if n == nil {
			n = map[string]any{}
			networks[key] = n
		}
		n["aliases"] = append(list(n["aliases"]), name)
	}
}

// ports publishes every known port on a random port of the loopback interface.
func (t *transform) ports(svc map[string]any, ports []port) {
	delete(svc, "ports")
	if svc["network_mode"] != nil || len(ports) == 0 {
		return
	}
	var out []any
	seen := map[string]bool{}
	for _, p := range ports {
		key := fmt.Sprintf("%d/%s", p.target, p.protocol)
		if !seen[key] {
			seen[key] = true
			out = append(out, map[string]any{"target": p.target, "protocol": p.protocol, "host_ip": "127.0.0.1"})
		}
	}
	svc["ports"] = out
}

func (t *transform) topLevel() {
	// Networks and volumes are rebuilt from scratch: fixed names, external ones,
	// subnets and driver options all reach beyond the copy.
	networks := object(t.model["networks"])
	for _, key := range sortedKeys(networks) {
		old := object(networks[key])
		n := map[string]any{}
		if old["enable_ipv6"] != nil {
			n["enable_ipv6"] = old["enable_ipv6"]
		}
		if old["external"] == true {
			t.warn("network %s is external, the copy gets an empty one of its own", key)
		}
		addLabel(n, t.runID)
		networks[key] = n
	}
	volumes := object(t.model["volumes"])
	for _, key := range sortedKeys(volumes) {
		old := object(volumes[key])
		if old["external"] == true {
			delete(volumes, key) // its mounts are anonymous by now
			continue
		}
		if driver := str(old["driver"]); old["driver_opts"] != nil || driver != "" && driver != "local" {
			t.warn("volume %s: driver settings removed, the copy gets an empty local volume", key)
		}
		n := map[string]any{}
		addLabel(n, t.runID)
		volumes[key] = n
	}
	for _, section := range []string{"secrets", "configs"} {
		for _, v := range object(t.model[section]) {
			delete(object(v), "name")
		}
	}
}

// nameBuilds gives built images a name of this run, so that the user's images
// are not overwritten. Copies with the same instructions and directory share one
// build, base and head have checkouts of their own.
func (t *transform) nameBuilds() {
	services := object(t.model["services"])
	renamed := map[string]string{}
	for _, name := range sortedKeys(services) {
		svc := object(services[name])
		build := object(svc["build"])
		if build == nil {
			continue
		}
		what, _ := json.Marshal(build) // came from JSON
		image := fmt.Sprintf("effectdiff-%s-build-%s-%.4x", t.runID, strings.ToLower(name), sha256.Sum256(what))
		if old := str(svc["image"]); old != "" {
			renamed[old] = image
		}
		svc["image"], svc["pull_policy"] = image, "never"
		delete(build, "tags")
		delete(build, "cache_to") // would write to the user's registry or directory
		addLabel(build, t.runID)
	}
	for _, v := range services {
		svc := object(v)
		if image, ok := renamed[str(svc["image"])]; ok && svc["build"] == nil {
			svc["image"], svc["pull_policy"] = image, "never"
		}
	}
}

func (t *transform) json() ([]byte, error) { return json.MarshalIndent(t.model, "", "  ") }

func addLabel(m map[string]any, runID string) { child(m, "labels")[docker.RunLabel] = runID }

func child(m map[string]any, key string) map[string]any {
	c := object(m[key])
	if c == nil {
		c = map[string]any{}
		m[key] = c
	}
	return c
}

func object(v any) map[string]any { m, _ := v.(map[string]any); return m }

func list(v any) []any { l, _ := v.([]any); return l }

func str(v any) string { s, _ := v.(string); return s }

// scalar is a string or a number as text.
func scalar(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
