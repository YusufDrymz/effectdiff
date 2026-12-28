// Package compose gives each version of the service its own copy of the user's
// docker compose environment. The user's files and running project are never
// changed, and the copy never writes to their data.
package compose

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Service is one service of a project.
type Service struct {
	Name  string
	Image string
	// Ports maps a TCP port of the container to where it is reachable. After Up
	// that is a random port on 127.0.0.1. After Read it is what the file asks
	// for, and empty for a port that is not published.
	Ports map[int]string
	Env   map[string]string
}

// Project is a compose project.
type Project struct {
	Name     string
	Warnings []string // what the copy does differently from the user's file
	services map[string]Service
}

// Service returns the service with this name.
func (p *Project) Service(name string) (Service, bool) {
	s, ok := p.services[name]
	return s, ok
}

// Services returns all services, sorted by name.
func (p *Project) Services() []Service {
	out := make([]Service, 0, len(p.services))
	for _, name := range sortedKeys(p.services) {
		out = append(out, p.services[name])
	}
	return out
}

// Read parses compose files the way docker compose does, without starting
// anything. Relative file names are relative to dir.
func Read(ctx context.Context, files []string, dir string) (*Project, error) {
	c, err := newClient(ctx, files, dir, nil)
	if err != nil {
		return nil, err
	}
	m, err := c.config(ctx, "")
	if err != nil {
		return nil, err
	}
	p := &Project{Name: str(m["name"]), services: map[string]Service{}}
	for name, v := range object(m["services"]) {
		svc := object(v)
		s := Service{Name: name, Image: unescape(str(svc["image"])), Ports: map[int]string{}, Env: environment(svc)}
		for _, port := range declaredPorts(svc) {
			if port.protocol == "tcp" && (s.Ports[port.target] == "" || port.published != "") {
				s.Ports[port.target] = port.address()
			}
		}
		p.services[name] = s
	}
	return p, nil
}

func environment(svc map[string]any) map[string]string {
	env := map[string]string{}
	for name, v := range object(svc["environment"]) {
		// null is a variable the file only passes on, and it is not set.
		if value, ok := v.(string); ok {
			env[name] = unescape(value)
		}
	}
	return env
}

// unescape undoes what "compose config" does so that its output can be read again.
func unescape(s string) string { return strings.ReplaceAll(s, "$$", "$") }

type port struct {
	target    int
	protocol  string
	hostIP    string
	published string // empty when the file does not choose one
}

func (p port) address() string {
	if p.published == "" {
		return ""
	}
	host := p.hostIP
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	return host + ":" + p.published
}

// declaredPorts returns the ports of "ports" and "expose".
func declaredPorts(svc map[string]any) []port {
	var out []port
	for _, v := range list(svc["ports"]) {
		m := object(v)
		target, err := strconv.Atoi(scalar(m["target"]))
		if err != nil {
			continue
		}
		out = append(out, port{target, protocol(str(m["protocol"])), str(m["host_ip"]), scalar(m["published"])})
	}
	for _, v := range list(svc["expose"]) {
		for _, target := range portRange(scalar(v)) {
			out = append(out, target)
		}
	}
	return out
}

// portRange reads "80", "80/udp" and "8000-8002".
func portRange(s string) []port {
	numbers, proto, _ := strings.Cut(s, "/")
	first, last, isRange := strings.Cut(numbers, "-")
	from, err := strconv.Atoi(first)
	to := from
	if err == nil && isRange {
		to, err = strconv.Atoi(last)
	}
	if err != nil {
		return nil
	}
	var out []port
	for n := from; n <= to; n++ {
		out = append(out, port{target: n, protocol: protocol(proto)})
	}
	return out
}

func protocol(s string) string {
	if s == "" {
		return "tcp"
	}
	return strings.ToLower(s)
}

func absolute(path, dir string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
