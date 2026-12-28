package cleanup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/proc"
)

// Kind says how a resource is removed.
type Kind string

// The kinds of resources a run can leave behind.
const (
	Process   Kind = "process"
	Container Kind = "container"
	Image     Kind = "image"
	Worktree  Kind = "worktree"
	Dir       Kind = "dir"
	// Compose is the containers, networks and volumes of a compose project.
	Compose Kind = "compose"
)

// Things that use files go first, the files themselves last.
// A compose project goes after the processes, so no client is left creating it.
var phases = [][]Kind{{Process, Container}, {Compose}, {Image}, {Worktree}, {Dir}}

const (
	stopGrace      = 5 * time.Second
	commandTimeout = 30 * time.Second
)

// Resource is something that has to be gone when the run ends.
type Resource struct {
	Kind Kind   `json:"kind"`
	Name string `json:"name,omitempty"` // container, image, path or compose project
	Repo string `json:"repo,omitempty"` // repository a worktree belongs to
	PID  int    `json:"pid,omitempty"`  // process group
	Run  string `json:"run,omitempty"`  // run id on the labels of a container, image or project
}

func (r Resource) release() error {
	switch r.Kind {
	case Process:
		stopGroup(r.PID)
		return nil
	case Container:
		// -v also drops anonymous volumes the image declares.
		return r.removeOwn("container", "rm", "-f", "-v")
	case Compose:
		return removeProject(r.Name, r.Run)
	case Image:
		return r.removeOwn("image", "image", "rm", "-f")
	case Worktree:
		// Not "worktree prune": that would also drop other worktrees of the user
		// whose directory happens to be missing right now.
		err := command("git", "-C", r.Repo, "worktree", "remove", "--force", "--force", r.Name)
		if rmErr := os.RemoveAll(r.Name); rmErr != nil {
			return rmErr
		}
		return err
	case Dir:
		return os.RemoveAll(r.Name)
	}
	return fmt.Errorf("unknown resource kind %q", r.Kind)
}

// removeOwn removes a container or image only if it carries the label of the
// run. Resources are registered before they are created, so the name alone can
// belong to something that was there already and made the creation fail.
func (r Resource) removeOwn(object string, remove ...string) error {
	if r.Run == "" {
		return fmt.Errorf("%s %q: the run is needed to tell whose it is", object, r.Name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", object, "inspect", "--format", `{{index .Config.Labels "effectdiff.run"}}`, r.Name)
	proc.SetGroup(cmd)
	out, err := cmd.Output()
	if err != nil {
		var failed *exec.ExitError
		if errors.As(err, &failed) && strings.Contains(strings.ToLower(string(failed.Stderr)), "no such") {
			return nil
		}
		return fmt.Errorf("docker %s inspect %s: %w", object, r.Name, err)
	}
	if strings.TrimSpace(string(out)) != r.Run {
		return nil
	}
	return command("docker", append(remove, r.Name)...)
}

func stopGroup(pgid int) {
	proc.Terminate(pgid)
	for deadline := time.Now().Add(stopGrace); time.Now().Before(deadline); {
		if !proc.Alive(pgid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	proc.Kill(pgid)
}

func command(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	proc.SetGroup(cmd)
	out, err := cmd.CombinedOutput()
	if err == nil || alreadyGone(string(out)) {
		return nil
	}
	return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
}

// alreadyGone covers resources that were registered but never came to exist.
func alreadyGone(out string) bool {
	return strings.Contains(out, "No such") || strings.Contains(out, "is not a working tree")
}
