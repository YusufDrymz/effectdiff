package action_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A state directory that is a link must not lead the removal of old results
// out of the repository.
func TestLinkedStateDirectoryIsRefused(t *testing.T) {
	j := newJob(t)
	outside := t.TempDir()
	victim := filepath.Join(outside, "last.json")
	j.write(victim, "keep")
	if err := os.Symlink(outside, filepath.Join(j.wd, ".effectdiff")); err != nil {
		t.Fatal(err)
	}
	out, code := j.step("compare")
	if code != 2 || !strings.Contains(out, "symbolic link") {
		t.Errorf("exit %d: %s", code, out)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Errorf("removed through the link: %v", err)
	}
}
