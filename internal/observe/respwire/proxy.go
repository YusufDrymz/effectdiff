// Package respwire is a Redis and Valkey proxy that reports the commands it
// sees.
//
// It forwards bytes unchanged and reads along. When it meets something it does
// not understand it stops observing that connection, the traffic goes on.
package respwire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe/budget"
)

const (
	dialTimeout = 30 * time.Second
	keepReply   = 64 // bytes of each string of a reply
)

// Proxy forwards connections to one Redis or Valkey server.
type Proxy struct {
	Upstream  string        // host:port
	OnCommand func(Command) // called from many goroutines
	// OnError reports a connection that is no longer observed.
	OnError func(error)
	// Queued bounds what is held for commands that are not reported yet.
	Queued budget.Queue

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	next   int
	closed bool
	wg     sync.WaitGroup
	busy   atomic.Int64
}

// Busy reports whether a command is running or a transaction is open. Commands
// that wait for another client, such as BLPOP, do not count.
func (p *Proxy) Busy() bool { return p.busy.Load() > 0 }

// Serve accepts connections until l is closed.
func (p *Proxy) Serve(l net.Listener) {
	for {
		c, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(10 * time.Millisecond) // out of file descriptors, for example
			continue
		}
		id, ok := p.admit(c)
		if !ok {
			_ = c.Close()
			return
		}
		go func() {
			defer p.wg.Done()
			defer p.untrack(c)
			if err := p.handle(c, id); err != nil {
				p.report(id, err)
			}
		}()
	}
}

func (p *Proxy) report(id int, err error) {
	if p.OnError != nil {
		p.OnError(fmt.Errorf("connection %d: %w", id, err))
	}
}

// Close ends all connections. The listener belongs to the caller.
func (p *Proxy) Close() {
	p.mu.Lock()
	p.closed = true
	for c := range p.conns {
		_ = c.Close()
	}
	p.mu.Unlock()
	p.wg.Wait()
}

func (p *Proxy) track(c net.Conn) (id int, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.add(c)
}

// admit tracks a client and counts its worker in one step, so that Close cannot
// return between the two.
func (p *Proxy) admit(c net.Conn) (id int, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id, ok = p.add(c); ok {
		p.wg.Add(1)
	}
	return id, ok
}

// add needs the mutex.
func (p *Proxy) add(c net.Conn) (id int, ok bool) {
	if p.closed {
		return 0, false
	}
	if p.conns == nil {
		p.conns = map[net.Conn]struct{}{}
	}
	p.conns[c] = struct{}{}
	p.next++
	return p.next, true
}

func (p *Proxy) untrack(c net.Conn) {
	_ = c.Close()
	p.mu.Lock()
	delete(p.conns, c)
	p.mu.Unlock()
}

func (p *Proxy) handle(client net.Conn, id int) error {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	var d net.Dialer
	server, err := d.DialContext(ctx, "tcp", p.Upstream)
	if err != nil {
		return err
	}
	if _, ok := p.track(server); !ok {
		return server.Close()
	}
	defer p.untrack(server)

	s := newSession(id, p.OnCommand, &p.busy)
	s.queued = &p.Queued
	defer s.close()
	// Right away, while the traffic of the connection goes on.
	lost := func(err error) {
		if s.lose() {
			p.report(id, err)
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() { pipe(server, client, &parser{request: true, keep: maxArg, emit: s.client}, lost) })
	wg.Go(func() { pipe(client, server, &parser{keep: keepReply, emit: s.server}, lost) })
	wg.Wait()
	return nil
}

// pipe copies src to dst and shows every chunk to r before it is forwarded.
func pipe(dst, src net.Conn, r *parser, lost func(error)) {
	buf := make([]byte, 32<<10)
	observing := true
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if observing {
				if err := r.write(buf[:n]); err != nil {
					observing = false
					lost(err)
				}
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				// dst is gone. The other direction reads from it, so it notices as
				// well and passes on whatever dst said last.
				return
			}
		}
		if err != nil {
			if c, ok := dst.(*net.TCPConn); ok && errors.Is(err, io.EOF) {
				_ = c.CloseWrite()
			} else {
				_ = dst.Close()
			}
			return
		}
	}
}
