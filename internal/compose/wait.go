package compose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
)

const (
	pollInterval = 200 * time.Millisecond
	probeTimeout = 300 * time.Millisecond
)

type container struct {
	ID    string
	State struct {
		Status   string
		ExitCode int
		Health   *struct{ Status string }
	}
	Config          struct{ Labels map[string]string }
	NetworkSettings struct {
		Ports map[string][]struct{ HostIP, HostPort string }
	}
}

func (c container) service() string { return c.Config.Labels["com.docker.compose.service"] }

func (c container) failed() bool {
	if c.State.Status == "exited" || c.State.Status == "dead" {
		return c.State.ExitCode != 0
	}
	return c.State.Health != nil && c.State.Health.Status == "unhealthy"
}

// address of a published TCP port, or "".
func (c container) address(port int) string {
	for _, b := range c.NetworkSettings.Ports[strconv.Itoa(port)+"/tcp"] {
		if b.HostIP == "127.0.0.1" {
			return net.JoinHostPort(b.HostIP, b.HostPort)
		}
	}
	return ""
}

// containers returns the containers of the copy, by name.
func (s *starter) containers(ctx context.Context) ([]container, error) {
	ids, err := docker.Run(ctx, "ps", "-a", "-q",
		"--filter", "label="+docker.RunLabel+"="+s.t.runID,
		"--filter", "label=com.docker.compose.project="+s.project)
	if err != nil || strings.TrimSpace(ids) == "" {
		return nil, err
	}
	out, err := docker.Run(ctx, append([]string{"inspect", "--type", "container"}, strings.Fields(ids)...)...)
	if err != nil {
		return nil, err
	}
	var all []container
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		return nil, fmt.Errorf("docker inspect: %w", err)
	}
	// Stable choice between replicas: the one with number 1 wins.
	slices.SortFunc(all, func(a, b container) int {
		return strings.Compare(a.Config.Labels["com.docker.compose.container-number"], b.Config.Labels["com.docker.compose.container-number"])
	})
	return all, nil
}

// wait returns the services once every container is healthy, accepts connections
// or has done its work.
func (s *starter) wait(ctx context.Context, images map[string]image, declared map[string][]port) (map[string]Service, error) {
	for {
		all, err := s.containers(ctx)
		if err != nil {
			return nil, err
		}
		pending := ""
		for _, c := range all {
			name := c.service()
			if c.failed() {
				return nil, fmt.Errorf("service %s failed", name)
			}
			switch {
			case c.State.Status == "exited": // a one-off job such as a migration
			case c.State.Health != nil && c.State.Health.Status == "healthy":
			case c.State.Health == nil && c.State.Status == "running" && accepting(c, declared[name]):
			default:
				pending = name
			}
		}
		if pending == "" {
			return s.services(all, images), nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("service %s was not ready after %s", pending, startTimeout)
		case <-time.After(pollInterval):
		}
	}
}

// accepting checks the ports of the file. Without any, one of the ports of the
// image is enough: images often declare more than they open.
func accepting(c container, declared []port) bool {
	want := 0
	for _, p := range declared {
		if address := c.address(p.target); p.protocol == "tcp" && address != "" {
			want++
			if !open(address) {
				return false
			}
		}
	}
	if want > 0 {
		return true
	}
	published := false
	for key := range c.NetworkSettings.Ports {
		number, proto, _ := strings.Cut(key, "/")
		n, _ := strconv.Atoi(number)
		if address := c.address(n); proto == "tcp" && address != "" {
			published = true
			if open(address) {
				return true
			}
		}
	}
	return !published
}

// open reports whether something in the container listens. Docker accepts
// connections for a published port even when nothing does, and then closes them.
func open(address string) bool {
	conn, err := net.DialTimeout("tcp", address, probeTimeout)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(probeTimeout))
	n, err := conn.Read(make([]byte, 1))
	var timeout net.Error
	return n > 0 || errors.As(err, &timeout) && timeout.Timeout()
}

func (s *starter) services(all []container, images map[string]image) map[string]Service {
	out := map[string]Service{}
	for name, v := range object(s.t.model["services"]) {
		svc := object(v)
		service := Service{Name: name, Image: unescape(str(svc["image"])), Ports: map[int]string{}, Env: environment(svc)}
		i := slices.IndexFunc(all, func(c container) bool { return c.service() == name })
		for _, p := range declaredPorts(svc) {
			if i >= 0 && p.protocol == "tcp" {
				if address := all[i].address(p.target); address != "" {
					service.Ports[p.target] = address
				}
			}
		}
		out[name] = service
	}
	return out
}

// startError adds the last log lines of what went wrong.
func (s *starter) startError(ctx context.Context, cause error) error {
	all, err := s.containers(ctx)
	if err != nil {
		return s.fail(ctx, "start of "+s.project, cause)
	}
	// A failed container explains more than one that is only not ready yet.
	i := slices.IndexFunc(all, container.failed)
	if i < 0 {
		i = slices.IndexFunc(all, func(c container) bool { return strings.Contains(cause.Error(), "service "+c.service()+" ") })
	}
	if i < 0 {
		return s.fail(ctx, "start of "+s.project, cause)
	}
	out, _ := docker.Run(ctx, "logs", "--tail", "20", all[i].ID)
	if strings.TrimSpace(out) == "" {
		out = s.log.String()
	}
	return &runtime.LogError{Msg: "service " + all[i].service() + " did not start", Log: lastLines(out)}
}
