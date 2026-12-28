package compose

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

const userModel = `{
  "name": "effectdiff-r1-base",
  "services": {
    "app": {"build": {"context": "/x"}, "depends_on": {"db": {"condition": "service_healthy"}}},
    "db": {
      "image": "postgres:17", "container_name": "mydb", "restart": "always", "profiles": ["x"],
      "deploy": {"restart_policy": {"condition": "any"}},
      "environment": {"PW": "a$$b", "UNSET": null},
      "ports": [{"target": 5432, "published": "5432", "protocol": "tcp"}],
      "expose": ["7000-7001", "53/udp", "5432"],
      "networks": {"front": {"ipv4_address": "10.1.0.2"}, "outside": null},
      "external_links": ["their_db"],
      "links": ["app", "cache"],
      "depends_on": {"app": {"condition": "service_started"}, "cache": {"condition": "service_started"}},
      "volumes_from": ["app", "container:theirs", "cache:ro"],
      "volumes": [
        {"type": "volume", "source": "data", "target": "/data"},
        {"type": "volume", "source": "ext", "target": "/ext", "volume": {}},
        {"type": "bind", "source": "DIR/init", "target": "/docker-entrypoint-initdb.d"},
        {"type": "bind", "source": "DIR/init", "target": "/uploads"},
        {"type": "bind", "source": "DIR/init", "target": "/assets", "read_only": true},
        {"type": "bind", "source": "DIR/init/a.sql", "target": "/a.sql"},
        {"type": "bind", "source": "DIR/missing", "target": "/missing"},
        {"type": "bind", "source": "DEVICE", "target": "/device"},
        {"type": "tmpfs", "target": "/tmp"}
      ]
    },
    "cache": {"image": "redis:7", "network_mode": "host"},
    "worker": {"build": {"context": "/x", "tags": ["mine:1"]}, "image": "mine:latest"},
    "cron": {"image": "mine:latest"}
  },
  "networks": {"front": {"name": "fixed", "internal": true, "ipam": {"config": [{"subnet": "10.1.0.0/24"}]}}, "outside": {"name": "outside", "external": true}},
  "volumes": {"data": {"name": "fixed_data", "driver": "local", "driver_opts": {"o": "bind", "device": "/home"}}, "ext": {"name": "real", "external": true}},
  "secrets": {"s": {"name": "p_s", "file": "/s"}}
}`

const copyModel = `{
  "name": "effectdiff-r1-base",
  "services": {
    "db": {
      "image": "postgres:17", "restart": "no", "pull_policy": "missing", "labels": {"effectdiff.run": "r1"},
      "deploy": {},
      "environment": {"PW": "a$$b", "UNSET": null},
      "ports": [
        {"target": 5432, "protocol": "tcp", "host_ip": "127.0.0.1"},
        {"target": 7000, "protocol": "tcp", "host_ip": "127.0.0.1"},
        {"target": 7001, "protocol": "tcp", "host_ip": "127.0.0.1"},
        {"target": 53, "protocol": "udp", "host_ip": "127.0.0.1"}
      ],
      "expose": ["7000-7001", "53/udp", "5432"],
      "networks": {"front": {"aliases": ["mydb"]}, "outside": {"aliases": ["mydb"]}},
      "links": ["cache"],
      "depends_on": {"cache": {"condition": "service_started"}},
      "volumes_from": ["cache:ro"],
      "volumes": [
        {"type": "volume", "source": "data", "target": "/data"},
        {"type": "volume", "target": "/ext"},
        {"type": "bind", "source": "DIR/init", "target": "/docker-entrypoint-initdb.d", "read_only": true},
        {"type": "volume", "target": "/uploads"},
        {"type": "bind", "source": "DIR/init", "target": "/assets", "read_only": true},
        {"type": "bind", "source": "DIR/init/a.sql", "target": "/a.sql", "read_only": true},
        {"type": "volume", "target": "/missing"},
        {"type": "tmpfs", "target": "/tmp"}
      ]
    },
    "cache": {"image": "redis:7", "restart": "no", "pull_policy": "missing", "labels": {"effectdiff.run": "r1"}, "networks": {"default": null}},
    "worker": {"build": {"context": "/x", "labels": {"effectdiff.run": "r1"}}, "image": "effectdiff-r1-build-worker-fa4682e3", "pull_policy": "never", "restart": "no", "labels": {"effectdiff.run": "r1"}},
    "cron": {"image": "effectdiff-r1-build-worker-fa4682e3", "pull_policy": "never", "restart": "no", "labels": {"effectdiff.run": "r1"}}
  },
  "networks": {"default": {"labels": {"effectdiff.run": "r1"}}, "front": {"labels": {"effectdiff.run": "r1"}}, "outside": {"labels": {"effectdiff.run": "r1"}}},
  "volumes": {"data": {"labels": {"effectdiff.run": "r1"}}},
  "secrets": {"s": {"file": "/s"}}
}`

func projectDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "init"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "init", "a.sql"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(dir)
}

func parse(t *testing.T, s string) map[string]any {
	t.Helper()
	m, err := decode([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTransform(t *testing.T) {
	dir := projectDir(t)
	device := os.DevNull
	if runtime.GOOS == "windows" {
		device = "//./NUL" // the full name, a plain NUL would be relative
	}
	tr := &transform{runID: "r1", dir: dir, model: parse(t, strings.NewReplacer("DIR", dir, "DEVICE", device).Replace(userModel))}
	if err := tr.apply([]string{"app", "nothing"}); err != nil {
		t.Fatal(err)
	}
	data, err := tr.json()
	if err != nil {
		t.Fatal(err)
	}
	got, want := parse(t, string(data)), parse(t, strings.ReplaceAll(copyModel, "DIR", dir))
	for _, section := range []string{"name", "services", "networks", "volumes", "secrets"} {
		if section != "services" {
			if !reflect.DeepEqual(got[section], want[section]) {
				t.Errorf("%s = %v, want %v", section, got[section], want[section])
			}
			continue
		}
		services := object(got[section])
		if len(services) != len(object(want[section])) {
			t.Errorf("services = %v", sortedKeys(services))
		}
		for name, v := range object(want[section]) {
			for key, value := range object(v) {
				if !reflect.DeepEqual(object(services[name])[key], value) {
					t.Errorf("%s.%s = %v, want %v", name, key, object(services[name])[key], value)
				}
			}
			for key := range object(services[name]) {
				if _, ok := object(v)[key]; !ok {
					t.Errorf("%s.%s should not be there", name, key)
				}
			}
		}
	}
	warnings := strings.Join(tr.warnings, "\n")
	for _, part := range []string{
		"no active service nothing", "external_links", "network_mode host", "volumes_from container:theirs",
		"external volume ext", "/init replaced by an empty volume at /uploads", "/missing does not exist",
		device + " is not mounted", "network outside is external", "volume data: driver settings",
	} {
		if !strings.Contains(warnings, part) {
			t.Errorf("no warning with %q in:\n%s", part, warnings)
		}
	}
}

func TestTransformRefuses(t *testing.T) {
	for _, tt := range []struct{ name, model, want string }{
		{"provider", `{"services": {"db": {"provider": {"type": "cloud"}}}}`, "provider"},
		{"nothing left", `{"services": {"app": {"image": "a"}}}`, "no service is left"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tr := &transform{runID: "r1", model: parse(t, tt.model)}
			var without []string
			if tt.name == "nothing left" {
				without = []string{"app"}
			}
			if err := tr.apply(without); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestSupported(t *testing.T) {
	for version, ok := range map[string]bool{
		"2.20.0": true, "v2.39.1-desktop.1": true, "5.7.0": true, "2.19.9": false, "1.29.2": false, "dev": false, "": false,
	} {
		if err := supported(version); (err == nil) != ok {
			t.Errorf("supported(%q) = %v", version, err)
		}
	}
}

func TestBuildsOfAnotherCheckout(t *testing.T) {
	image := func(dir string) string {
		tr := &transform{runID: "r1", model: parse(t, `{"services": {"worker": {"build": {"context": "`+dir+`"}}}}`)}
		tr.nameBuilds()
		return str(object(object(tr.model["services"])["worker"])["image"])
	}
	if base, again := image("/base"), image("/base"); base != again || base == image("/head") {
		t.Errorf("base has %s, head has %s", image("/base"), image("/head"))
	}
}
