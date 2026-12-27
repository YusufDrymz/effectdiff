package runtime

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/proc"
)

// RunLabel marks every container and image, so a run only ever touches its own.
const RunLabel = "effectdiff.run"

func startContainer(ctx context.Context, reg *cleanup.Registry, spec Spec) (*Instance, error) {
	svc := spec.Service
	name := "effectdiff-" + spec.RunID + "-" + spec.Name
	label := RunLabel + "=" + spec.RunID

	if _, err := reg.Add(cleanup.Resource{Kind: cleanup.Image, Name: name}); err != nil {
		return nil, err
	}
	if out, err := docker(ctx, nil, spec.Dir, "build", "--label", label, "-t", name, "-f", svc.Dockerfile, "."); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &LogError{fmt.Sprintf("docker build failed: %v", err), lastLines(out)}
	}

	vars := map[string]string{config.PortVar: strconv.Itoa(svc.Port)}
	env, err := serviceEnv(svc.Env, vars)
	if err != nil {
		return nil, err
	}
	args := []string{"create", "--name", name, "--label", label, "-p", "127.0.0.1::" + strconv.Itoa(svc.Port)}
	for _, kv := range env {
		// Only the name goes on the command line, where other users could read it.
		key, _, _ := strings.Cut(kv, "=")
		args = append(args, "-e", key)
	}
	if _, err := reg.Add(cleanup.Resource{Kind: cleanup.Container, Name: name}); err != nil {
		return nil, err
	}
	// Not cancelled half way: the daemon could finish creating the container after
	// it was already cleaned up.
	createCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if out, err := docker(createCtx, env, "", append(args, name)...); err != nil {
		return nil, &LogError{fmt.Sprintf("docker create failed: %v", err), lastLines(out)}
	}
	if out, err := docker(ctx, nil, "", "start", name); err != nil {
		return nil, &LogError{fmt.Sprintf("docker start failed: %v", err), lastLines(out)}
	}

	done := make(chan struct{})
	var status string
	go func() {
		defer close(done)
		out, err := docker(context.WithoutCancel(ctx), nil, "", "wait", name)
		if status = "exit status " + strings.TrimSpace(out); err != nil {
			status = "container is gone"
		}
	}()
	logs := func() string {
		out, _ := docker(context.WithoutCancel(ctx), nil, "", "logs", "--tail", strconv.Itoa(tailLines), name)
		return lastLines(out)
	}
	inst := &Instance{
		done: done,
		exit: func() error { return &LogError{"service exited: " + status, logs()} },
	}

	out, err := docker(ctx, nil, "", "port", name, strconv.Itoa(svc.Port)+"/tcp")
	if err != nil {
		// A container that exits right away has no published port any more.
		return nil, &LogError{"service exited before it was ready", logs()}
	}
	address, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	inst.URL = "http://" + strings.TrimSpace(address)
	if err := waitReady(ctx, inst, svc); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &LogError{err.Error(), logs()}
	}
	return inst, nil
}

func docker(ctx context.Context, env []string, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	proc.SetGroup(cmd)
	err := cmd.Run()
	return out.String(), err
}
