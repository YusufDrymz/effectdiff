// Package pgwire is a PostgreSQL proxy that reports the statements it sees.
//
// It forwards bytes unchanged and reads along. When it meets something it does
// not understand it stops observing that connection, the traffic goes on.
package pgwire

import (
	"context"
	"encoding/binary"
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
	codeCancel = 80877102
	codeSSL    = 80877103
	codeGSS    = 80877104

	maxStartup     = 10000 // the limit PostgreSQL uses
	startupTimeout = 30 * time.Second
)

// Proxy forwards connections to one PostgreSQL server.
type Proxy struct {
	Upstream string      // host:port
	OnQuery  func(Query) // called from many goroutines
	// OnError reports a connection that is no longer observed.
	OnError func(error)
	// Queued bounds what is held for statements that wait for an answer.
	Queued budget.Queue

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	next   int
	closed bool
	wg     sync.WaitGroup
	busy   atomic.Int64
}

// Busy reports whether a client is connecting, a statement is running or a
// transaction is open.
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
			if err := p.handle(c, id); err != nil && p.OnError != nil {
				p.OnError(fmt.Errorf("connection %d: %w", id, err))
			}
		}()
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
	_ = client.SetDeadline(time.Now().Add(startupTimeout))
	first, code, err := readStartup(client)
	if err != nil {
		if errors.Is(err, errFrame) {
			return err
		}
		return nil // a port check, or the client gave up
	}
	_ = client.SetDeadline(time.Time{})

	var s *session
	if code != codeCancel {
		s = newSession(id, p.OnQuery, &p.busy) // before dialing, which takes time as well
		s.queued = &p.Queued
		defer s.close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), startupTimeout)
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
	if _, err := server.Write(first); err != nil {
		return nil
	}
	if code == codeCancel {
		// The server closes without an answer, and the client waits for that.
		_, _ = io.Copy(client, server)
		return nil
	}

	var (
		once  sync.Once
		cause error
	)
	lost := func(err error) { once.Do(func() { cause = err }) }
	var wg sync.WaitGroup
	wg.Go(func() { pipe(server, client, &framer{keep: keepClient, handle: s.client}, lost) })
	wg.Go(func() { pipe(client, server, &framer{keep: keepServer, handle: s.server}, lost) })
	wg.Wait()
	return cause
}

// readStartup reads the first message. Requests for encryption are declined, the
// client then goes on in plain text.
func readStartup(c net.Conn) (msg []byte, code uint32, err error) {
	for {
		var head [8]byte
		if _, err := io.ReadFull(c, head[:]); err != nil {
			return nil, 0, err
		}
		size := binary.BigEndian.Uint32(head[:])
		code := binary.BigEndian.Uint32(head[4:])
		if size < 8 || size > maxStartup {
			return nil, 0, errFrame
		}
		if code == codeSSL || code == codeGSS {
			if _, err := c.Write([]byte{'N'}); err != nil {
				return nil, 0, err
			}
			continue
		}
		msg := make([]byte, size)
		copy(msg, head[:])
		if _, err := io.ReadFull(c, msg[8:]); err != nil {
			return nil, 0, err
		}
		return msg, code, nil
	}
}

// pipe copies src to dst and shows every chunk to f before it is forwarded.
func pipe(dst, src net.Conn, f *framer, lost func(error)) {
	buf := make([]byte, 32<<10)
	observing := true
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if observing {
				if err := f.write(buf[:n]); err != nil {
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
