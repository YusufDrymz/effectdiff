package pgwire

import (
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe/budget"
)

func TestQueuedBudget(t *testing.T) {
	var got []Query
	var busy atomic.Int64
	ses := newSession(1, func(q Query) { got = append(got, q) }, &busy)
	ses.queued = &budget.Queue{Max: 2000}
	client := &framer{keep: keepClient, handle: ses.client}
	server := &framer{keep: keepServer, handle: ses.server}
	long := "SELECT '" + strings.Repeat("x", 1000) + "'"
	if err := client.write(join([][]byte{msg('Q', long), parse("a", long), bind("", "a"), execute(""), sync1})); err != nil {
		t.Fatal(err)
	}
	if n := ses.queued.Used(); n > 2000 {
		t.Errorf("%d bytes queued", n)
	}
	if err := server.write(join([][]byte{done("SELECT 1"), ready('I'), parsed, bound, done("SELECT 1"), ready('I')})); err != nil {
		t.Fatal(err)
	}
	ses.close()
	if len(got) != 2 || got[0].Dropped || got[0].SQL != long || !got[1].Dropped || !got[1].Truncated || len(got[1].SQL) >= len(long) {
		t.Errorf("got %d queries, dropped %v", len(got), len(got) == 2 && got[1].Dropped)
	}
	if n := ses.queued.Used(); n != 0 {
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
