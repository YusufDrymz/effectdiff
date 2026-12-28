package runtime

import (
	"context"
	"os"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/proc"
)

type process struct {
	line string // shell command
	dir  string
	env  []string
	log  string // file that gets stdout and stderr

	id   int
	done chan struct{}
	err  error // set before done is closed
}

func startProcess(reg *cleanup.Registry, p process) (*process, error) {
	// A file instead of a pipe: Wait does not hang on children that keep it open.
	out, err := os.Create(p.log)
	if err != nil {
		return nil, err
	}
	defer func() { _ = out.Close() }()

	cmd := proc.Shell(p.line)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = p.dir, p.env, out, out
	proc.SetGroup(cmd)
	open, release, err := proc.Gate(cmd)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p.done = make(chan struct{})
	p.id, err = reg.Add(cleanup.Resource{Kind: cleanup.Process, PID: cmd.Process.Pid})
	if err != nil {
		proc.Kill(cmd.Process.Pid)
		_ = cmd.Wait()
		return nil, err
	}
	open()
	go func() {
		p.err = cmd.Wait()
		// The shell is gone, what it left in the background goes too.
		proc.Kill(cmd.Process.Pid)
		reg.Drop(p.id)
		close(p.done)
	}()
	return &p, nil
}

// wait blocks until the process exits, or stops it when ctx ends.
func (p *process) wait(ctx context.Context, reg *cleanup.Registry) error {
	select {
	case <-p.done:
	case <-ctx.Done():
		_ = reg.Release(p.id)
		<-p.done
	}
	return ctx.Err()
}
