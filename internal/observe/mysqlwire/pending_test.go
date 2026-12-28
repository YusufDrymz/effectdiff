package mysqlwire

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe/budget"
)

func TestQueuedBudget(t *testing.T) {
	var got []Query
	r := &run{}
	ses := newSession(1, func(q Query) { got = append(got, q) }, &r.busy)
	ses.serverCaps = capProtocol41
	ses.queued = &budget.Queue{Max: 2000}
	client := &framer{limit: maxKept, handle: ses.client}
	server := &framer{limit: maxServerKept, handle: ses.server}
	long := "SELECT '" + strings.Repeat("x", 1000) + "'"
	for _, st := range []struct {
		to   *framer
		data []byte
	}{
		{client, packet(int32(capProtocol41), int32(0), 33)},
		{server, okay(0, 0, 2)},
		{client, join([][]byte{query(long), query(long), query(long)})},
		{server, join([][]byte{okay(1, 0, 2), okay(1, 0, 2)})},
	} {
		if err := st.to.write(st.data); err != nil {
			t.Fatal(err)
		}
		if n := ses.queued.Used(); n > 2000 {
			t.Errorf("%d bytes queued", n)
		}
	}
	ses.close()
	if len(got) != 3 || got[0].Dropped || got[0].SQL != long || !got[1].Dropped || len(got[1].SQL) >= len(long) {
		t.Errorf("got %d queries", len(got))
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
