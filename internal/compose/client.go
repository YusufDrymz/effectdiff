package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/proc"
)

// The first version that writes depends_on.required, which the copy relies on.
const minMajor, minMinor = 2, 20

// client runs "docker compose" for one set of files.
type client struct {
	files []string
	dir   string // where the client runs
	base  string // project directory: where .env and relative paths are looked up
	env   []string
}

func newClient(ctx context.Context, files []string, dir string, env []string) (*client, error) {
	if len(files) == 0 {
		return nil, errors.New("no compose file given")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	c := &client{dir: dir, env: env}
	for _, f := range files {
		f = absolute(f, dir)
		if _, err := os.Stat(f); err != nil {
			return nil, fmt.Errorf("compose file: %w", err)
		}
		c.files = append(c.files, f)
	}
	c.base = filepath.Dir(c.files[0])
	return c, checkVersion(ctx)
}

func checkVersion(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "docker", "compose", "version", "--short")
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("docker compose is not available, install Docker Compose %d.%d or later: %w", minMajor, minMinor, err)
	}
	return supported(strings.TrimSpace(string(out)))
}

func supported(version string) error {
	var major, minor int
	parts := strings.SplitN(strings.TrimPrefix(version, "v"), ".", 3)
	if len(parts) >= 2 {
		major, _ = strconv.Atoi(parts[0])
		minor, _ = strconv.Atoi(parts[1])
	}
	if major > minMajor || major == minMajor && minor >= minMinor {
		return nil
	}
	return fmt.Errorf("docker compose %s is too old, version %d.%d or later is needed", version, minMajor, minMinor)
}

// config returns the resolved model of the user's files. An empty project keeps
// the name docker compose would give it.
func (c *client) config(ctx context.Context, project string) (map[string]any, error) {
	var args []string
	if project != "" {
		args = append(args, "-p", project)
	}
	for _, f := range c.files {
		args = append(args, "-f", f)
	}
	cmd := exec.CommandContext(ctx, "docker", append(append([]string{"compose"}, args...), "config", "--format", "json")...)
	cmd.Dir, cmd.Env = c.dir, append(os.Environ(), c.env...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs // warnings must not end up in the JSON
	proc.SetGroup(cmd)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("docker compose config failed: %w: %s", err, strings.TrimSpace(errs.String()))
	}
	m, err := decode(out.Bytes())
	if err != nil {
		return nil, fmt.Errorf("docker compose config: %w", err)
	}
	return m, nil
}

func decode(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var m map[string]any
	return m, dec.Decode(&m)
}

// run is a command on a written project file. The process is registered, so that
// it cannot go on creating things after effectdiff is gone.
func (c *client) run(ctx context.Context, reg *cleanup.Registry, log io.Writer, project, file string, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", append([]string{"compose", "-p", project, "-f", file, "--project-directory", c.base}, args...)...)
	cmd.Dir, cmd.Env = c.dir, append(os.Environ(), c.env...)
	cmd.Stdout, cmd.Stderr = log, log
	proc.SetGroup(cmd)
	// compose is a child of the docker client, so the whole group has to end.
	cmd.Cancel = func() error {
		proc.Kill(cmd.Process.Pid)
		return nil
	}
	cmd.WaitDelay = time.Second
	open, release, err := proc.Gate(cmd)
	if err != nil {
		return err
	}
	defer release()
	if err := cmd.Start(); err != nil {
		return err
	}
	id, err := reg.Add(cleanup.Resource{Kind: cleanup.Process, PID: cmd.Process.Pid})
	if err != nil {
		_ = cmd.Cancel()
		_ = cmd.Wait()
		return err
	}
	defer reg.Drop(id)
	open()
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
