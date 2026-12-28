package cleanup

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A fake docker: "mine" carries the label of the run, "theirs" does not.
const fakeDocker = `#!/bin/sh
if [ "$2" = inspect ]; then
	case $5 in
	mine) echo run1 ;;
	theirs) echo other ;;
	unlabelled) echo ;;
	*) echo "Error response from daemon: No such $1: $5" >&2; exit 1 ;;
	esac
	exit 0
fi
echo "$*" >>"$REMOVED"
`

func TestOnlyWhatCarriesTheRunLabelIsRemoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake docker is a shell script")
	}
	dir := t.TempDir()
	removed := filepath.Join(dir, "removed")
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(fakeDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REMOVED", removed)

	for _, kind := range []Kind{Container, Image} {
		for _, name := range []string{"mine", "theirs", "unlabelled", "missing"} {
			if err := (Resource{Kind: kind, Name: name, Run: "run1"}).release(); err != nil {
				t.Errorf("%s %s: %v", kind, name, err)
			}
		}
		if err := (Resource{Kind: kind, Name: "mine"}).release(); err == nil {
			t.Errorf("%s without a run was removed", kind)
		}
	}
	data, err := os.ReadFile(removed)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(data)), "rm -f -v mine\nimage rm -f mine"; got != want {
		t.Errorf("removed %q, want %q", got, want)
	}
}
