// Package mysqlwire is a MySQL and MariaDB proxy that reports the statements it
// sees.
//
// Bytes pass unchanged and the proxy reads along. The one exception is the
// greeting of the server: TLS, compression and the MariaDB extensions are
// removed from what it offers, so that clients keep to a protocol that can be
// read. A client that insists on TLS cannot connect.
//
// Without TLS an account with caching_sha2_password (the default of MySQL 8) can
// only log in when the server has its password cached, or when the client is
// willing to fetch the server's RSA key, which many are not by default. So
// whoever creates the account has to log in once before the service does, after
// every statement or restart that empties the cache: ALTER USER, FLUSH
// PRIVILEGES. A login over the local socket is enough, for example with the
// mysql client inside the container:
//
//	mysql --protocol=socket -u<user> -p<password> -e "SELECT 1"
//
// The service needs no change then. MariaDB uses mysql_native_password, which
// works as it is.
//
// When the proxy meets something it does not understand it stops observing that
// connection, the traffic goes on.
package mysqlwire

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

const startupTimeout = 30 * time.Second

// Proxy forwards connections to one MySQL or MariaDB server.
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
	s := newSession(id, p.OnQuery, &p.busy) // before dialing, which takes time as well
	s.queued = &p.Queued
	defer s.close()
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

	// The server speaks first.
	_ = server.SetReadDeadline(time.Now().Add(startupTimeout))
	greeting, err := readGreeting(server)
	if err != nil {
		if errors.Is(err, errPacket) {
			return err
		}
		return nil // the server hung up
	}
	_ = server.SetReadDeadline(time.Time{})
	caps, greetingErr := restrict(greeting[headerSize:])
	s.serverCaps = caps
	if _, err := client.Write(greeting); err != nil {
		return nil
	}

	var (
		once  sync.Once
		cause error
	)
	lost := func(err error) { once.Do(func() { cause = err }) }
	if greetingErr != nil {
		s.stop()
		lost(greetingErr)
	}
	var wg sync.WaitGroup
	wg.Go(func() { pipe(server, client, &framer{limit: maxKept, handle: s.client}, lost) })
	wg.Go(func() { pipe(client, server, &framer{limit: maxServerKept, handle: s.server}, lost) })
	wg.Wait()
	return cause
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
