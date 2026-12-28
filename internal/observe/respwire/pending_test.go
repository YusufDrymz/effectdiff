package respwire

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe/budget"
)

func TestQueuedBudget(t *testing.T) {
	var got []Command
	x := newTrace()
	x.s = newSession(1, func(c Command) { got = append(got, c) }, &x.busy)
	x.s.queued = &budget.Queue{Max: 2000}
	x.client.emit, x.server.emit = x.s.client, x.s.server
	long := strings.Repeat("x", 1000)
	send := func(p *parser, data string) {
		t.Helper()
		if err := p.write([]byte(data)); err != nil {
			t.Fatal(err)
		}
		if n := x.s.queued.Used(); n > 2000 {
			t.Errorf("%d bytes queued", n)
		}
	}
	// A pipeline, then a transaction that is thrown away, then one that is left
	// open when the connection ends.
	send(x.client, req("set a "+long)+req("set b "+long)+req("select 2"))
	send(x.server, "+OK\r\n+OK\r\n+OK\r\n")
	if len(got) != 3 || got[0].Dropped || !got[1].Dropped || len(got[1].Args) != 0 || x.s.db != 2 {
		t.Fatalf("got %d commands, db %d", len(got), x.s.db)
	}
	send(x.client, req("multi")+req("set c "+long)+req("discard")+req("multi")+req("set d "+long)+req("get d"))
	send(x.server, "+OK\r\n+QUEUED\r\n+OK\r\n+OK\r\n+QUEUED\r\n")
	x.s.close()
	if n := x.s.queued.Used(); n != 0 {
		t.Errorf("budget not given back: %d", n)
	}
}

// Close must wait for a worker that was admitted and has not started yet.
func TestCloseWaitsForAdmitted(t *testing.T) {
	p := &Proxy{}
	a, b := net.Pipe()
	defer func() { _ = b.Close() }()
	if _, ok := p.admit(a); !ok {
		t.Fatal("not admitted")
	}
	closed := make(chan struct{})
	go func() { p.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close returned before the worker was done")
	case <-time.After(50 * time.Millisecond):
	}
	p.wg.Done()
	<-closed
}
