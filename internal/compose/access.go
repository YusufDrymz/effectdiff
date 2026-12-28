package compose

import (
	"slices"
	"strings"
)

// Capabilities that reach beyond the namespaces of a container. Those that only
// count inside them, such as NET_ADMIN or SYS_PTRACE, stay allowed.
var hostCapabilities = []string{
	"ALL", "BPF", "DAC_READ_SEARCH", "MAC_ADMIN", "MAC_OVERRIDE", "PERFMON",
	"SYSLOG", "SYS_ADMIN", "SYS_BOOT", "SYS_MODULE", "SYS_RAWIO", "SYS_TIME",
}

// hostAccess names the first setting of svc that gives it access to the machine,
// empty if there is none. The code of both versions runs in the copy. A
// network_mode of the host is not one, the copy replaces it.
func hostAccess(svc map[string]any) string {
	build := object(svc["build"])
	switch {
	case svc["privileged"] == true:
		return "privileged"
	case build["privileged"] == true:
		return "build.privileged"
	case build["entitlements"] != nil && len(list(build["entitlements"])) > 0:
		return "build.entitlements"
	case str(build["network"]) == "host":
		return "build.network: host"
	case len(list(svc["devices"])) > 0:
		return "devices"
	case len(list(svc["device_cgroup_rules"])) > 0:
		return "device_cgroup_rules"
	case len(list(svc["gpus"])) > 0:
		return "gpus"
	case len(list(object(object(object(svc["deploy"])["resources"])["reservations"])["devices"])) > 0:
		return "deploy.resources.reservations.devices"
	}
	for _, key := range []string{"pid", "ipc", "uts", "userns_mode", "cgroup"} {
		// "container:" joins a namespace of a container outside the copy.
		if mode := str(svc[key]); mode == "host" || strings.HasPrefix(mode, "container:") {
			return key + ": " + mode
		}
	}
	for _, v := range list(svc["cap_add"]) {
		if slices.Contains(hostCapabilities, strings.TrimPrefix(strings.ToUpper(str(v)), "CAP_")) {
			return "cap_add: " + str(v)
		}
	}
	for _, v := range list(svc["security_opt"]) {
		opt := strings.ReplaceAll(strings.ToLower(str(v)), "=", ":")
		if strings.HasSuffix(opt, ":unconfined") || opt == "label:disable" {
			return "security_opt: " + str(v)
		}
	}
	return ""
}
