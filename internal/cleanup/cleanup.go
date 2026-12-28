// Package cleanup makes sure a run leaves nothing behind.
//
// Every process, container, worktree and directory is registered here. A second
// process, the watchdog, holds the same list and reads from a pipe. The pipe
// closes when effectdiff dies for whatever reason, including a panic in any
// goroutine and SIGKILL, and the watchdog then removes what is left.
package cleanup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"sync"
	"syscall"

	"github.com/YusufDrymz/effectdiff/internal/proc"
)

// WatchdogArg is the hidden argument that turns the binary into the watchdog.
const WatchdogArg = "__watchdog"

var errClosed = errors.New("the run is already shutting down")

type message struct {
	ID       int       `json:"id"`
	Resource *Resource `json:"resource,omitempty"` // nil: the resource is gone
}

// Registry tracks the resources of one run.
type Registry struct {
	mu       sync.Mutex
	next     int
	live     map[int]Resource
	closed   bool
	pipe     io.WriteCloser
	enc      *json.Encoder
	watchdog *exec.Cmd
}

// New starts the watchdog and returns an empty registry.
func New() (*Registry, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, WatchdogArg)
	cmd.Dir = os.TempDir() // do not keep the user's directory busy
	proc.Detach(cmd)
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the cleanup watchdog: %w", err)
	}
	return &Registry{live: map[int]Resource{}, pipe: pipe, enc: json.NewEncoder(pipe), watchdog: cmd}, nil
}

// Add registers r. Except for processes, call it before creating the resource:
// removing something that does not exist is harmless. If the creation fails
// because the thing exists already, Drop it, it is not ours.
func (g *Registry) Add(r Resource) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return 0, errClosed
	}
	id := g.next
	if err := g.enc.Encode(message{ID: id, Resource: &r}); err != nil {
		return 0, fmt.Errorf("cleanup watchdog is gone: %w", err)
	}
	g.next++
	g.live[id] = r
	return id, nil
}

// Drop forgets a resource that no longer exists.
func (g *Registry) Drop(id int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.live[id]; !ok {
		return
	}
	delete(g.live, id)
	_ = g.enc.Encode(message{ID: id})
}

// Release removes one resource now.
func (g *Registry) Release(id int) error {
	g.mu.Lock()
	r, ok := g.live[id]
	g.mu.Unlock()
	if !ok {
		return nil
	}
	err := r.release()
	g.Drop(id)
	return err
}

// Close removes everything that is left and stops the watchdog.
func (g *Registry) Close() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	live := make(map[int]Resource, len(g.live))
	for id, r := range g.live {
		live[id] = r
	}
	g.mu.Unlock()

	err := releaseAll(live, g.Drop)
	_ = g.pipe.Close()
	_ = g.watchdog.Wait()
	return err
}

func releaseAll(live map[int]Resource, done func(int)) error {
	var (
		mu   sync.Mutex
		errs []error
	)
	for _, kinds := range phases {
		var wg sync.WaitGroup
		for id, r := range live {
			if !slices.Contains(kinds, r.Kind) {
				continue
			}
			release := func() {
				if err := r.release(); err != nil {
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
				}
				done(id)
			}
			// git locks its worktree list, so those go one at a time.
			if r.Kind == Worktree {
				release()
			} else {
				wg.Go(release)
			}
		}
		wg.Wait()
	}
	return errors.Join(errs...)
}

// Watch is the watchdog. It returns once the other side of in is gone and
// everything it left behind is removed.
func Watch(in io.Reader) error {
	signal.Ignore(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	live := map[int]Resource{}
	for dec := json.NewDecoder(in); ; {
		var m message
		// A half-written message means the writer died, same as EOF.
		if err := dec.Decode(&m); err != nil {
			break
		}
		if m.Resource == nil {
			delete(live, m.ID)
		} else {
			live[m.ID] = *m.Resource
		}
	}
	return releaseAll(live, func(int) {})
}
