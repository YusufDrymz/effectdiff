package cleanup

import (
	"context"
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
	Run  string `json:"run,omitempty"`  // run id on the labels of a compose project
}

func (r Resource) release() error {
	switch r.Kind {
	case Process:
		stopGroup(r.PID)
		return nil
	case Container:
		// -v also drops anonymous volumes the image declares.
		return command("docker", "rm", "-f", "-v", r.Name)
	case Compose:
		return removeProject(r.Name, r.Run)
	case Image:
		return command("docker", "image", "rm", "-f", r.Name)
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
