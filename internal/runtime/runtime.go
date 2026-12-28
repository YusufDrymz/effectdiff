// Package runtime builds, starts and watches one version of the service.
package runtime

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
)

// Spec says what to run.
type Spec struct {
	RunID   string
	Name    string // "base" or "head"
	Dir     string // checkout, relative paths in the config start here
	LogDir  string
	Service config.Service
	Vars    map[string]string // addresses of the dependencies
	Extra   []string          // variables that the config can override
	Mounts  []Mount           // for a container, read-only
	Image   string            // name of the version whose image to run, empty: Name
}

// Mount makes a directory of this machine visible in a container.
type Mount struct{ From, To string }

// Instance is a running service that answered its readiness check.
type Instance struct {
	URL  string
	done <-chan struct{}
	exit func() error
}

// Done is closed when the service exits.
func (i *Instance) Done() <-chan struct{} { return i.done }

// Err explains why the service exited. Call it after Done is closed.
func (i *Instance) Err() error { return i.exit() }

// LogError is a failure whose reason is most likely in the service's own output.
type LogError struct {
	Msg string
	Log string // last lines, may be empty
}

func (e *LogError) Error() string {
	if e.Log == "" {
		return e.Msg + " (it printed nothing)"
	}
	return e.Msg + "\n\n    " + strings.ReplaceAll(e.Log, "\n", "\n    ") + "\n"
}

// Build runs the build step. Whatever it creates is registered in reg.
func Build(ctx context.Context, reg *cleanup.Registry, spec Spec) error {
	if spec.Service.Dockerfile != "" {
		return buildImage(ctx, reg, spec)
	}
	if spec.Service.Build == "" {
		return nil
	}
	return Command{Title: "build", Line: spec.Service.Build, Dir: spec.Dir, Log: spec.logFile("build")}.Run(ctx, reg)
}

// Start starts the service and waits until it is ready. Whatever it creates is
// registered in reg, also when it fails.
func Start(ctx context.Context, reg *cleanup.Registry, spec Spec) (*Instance, error) {
	if spec.Service.Dockerfile != "" {
		return startContainer(ctx, reg, spec)
	}
	return startCommand(ctx, reg, spec)
}

// Command is a shell command that is expected to end.
type Command struct {
	Title string // used in errors
	Line  string
	Dir   string
	Env   []string // added to the environment
	Log   string
}

// Run fails with a LogError when the command does.
func (c Command) Run(ctx context.Context, reg *cleanup.Registry) error {
	p, err := startProcess(reg, process{line: c.Line, dir: c.Dir, env: append(os.Environ(), c.Env...), log: c.Log})
	if err != nil {
		return err
	}
	if err := p.wait(ctx, reg); err != nil {
		return err
	}
	if p.err != nil {
		return &LogError{fmt.Sprintf("%s failed: %v", c.Title, p.err), tail(p.log)}
	}
	return nil
}

func startCommand(ctx context.Context, reg *cleanup.Registry, spec Spec) (*Instance, error) {
	svc := spec.Service
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	vars := spec.vars(port)
	line, err := config.Expand(svc.Start, vars)
	if err != nil {
		return nil, err
	}
	env, err := spec.serviceEnv(vars)
	if err != nil {
		return nil, err
	}
	// If the service opens its usual port instead of the one it was given, say so.
	usualPortWasFree := svc.Port != 0 && !listening(svc.Port)

	p, err := startProcess(reg, process{line: line, dir: spec.Dir, env: append(os.Environ(), env...), log: spec.logFile("service")})
	if err != nil {
		return nil, err
	}
	inst := &Instance{
		URL:  "http://localhost:" + strconv.Itoa(port),
		done: p.done,
		exit: func() error { return &LogError{"service exited: " + exitText(p.err), tail(p.log)} },
	}
	if err := waitReady(ctx, inst, svc); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		msg := err.Error()
		if usualPortWasFree && listening(svc.Port) {
			msg += fmt.Sprintf("; something opened port %d meanwhile: the service has to listen on $PORT or {{ %s }}", svc.Port, config.PortVar)
		}
		return nil, &LogError{msg, tail(p.log)}
	}
	return inst, nil
}

func (s Spec) logFile(step string) string {
	return s.LogDir + string(os.PathSeparator) + s.Name + "-" + step + ".log"
}

// Env returns the variables of the service for commands that run before it, such
// as migrations. It has no port yet.
func (s Spec) Env(vars map[string]string) ([]string, error) {
	s.Vars = vars
	return s.serviceEnv(s.vars(0))
}

// serviceEnv returns PORT, the extra and the configured variables. The latter
// come last so the config can override the others.
func (s Spec) serviceEnv(vars map[string]string) ([]string, error) {
	out := append([]string{"PORT=" + vars[config.PortVar]}, s.Extra...)
	for name, value := range s.Service.Env {
		v, err := config.Expand(value, vars)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out = append(out, name+"="+v)
	}
	return out, nil
}

func exitText(err error) string {
	if err == nil {
		return "exit status 0"
	}
	return err.Error()
}

func readyURL(base, path string) (string, error) {
	if path == "" {
		path = "/"
	}
	ref, err := url.Parse(path)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	return u.ResolveReference(ref).String(), nil
}

const (
	probeInterval = 100 * time.Millisecond
	probeTimeout  = 2 * time.Second
)
