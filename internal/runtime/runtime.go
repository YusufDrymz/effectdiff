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
}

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

// Start builds and starts the service and waits until it is ready. Whatever it
// creates is registered in reg, also when it fails.
func Start(ctx context.Context, reg *cleanup.Registry, spec Spec) (*Instance, error) {
	if spec.Service.Dockerfile != "" {
		return startContainer(ctx, reg, spec)
	}
	return startCommand(ctx, reg, spec)
}

func startCommand(ctx context.Context, reg *cleanup.Registry, spec Spec) (*Instance, error) {
	svc := spec.Service
	if svc.Build != "" {
		p, err := startProcess(reg, process{line: svc.Build, dir: spec.Dir, env: os.Environ(), log: spec.logFile("build")})
		if err != nil {
			return nil, err
		}
		if err := p.wait(ctx, reg); err != nil {
			return nil, err
		}
		if p.err != nil {
			return nil, &LogError{fmt.Sprintf("build failed: %v", p.err), tail(p.log)}
		}
	}

	port, err := freePort()
	if err != nil {
		return nil, err
	}
	vars := map[string]string{config.PortVar: strconv.Itoa(port)}
	line, err := config.Expand(svc.Start, vars)
	if err != nil {
		return nil, err
	}
	env, err := serviceEnv(svc.Env, vars)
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

// serviceEnv returns PORT and the configured variables. PORT comes first so the
// config can override it.
func serviceEnv(env, vars map[string]string) ([]string, error) {
	out := []string{"PORT=" + vars[config.PortVar]}
	for name, value := range env {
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
