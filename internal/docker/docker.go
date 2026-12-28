// Package docker runs the docker command line client.
package docker

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/proc"
)

// RunLabel marks every container and image, so a run only ever touches its own.
const RunLabel = "effectdiff.run"

// HostName is how a container reaches the machine it runs on.
const HostName = "host.docker.internal"

// Error is a failed docker command.
type Error struct {
	Action string
	Err    error
	Output string
}

func (e *Error) Error() string {
	return "docker " + e.Action + " failed: " + e.Err.Error() + ": " + strings.TrimSpace(e.Output)
}

func (e *Error) Unwrap() error { return e.Err }

// Cmd is one call of the client.
type Cmd struct {
	Args  []string
	Env   []string // added to the environment of the client
	Dir   string
	Stdin io.Reader
}

// Run returns stdout and stderr together. The error is an *Error.
func (c Cmd) Run(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", c.Args...)
	cmd.Dir, cmd.Stdin = c.Dir, c.Stdin
	cmd.Env = append(os.Environ(), c.Env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	proc.SetGroup(cmd)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return out.String(), &Error{c.Args[0], err, out.String()}
	}
	return out.String(), nil
}

// Run is a call without special needs.
func Run(ctx context.Context, args ...string) (string, error) {
	return Cmd{Args: args}.Run(ctx)
}

// Container describes a container to start.
type Container struct {
	RunID string
	Name  string
	Image string
	Port  int      // published on a free port of the loopback interface
	Env   []string // KEY=value
	Flags []string
	Args  []string
}

// Start creates and starts a container that is removed when the run ends.
func Start(ctx context.Context, reg *cleanup.Registry, c Container) error {
	args := []string{"create", "--name", c.Name, "--label", RunLabel + "=" + c.RunID, "-p", "127.0.0.1::" + strconv.Itoa(c.Port),
		// Docker Desktop knows the name already, plain Linux does not.
		"--add-host", HostName + ":host-gateway"}
	for _, kv := range c.Env {
		// Only the name goes on the command line, where other users could read it.
		key, _, _ := strings.Cut(kv, "=")
		args = append(args, "-e", key)
	}
	args = append(append(append(args, c.Flags...), c.Image), c.Args...)

	if _, err := reg.Add(cleanup.Resource{Kind: cleanup.Container, Name: c.Name, Run: c.RunID}); err != nil {
		return err
	}
	// Not cancelled half way: the daemon could finish creating the container after
	// it was already cleaned up.
	createCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if _, err := (Cmd{Args: args, Env: c.Env}).Run(createCtx); err != nil {
		return err
	}
	_, err := Run(ctx, "start", c.Name)
	return err
}

// Pull fetches an image unless it is already there. started is called before a
// download, which can take a while.
func Pull(ctx context.Context, image string, started func()) error {
	if _, err := Run(ctx, "image", "inspect", image); err == nil {
		return nil
	}
	if started != nil {
		started()
	}
	_, err := Run(ctx, "pull", "--quiet", image)
	return err
}

// Address returns where a published port can be reached from the host.
func Address(ctx context.Context, name string, port int) (string, error) {
	out, err := Run(ctx, "port", name, strconv.Itoa(port)+"/tcp")
	if err != nil {
		return "", err
	}
	address, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(address), nil
}

// Listen opens a port that containers can reach under HostName. Docker Desktop
// forwards that name to the loopback interface. On Linux it is the address of
// the bridge, which other machines cannot reach either.
func Listen(ctx context.Context) (net.Listener, error) {
	if runtime.GOOS == "linux" {
		out, err := Run(ctx, "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}")
		if err == nil {
			if l, err := net.Listen("tcp", net.JoinHostPort(strings.TrimSpace(out), "0")); err == nil {
				return l, nil
			}
		}
	}
	return net.Listen("tcp", "127.0.0.1:0")
}
