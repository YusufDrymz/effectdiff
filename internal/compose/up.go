package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
)

const startTimeout = 3 * time.Minute

var namePart = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Spec describes one copy.
type Spec struct {
	RunID   string
	Version string // "base" or "head"
	Files   []string
	Dir     string   // relative file names are relative to it
	Env     []string // KEY=value, for the variables in the files
	Without []string // services not to start
	LogDir  string
}

// Up starts a private copy of the project and waits until it is healthy. What it
// creates is removed with reg.
func Up(ctx context.Context, reg *cleanup.Registry, spec Spec) (*Project, error) {
	if !namePart.MatchString(spec.RunID) || !namePart.MatchString(spec.Version) {
		return nil, fmt.Errorf("run id %q and version %q must be lower case letters, digits, - or _", spec.RunID, spec.Version)
	}
	project := "effectdiff-" + spec.RunID + "-" + spec.Version
	c, err := newClient(ctx, spec.Files, spec.Dir, spec.Env)
	if err != nil {
		return nil, err
	}
	model, err := c.config(ctx, project)
	if err != nil {
		return nil, err
	}
	t := &transform{runID: spec.RunID, dir: c.base, model: model}
	if err := t.apply(spec.Without); err != nil {
		return nil, err
	}

	tmp, err := os.MkdirTemp("", "effectdiff-compose-")
	if err != nil {
		return nil, err
	}
	if _, err := reg.Add(cleanup.Resource{Kind: cleanup.Dir, Name: tmp}); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	var output bytes.Buffer
	defer func() { writeLog(spec, output.Bytes()) }()
	s := &starter{client: c, reg: reg, t: t, project: project, file: filepath.Join(tmp, "compose.json"), log: &output}

	if err := s.build(ctx); err != nil {
		return nil, s.fail(ctx, "build of "+project, err)
	}
	images, err := s.images(ctx)
	if err != nil {
		return nil, err
	}
	declared := publishImagePorts(t, images)
	if err := s.write(); err != nil {
		return nil, err
	}
	if _, err := reg.Add(cleanup.Resource{Kind: cleanup.Compose, Name: project, Run: spec.RunID}); err != nil {
		return nil, err
	}

	waitCtx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	err = c.run(waitCtx, reg, s.log, project, s.file, "up", "-d", "--no-build", "--quiet-pull")
	var services map[string]Service
	if err == nil {
		services, err = s.wait(waitCtx, declared)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, s.startError(ctx, err)
	}
	return &Project{Name: project, Warnings: t.warnings, services: services}, nil
}

type starter struct {
	client  *client
	reg     *cleanup.Registry
	t       *transform
	project string
	file    string
	log     *bytes.Buffer
}

func (s *starter) write() error {
	data, err := s.t.json()
	if err != nil {
		return err
	}
	return os.WriteFile(s.file, data, 0o600) // holds the variables of the user
}

// One build per image and run, also when both versions start at the same time.
var builds sync.Map // image name -> *sync.Mutex

func (s *starter) build(ctx context.Context) error {
	services := object(s.t.model["services"])
	for _, name := range sortedKeys(services) {
		svc := object(services[name])
		if svc["build"] == nil {
			continue
		}
		if err := s.buildOne(ctx, name, str(svc["image"])); err != nil {
			return err
		}
	}
	for _, v := range services {
		delete(object(v), "build")
	}
	return nil
}

func (s *starter) buildOne(ctx context.Context, service, image string) error {
	lock, _ := builds.LoadOrStore(image, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	if _, err := docker.Run(ctx, "image", "inspect", image); err == nil {
		return nil
	}
	if _, err := s.reg.Add(cleanup.Resource{Kind: cleanup.Image, Name: image, Run: s.t.runID}); err != nil {
		return err
	}
	if err := s.write(); err != nil {
		return err
	}
	return s.client.run(ctx, s.reg, s.log, s.project, s.file, "build", service)
}

type image struct {
	ExposedPorts map[string]any
	Healthcheck  *struct{ Test []string }
}

// images pulls what is missing and returns the configuration of each image.
func (s *starter) images(ctx context.Context) (map[string]image, error) {
	out := map[string]image{}
	for name, v := range object(s.t.model["services"]) {
		svc := object(v)
		ref := unescape(str(svc["image"]))
		if _, done := out[ref]; done {
			continue
		}
		if err := pull(ctx, ref, str(svc["platform"])); err != nil {
			return nil, s.fail(ctx, "pull of the image of "+name, err)
		}
		config, err := docker.Run(ctx, "image", "inspect", "--format", "{{json .Config}}", ref)
		if err != nil {
			return nil, err
		}
		var img image
		if err := json.Unmarshal([]byte(config), &img); err != nil {
			return nil, fmt.Errorf("docker image inspect %s: %w", ref, err)
		}
		out[ref] = img
	}
	return out, nil
}

func pull(ctx context.Context, ref, platform string) error {
	if platform == "" {
		return docker.Pull(ctx, ref, nil)
	}
	_, err := docker.Run(ctx, "pull", "--quiet", "--platform", platform, ref)
	return err
}

// publishImagePorts adds the ports the images declare: services of a compose
// project reach each other without the file mentioning them. It returns the
// ports the file itself declared.
func publishImagePorts(t *transform, images map[string]image) map[string][]port {
	declared := map[string][]port{}
	for name, v := range object(t.model["services"]) {
		svc := object(v)
		ports := declaredPorts(svc)
		declared[name] = ports
		for _, exposed := range sortedKeys(images[unescape(str(svc["image"]))].ExposedPorts) {
			ports = append(ports, portRange(exposed)...)
		}
		t.ports(svc, ports)
	}
	return declared
}

func (s *starter) fail(ctx context.Context, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	out := s.log.String()
	if out == "" {
		out = err.Error()
	}
	return &runtime.LogError{Msg: what + " failed: " + firstLine(err), Log: lastLines(out)}
}

func firstLine(err error) string {
	line, _, _ := strings.Cut(err.Error(), "\n")
	return line
}

func lastLines(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(0, len(lines)-20):], "\n")
}

func writeLog(spec Spec, data []byte) {
	if spec.LogDir == "" {
		return
	}
	// Only a help for debugging, the run does not depend on it.
	_ = os.WriteFile(filepath.Join(spec.LogDir, spec.Version+"-compose.log"), data, 0o600)
}
