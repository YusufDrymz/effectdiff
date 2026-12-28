package compose

import (
	"strings"
	"testing"
)

func TestHostAccessIsRefused(t *testing.T) {
	tests := []struct {
		service string
		want    string // part of the error, empty if the service is fine
	}{
		{`{"privileged": true}`, "privileged"},
		{`{"devices": [{"source": "/dev/sda", "target": "/dev/sda"}]}`, "devices"},
		{`{"device_cgroup_rules": ["c 1:3 mr"]}`, "device_cgroup_rules"},
		{`{"gpus": [{"count": -1}]}`, "gpus"},
		{`{"deploy": {"resources": {"reservations": {"devices": [{"capabilities": ["gpu"]}]}}}}`, "reservations.devices"},
		{`{"pid": "host"}`, "pid: host"},
		{`{"pid": "container:other"}`, "pid: container:other"},
		{`{"ipc": "host"}`, "ipc: host"},
		{`{"uts": "host"}`, "uts: host"},
		{`{"userns_mode": "host"}`, "userns_mode: host"},
		{`{"cgroup": "host"}`, "cgroup: host"},
		{`{"cap_add": ["SYS_ADMIN"]}`, "cap_add: SYS_ADMIN"},
		{`{"cap_add": ["cap_sys_module"]}`, "cap_add"},
		{`{"cap_add": ["ALL"]}`, "cap_add"},
		{`{"security_opt": ["seccomp:unconfined"]}`, "security_opt"},
		{`{"security_opt": ["apparmor=unconfined"]}`, "security_opt"},
		{`{"security_opt": ["label=disable"]}`, "security_opt"},
		{`{"build": {"context": "/x", "privileged": true}}`, "build.privileged"},
		{`{"build": {"context": "/x", "network": "host"}}`, "build.network"},
		{`{"build": {"context": "/x", "entitlements": ["security.insecure"]}}`, "build.entitlements"},
		{`{"privileged": false, "devices": [], "cap_add": ["NET_ADMIN", "SYS_NICE"], "ipc": "shareable", "security_opt": ["no-new-privileges:true"]}`, ""},
		{`{"network_mode": "host"}`, ""}, // replaced by the network of the copy
	}
	for _, tt := range tests {
		model, err := decode([]byte(`{"services": {"agent": ` + tt.service + `}}`))
		if err != nil {
			t.Fatal(err)
		}
		tr := &transform{runID: "r1", dir: t.TempDir(), model: model}
		err = tr.apply(nil)
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("%s: %v", tt.service, err)
		case tt.want != "" && err == nil:
			t.Errorf("%s was accepted", tt.service)
		case tt.want != "":
			for _, part := range []string{"agent", tt.want, "compose.without"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("%s: %q does not mention %s", tt.service, err, part)
				}
			}
		}
		if tt.want != "" { // left out, it is no problem
			model, _ = decode([]byte(`{"services": {"ok": {}, "agent": ` + tt.service + `}}`))
			if err := (&transform{runID: "r1", model: model}).apply([]string{"agent"}); err != nil {
				t.Errorf("%s left out: %v", tt.service, err)
			}
		}
	}
}
