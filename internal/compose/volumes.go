package compose

import (
	"os"
	"slices"
	"strings"
)

// Mounts below these hold configuration and init scripts, which a copy needs.
var configDirs = []string{"/docker-entrypoint-initdb.d", "/docker-entrypoint-init.d", "/etc"}

// volumes makes sure no mount of the service can change anything of the user.
func (t *transform) volumes(name string, svc map[string]any, present func(string) bool) {
	if from := list(svc["volumes_from"]); from != nil {
		svc["volumes_from"] = slices.DeleteFunc(from, func(v any) bool {
			source, _, _ := strings.Cut(str(v), ":")
			if present(source) {
				return false
			}
			t.warn("service %s: volumes_from %s removed, it is not part of the copy", name, str(v))
			return true
		})
	}
	mounts := list(svc["volumes"])
	if mounts == nil {
		return
	}
	var out []any
	for _, v := range mounts {
		if m := t.mount(name, object(v)); m != nil {
			out = append(out, m)
		}
	}
	svc["volumes"] = out
}

// mount returns what to mount instead of m, or nil for nothing.
func (t *transform) mount(name string, m map[string]any) map[string]any {
	source, target := unescape(str(m["source"])), str(m["target"])
	empty := map[string]any{"type": "volume", "target": target}
	switch str(m["type"]) {
	case "tmpfs", "image":
		return m
	case "volume":
		options := object(m["volume"])
		if options["subpath"] != nil {
			t.warn("service %s: volume subpath for %s ignored, the fresh volume does not have it", name, target)
			delete(options, "subpath")
		}
		if object(object(t.model["volumes"])[str(m["source"])])["external"] != true {
			return m
		}
		t.warn("service %s: external volume %s replaced by an empty one at %s", name, source, target)
		return empty
	case "bind":
		info, err := os.Stat(absolute(source, t.dir))
		if err != nil {
			// Docker would create the directory in the user's project.
			t.warn("service %s: %s does not exist, an empty volume is mounted at %s", name, source, target)
			return empty
		}
		// Read-only does not stop anyone from talking to a socket.
		if !info.IsDir() && !info.Mode().IsRegular() {
			t.warn("service %s: %s is not mounted, it is not a regular file or directory", name, source)
			return nil
		}
		if info.IsDir() && m["read_only"] != true && !isConfig(target) {
			t.warn("service %s: writable directory %s replaced by an empty volume at %s", name, source, target)
			return empty
		}
		m["read_only"] = true
		return m
	}
	t.warn("service %s: mount of type %s at %s removed", name, str(m["type"]), target)
	return nil
}

func isConfig(target string) bool {
	return slices.ContainsFunc(configDirs, func(dir string) bool {
		return target == dir || strings.HasPrefix(target, dir+"/")
	})
}
