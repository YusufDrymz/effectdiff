package httpegress

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	tlsHandshake = 0x16
	// silentTimeout is how long a client on this machine may stay silent before
	// the connection is taken for a protocol where the server speaks first.
	silentTimeout = time.Second
)

var httpStarts = []string{"GET ", "HEAD", "POST", "PUT ", "PATC", "DELE", "OPTI"}

// connect answers CONNECT and looks at what the client sends through it. TLS
// and HTTP are terminated here, anything else only reaches this machine.
func (p *Proxy) connect(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		http.Error(w, "effectdiff: CONNECT needs host:port", http.StatusBadRequest)
		return
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		p.report(fmt.Errorf("CONNECT %s: %w", host, err))
		return
	}
	// The reader of the server must not be read again: an error there, such as the
	// deadline below, cancels the request. Keep what it has and go on without it.
	early, _ := rw.Reader.Peek(rw.Reader.Buffered())
	c := &tunnelConn{Conn: conn, r: bufio.NewReader(io.MultiReader(bytes.NewReader(bytes.Clone(early)), conn)),
		host: host, p: p}
	if !p.track(c) {
		_ = conn.Close()
		return
	}
	_ = conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		_ = c.Close()
		return
	}

	local := isLoopback(name)
	wait := headerTimeout
	if local {
		wait = silentTimeout
	}
	_ = conn.SetReadDeadline(time.Now().Add(wait))
	first, err := c.r.Peek(1)
	var start []byte
	if err == nil && first[0] != tlsHandshake {
		start, _ = c.r.Peek(4)
	}
	_ = conn.SetReadDeadline(time.Time{})

	switch {
	case err == nil && first[0] == tlsHandshake:
		if p.CA == nil {
			p.report(fmt.Errorf("CONNECT %s: no certificate authority to read HTTPS with", host))
			_ = c.Close()
			return
		}
		p.hand(tls.Server(c, p.tlsConfig(name)))
	case slices.Contains(httpStarts, string(start)):
		p.hand(c)
	case local:
		p.tunnel(r.Context(), c)
	default:
		p.report(fmt.Errorf("CONNECT %s: refused, it is neither TLS nor HTTP and not on this machine", host))
		_ = c.Close()
	}
}

func (p *Proxy) tlsConfig(host string) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"h2", "http/1.1"},
		GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if h.ServerName != "" {
				return p.CA.leaf(h.ServerName)
			}
			return p.CA.leaf(host)
		},
	}
}

// tunnel copies bytes both ways without looking at them.
func (p *Proxy) tunnel(ctx context.Context, c *tunnelConn) {
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(ctx, headerTimeout)
	defer cancel()
	var d net.Dialer
	server, err := d.DialContext(ctx, "tcp", c.host)
	if err != nil {
		p.report(fmt.Errorf("CONNECT %s: %w", c.host, err))
		return
	}
	s := &tunnelConn{Conn: server, p: p}
	if !p.track(s) {
		_ = server.Close()
		return
	}
	defer func() { _ = s.Close() }()
	var wg sync.WaitGroup
	wg.Go(func() { copyHalf(server, c.r) })
	wg.Go(func() { copyHalf(c.Conn, server) })
	wg.Wait()
}

func copyHalf(dst net.Conn, src io.Reader) {
	_, err := io.Copy(dst, src)
	if t, ok := dst.(*net.TCPConn); ok && err == nil {
		_ = t.CloseWrite()
		return
	}
	_ = dst.Close()
}

// hand gives a tunnel to the server that reads the requests inside.
func (p *Proxy) hand(c net.Conn) {
	l := p.innerListener()
	if l == nil {
		_ = c.Close()
		return
	}
	select {
	case l.conns <- c:
	case <-l.done:
		_ = c.Close()
	}
}

func (p *Proxy) innerListener() *connListener {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	if p.inner != nil {
		return p.inner
	}
	p.inner = &connListener{conns: make(chan net.Conn), done: make(chan struct{})}
	s := p.server(p.inside)
	// Without "h2" here the server does not speak HTTP/2 on connections that are
	// TLS already.
	s.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}}
	s.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		scheme := "http"
		if t, ok := c.(*tls.Conn); ok {
			c, scheme = t.NetConn(), "https"
		}
		return context.WithValue(ctx, originKey{}, url.URL{Scheme: scheme, Host: c.(*tunnelConn).host})
	}
	p.servers = append(p.servers, s)
	l := p.inner
	p.wg.Go(func() { _ = s.Serve(l) })
	return l
}

type originKey struct{}

// inside handles a request that came through CONNECT. It goes where the CONNECT
// pointed, whatever its Host header says.
func (p *Proxy) inside(w http.ResponseWriter, r *http.Request) {
	u := *r.URL
	origin := r.Context().Value(originKey{}).(url.URL)
	u.Scheme, u.Host = origin.Scheme, origin.Host
	if u.Port() == defaultPort(u.Scheme) {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	p.handle(w, r, route{target: p.match(&u), url: &u})
}

// match finds the target for a URL, the one with the longest path if several
// share a host.
func (p *Proxy) match(u *url.URL) *Target {
	var best *Target
	for i := range p.Targets {
		t := &p.Targets[i]
		if t.Upstream == nil || hostPort(t.Upstream) != hostPort(u) {
			continue
		}
		prefix := strings.TrimSuffix(t.Upstream.Path, "/")
		if u.Path != prefix && !strings.HasPrefix(u.Path, prefix+"/") {
			continue
		}
		if best == nil || len(t.Upstream.Path) > len(best.Upstream.Path) {
			best = t
		}
	}
	return best
}

func defaultPort(scheme string) string {
	if scheme == "https" {
		return "443"
	}
	return "80"
}

func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = defaultPort(u.Scheme)
	}
	return net.JoinHostPort(strings.ToLower(strings.TrimSuffix(u.Hostname(), ".")), port)
}

func isLoopback(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

func (p *Proxy) track(c *tunnelConn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	if p.conns == nil {
		p.conns = map[net.Conn]struct{}{}
	}
	p.conns[c.Conn] = struct{}{}
	return true
}

// tunnelConn is a connection taken over after CONNECT. It first gives out what
// was already read from it.
type tunnelConn struct {
	net.Conn
	r    *bufio.Reader
	host string
	p    *Proxy
}

func (c *tunnelConn) Read(b []byte) (int, error) { return c.r.Read(b) }

func (c *tunnelConn) Close() error {
	c.p.mu.Lock()
	delete(c.p.conns, c.Conn)
	c.p.mu.Unlock()
	return c.Conn.Close()
}

// connListener lets an http.Server serve connections that exist already.
type connListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *connListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *connListener) Addr() net.Addr { return &net.TCPAddr{} }
