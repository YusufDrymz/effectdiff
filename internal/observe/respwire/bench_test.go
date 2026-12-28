package respwire_test

import (
	"bufio"
	"io"
	"net"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/observe/respwire"
)

// BenchmarkOverhead answers from this process, so that only the proxy is between
// the two cases. Behind Docker the port forwarding hides it.
func BenchmarkOverhead(b *testing.B) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = upstream.Close() }()
	const request = "*3\r\n$3\r\nSET\r\n$1\r\nk\r\n$1\r\nv\r\n"
	go func() {
		for {
			c, err := upstream.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				for buf := make([]byte, len(request)); ; {
					if _, err := io.ReadFull(c, buf); err != nil {
						return
					}
					if _, err := io.WriteString(c, "+OK\r\n"); err != nil {
						return
					}
				}
			}()
		}
	}()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	p := &respwire.Proxy{Upstream: upstream.Addr().String(), OnCommand: func(respwire.Command) {}}
	go p.Serve(l)
	defer func() {
		_ = l.Close()
		p.Close()
	}()
	for _, to := range []struct{ name, addr string }{{"direct", upstream.Addr().String()}, {"proxied", l.Addr().String()}} {
		b.Run(to.name, func(b *testing.B) {
			c, err := net.Dial("tcp", to.addr)
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			r := bufio.NewReader(c)
			for b.Loop() {
				if _, err := io.WriteString(c, request); err != nil {
					b.Fatal(err)
				}
				if _, err := r.ReadString('\n'); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
