//go:build unix

package cleanup

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func TestRemoveProjectOnlyTouchesTheRun(t *testing.T) {
	if os.Getenv("EFFECTDIFF_TEST_DOCKER") == "" {
		t.Skip("set EFFECTDIFF_TEST_DOCKER=1 to run tests that need Docker")
	}
	run := "test" + strconv.Itoa(os.Getpid())
	project := "effectdiff-" + run + "-base"
	create := func(kind, name, runLabel string) {
		t.Helper()
		out, err := exec.Command("docker", kind, "create",
			"--label", "effectdiff.run="+runLabel, "--label", "com.docker.compose.project="+project, name).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		t.Cleanup(func() { _ = exec.Command("docker", kind, "rm", name).Run() })
	}
	exists := func(kind, name string) bool {
		return exec.Command("docker", kind, "inspect", name).Run() == nil
	}
	for _, kind := range []string{"network", "volume"} {
		create(kind, project+"-mine", run)
		create(kind, project+"-other", run+"other")
	}
	if err := (Resource{Kind: Compose, Name: project, Run: run}).release(); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"network", "volume"} {
		if exists(kind, project+"-mine") {
			t.Errorf("%s of the run is still there", kind)
		}
		if !exists(kind, project+"-other") {
			t.Errorf("%s of another run was removed", kind)
		}
	}
	if err := (Resource{Kind: Compose, Name: project}).release(); err == nil || !strings.Contains(err.Error(), "needed") {
		t.Errorf("release without a run id: %v", err)
	}
}
