package runtime

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/docker"
)

func (s Spec) containerName() string { return "effectdiff-" + s.RunID + "-" + s.Name }

func (s Spec) imageName() string {
	if s.Image != "" {
		return "effectdiff-" + s.RunID + "-" + s.Image
	}
	return s.containerName()
}

func buildImage(ctx context.Context, reg *cleanup.Registry, spec Spec) error {
	name := spec.containerName()
	if _, err := reg.Add(cleanup.Resource{Kind: cleanup.Image, Name: name, Run: spec.RunID}); err != nil {
		return err
	}
	_, err := docker.Cmd{
		Args: []string{"build", "--label", docker.RunLabel + "=" + spec.RunID, "-t", name, "-f", spec.Service.Dockerfile, "."},
		Dir:  spec.Dir,
	}.Run(ctx)
	return dockerError(ctx, err)
}

func startContainer(ctx context.Context, reg *cleanup.Registry, spec Spec) (*Instance, error) {
	svc, name := spec.Service, spec.containerName()
	env, err := spec.serviceEnv(spec.vars(svc.Port))
	if err != nil {
		return nil, err
	}
	var flags []string
	for _, m := range spec.Mounts {
		flags = append(flags, "--mount", "type=bind,readonly,source="+m.From+",target="+m.To)
	}
	err = docker.Start(ctx, reg, docker.Container{
		RunID: spec.RunID, Name: name, Image: spec.imageName(), Port: svc.Port, Env: env, Flags: flags,
	})
	if err != nil {
		return nil, dockerError(ctx, err)
	}

	done := make(chan struct{})
	var status string
	go func() {
		defer close(done)
		out, err := docker.Run(context.WithoutCancel(ctx), "wait", name)
		if status = "exit status " + strings.TrimSpace(out); err != nil {
			status = "container is gone"
		}
	}()
	logs := func() string {
		out, _ := docker.Run(context.WithoutCancel(ctx), "logs", "--tail", strconv.Itoa(tailLines), name)
		return lastLines(out)
	}
	inst := &Instance{
		done: done,
		exit: func() error { return &LogError{"service exited: " + status, logs()} },
	}
	address, err := docker.Address(ctx, name, svc.Port)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// A container that exits right away has no published port any more.
		return nil, &LogError{"service exited before it was ready", logs()}
	}
	inst.URL = "http://" + address
	if err := waitReady(ctx, inst, svc); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &LogError{err.Error(), logs()}
	}
	return inst, nil
}

// dockerError shows the last lines of what docker printed.
func dockerError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var failed *docker.Error
	if errors.As(err, &failed) {
		return &LogError{fmt.Sprintf("docker %s failed: %v", failed.Action, failed.Err), lastLines(failed.Output)}
	}
	return err
}

func (s Spec) vars(port int) map[string]string {
	vars := map[string]string{config.PortVar: strconv.Itoa(port)}
	for name, value := range s.Vars {
		vars[name] = value
	}
	return vars
}
