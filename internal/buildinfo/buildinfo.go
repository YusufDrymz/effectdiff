// Package buildinfo reports which build of effectdiff is running.
package buildinfo

import (
	"runtime"
	"runtime/debug"
)

// version is set by the release build with -ldflags "-X ...".
var version string

// Info describes the running binary.
type Info struct {
	Version  string `json:"version"`
	Commit   string `json:"commit,omitempty"`
	Modified bool   `json:"modified,omitempty"`
	Go       string `json:"go"`
	Platform string `json:"platform"`
}

// Read collects the build details of the running binary.
func Read() Info {
	bi, _ := debug.ReadBuildInfo()
	return resolve(version, bi)
}

func resolve(version string, bi *debug.BuildInfo) Info {
	info := Info{
		Version:  version,
		Go:       runtime.Version(),
		Platform: runtime.GOOS + "/" + runtime.GOARCH,
	}
	if bi != nil {
		// "go install module@v1.2.3" has no ldflags, but the module version is right.
		if info.Version == "" && bi.Main.Version != "(devel)" {
			info.Version = bi.Main.Version
		}
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				info.Commit = s.Value
			case "vcs.modified":
				info.Modified = s.Value == "true"
			}
		}
	}
	if info.Version == "" {
		info.Version = "dev"
	}
	return info
}
