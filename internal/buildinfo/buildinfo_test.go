package buildinfo

import (
	"runtime/debug"
	"testing"
)

func TestResolve(t *testing.T) {
	module := func(v string, settings ...debug.BuildSetting) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: v}, Settings: settings}
	}
	tests := []struct {
		name         string
		version      string
		bi           *debug.BuildInfo
		wantVersion  string
		wantCommit   string
		wantModified bool
	}{
		{name: "no build info", wantVersion: "dev"},
		{name: "local build", bi: module("(devel)"), wantVersion: "dev"},
		{name: "go install", bi: module("v1.2.3"), wantVersion: "v1.2.3"},
		{name: "release flag wins", version: "v2.0.0", bi: module("v1.2.3"), wantVersion: "v2.0.0"},
		{
			name: "vcs settings",
			bi: module("(devel)",
				debug.BuildSetting{Key: "vcs.revision", Value: "abc123"},
				debug.BuildSetting{Key: "vcs.modified", Value: "true"}),
			wantVersion: "dev", wantCommit: "abc123", wantModified: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolve(tt.version, tt.bi)
			if got.Version != tt.wantVersion || got.Commit != tt.wantCommit || got.Modified != tt.wantModified {
				t.Errorf("resolve() = %+v", got)
			}
			if got.Go == "" || got.Platform == "" {
				t.Errorf("missing toolchain details: %+v", got)
			}
		})
	}
}
