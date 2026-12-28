package database

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
)

const redisPort = 6379

// Redis is a running Redis or Valkey server.
type Redis struct {
	spec      Spec
	container string
	addr      string
	password  string // empty without one
}

// StartRedis starts an empty server and waits until it answers.
func StartRedis(ctx context.Context, reg *cleanup.Registry, spec Spec) (*Redis, error) {
	r := &Redis{spec: spec, container: spec.containerName()}
	image := spec.Dependency.ImageOf(spec.Key)
	if err := docker.Pull(ctx, image, nil); err != nil {
		return nil, err
	}
	err := docker.Start(ctx, reg, docker.Container{RunID: spec.RunID, Name: r.container, Image: image, Port: redisPort})
	if err != nil {
		return nil, err
	}
	if r.addr, err = docker.Address(ctx, r.container, redisPort); err != nil {
		return nil, r.failed(ctx, "did not start")
	}
	return r, r.wait(ctx)
}

func (r *Redis) wait(ctx context.Context) error {
	for deadline := time.Now().Add(startTimeout); ; time.Sleep(50 * time.Millisecond) {
		if _, err := r.cli(ctx, "ping"); err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return r.failed(ctx, fmt.Sprintf("was not ready after %s", startTimeout))
		}
	}
}

func (r *Redis) cli(ctx context.Context, args string) (string, error) {
	call := []string{"exec"}
	if r.password != "" {
		call = append(call, "-e", "REDISCLI_AUTH="+r.password)
	}
	return docker.Run(ctx, append(call, r.container, "sh", "-c", "exec $(command -v valkey-cli || command -v redis-cli) -e "+args)...)
}

func (r *Redis) failed(ctx context.Context, what string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	out, _ := docker.Run(ctx, "logs", "--tail", "20", r.container)
	return &runtime.LogError{Msg: r.spec.Key + " " + what, Log: strings.TrimSpace(out)}
}

// Key is the name of the dependency in the config.
func (r *Redis) Key() string { return r.spec.Key }

// Addr is where the server listens, without the proxy.
func (r *Redis) Addr() string { return r.addr }

// Vars returns the values for {{ redis.<name>.* }} with the server at addr.
func (r *Redis) Vars(addr string) map[string]string {
	host, port, _ := net.SplitHostPort(addr)
	k := r.spec.Key + "."
	url := "redis://" + addr + "/0"
	if r.password != "" {
		url = connectionURL("redis", "", r.password, addr, "0")
	}
	return map[string]string{k + "url": url, k + "host": host, k + "port": port}
}

// Setup runs the setup steps. env is what the service will get, with the direct
// address of the server.
func (r *Redis) Setup(ctx context.Context, reg *cleanup.Registry, env []string, vars map[string]string) error {
	return r.spec.setup(ctx, reg, env, vars, func(context.Context, string, *os.File) error {
		return errors.New("there is no SQL in " + r.spec.Key)
	})
}

// Tables returns the number of keys.
func (r *Redis) Tables(ctx context.Context) (int, error) {
	out, err := r.cli(ctx, "dbsize")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}
