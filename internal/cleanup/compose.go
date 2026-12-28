package cleanup

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/proc"
)

const (
	projectPasses = 5
	settle        = 300 * time.Millisecond
)

// removeProject removes what carries both the label of the run and of the compose
// project. It looks again after removing: the daemon can finish creating
// something after the client that asked for it is gone.
func removeProject(project, run string) error {
	if project == "" || run == "" {
		return fmt.Errorf("compose project %q of run %q: both names are needed", project, run)
	}
	filters := []string{"--filter", "label=effectdiff.run=" + run, "--filter", "label=com.docker.compose.project=" + project}
	// In this order: a network or volume in use cannot be removed.
	kinds := []struct{ list, remove []string }{
		{[]string{"ps", "-a", "-q"}, []string{"rm", "-f", "-v"}},
		{[]string{"network", "ls", "-q"}, []string{"network", "rm"}},
		{[]string{"volume", "ls", "-q"}, []string{"volume", "rm", "-f"}},
	}
	var lastErr error
	for pass := range projectPasses {
		found := false
		for _, kind := range kinds {
			names, err := list(append(kind.list, filters...)...)
			if err != nil {
				return err
			}
			if len(names) == 0 {
				continue
			}
			found = true
			if err := command("docker", append(kind.remove, names...)...); err != nil {
				lastErr = err
			}
		}
		if !found && pass > 0 {
			return nil
		}
		time.Sleep(settle)
	}
	return lastErr
}

// list returns what a docker command prints on stdout, one name per field.
func list(args ...string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	proc.SetGroup(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker %s: %w", strings.Join(args, " "), err)
	}
	return strings.Fields(string(out)), nil
}
