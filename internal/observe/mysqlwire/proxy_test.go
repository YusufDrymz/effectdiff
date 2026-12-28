package mysqlwire

import (
	"bytes"
	"io"
	"net"
	"sync/atomic"
	"testing"
)

func listen(tb testing.TB) net.Listener {
	tb.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = l.Close() })
	return l
}

var (
	offer = packet(10, "8.4.0\x00", int32(1), "12345678", 0, int16(capProtocol41|capSSL), 33, int16(2),
		int16(0), 21, "\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00", "123456789012\x00")
	login  = packet(int32(capProtocol41), int32(0), 33)
	ask    = query("SELECT 1")
	answer = join([][]byte{packet(1), definition, eof(2), row, eof(2)})
)

// fakeServer answers every query with one row.
func fakeServer(tb testing.TB) string {
	l := listen(tb)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_, _ = c.Write(offer)
				reply, size := okay(0, 0, 2), len(login)
				for {
					if _, err := io.ReadFull(c, make([]byte, size)); err != nil {
						return
					}
					_, _ = c.Write(reply)
					reply, size = answer, len(ask)
				}
			}()
		}
	}()
	return l.Addr().String()
}

// logIn connects and returns a function that runs one query.
func logIn(tb testing.TB, addr string) (greeting []byte, roundTrip func() []byte) {
	tb.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = c.Close() })
	exchange := func(send []byte, size int) []byte {
		if _, err := c.Write(send); err != nil {
			tb.Fatal(err)
		}
		got := make([]byte, size)
		if _, err := io.ReadFull(c, got); err != nil {
			tb.Fatal(err)
		}
		return got
	}
	greeting = exchange(nil, len(offer))
	exchange(login, len(okay(0, 0, 2)))
	return greeting, func() []byte { return exchange(ask, len(answer)) }
}

func startProxy(tb testing.TB, onQuery func(Query)) (*Proxy, string) {
	p := &Proxy{Upstream: fakeServer(tb), OnQuery: onQuery, OnError: func(err error) { tb.Error(err) }}
	l := listen(tb)
	go p.Serve(l)
	tb.Cleanup(p.Close)
	return p, l.Addr().String()
}

func TestProxy(t *testing.T) {
	var seen atomic.Int64
	p, addr := startProxy(t, func(Query) { seen.Add(1) })
	greeting, roundTrip := logIn(t, addr)
	want := bytes.Clone(offer)
	// SSL is in the second byte of the flags, after version, thread and scramble.
	want[headerSize+1+6+4+8+1+1] &^= capSSL >> 8
	if !bytes.Equal(greeting, want) {
		t.Errorf("greeting\n  %x\nwant\n  %x", greeting, want)
	}
	if got := roundTrip(); !bytes.Equal(got, answer) {
		t.Errorf("answer %x", got)
	}
	// The query is reported before the client has the answer.
	if seen.Load() != 1 || p.Busy() {
		t.Errorf("%d queries, busy %v", seen.Load(), p.Busy())
	}
}

// BenchmarkLoopback shows what the proxy adds to a round trip.
func BenchmarkLoopback(b *testing.B) {
	_, proxied := startProxy(b, func(Query) {})
	for _, target := range []struct{ name, addr string }{{"direct", fakeServer(b)}, {"proxied", proxied}} {
		b.Run(target.name, func(b *testing.B) {
			_, roundTrip := logIn(b, target.addr)
			for b.Loop() {
				roundTrip()
			}
		})
	}
}
