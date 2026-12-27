package observe

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

const (
	quiet = 40 * time.Millisecond
	limit = 400 * time.Millisecond
)

func settle(t *testing.T, c *Collector) (bool, time.Duration) {
	t.Helper()
	start := time.Now()
	ok, err := c.Settle(t.Context(), quiet, limit)
	if err != nil {
		t.Fatal(err)
	}
	return ok, time.Since(start)
}

func sqlOf(events []Event) (out string) {
	for _, e := range events {
		out += e.Query.SQL
		if e.Late {
			out += "(late)"
		}
		out += " "
	}
	return out
}

func TestEventsBelongToTheStepTheyStartedIn(t *testing.T) {
	c := &Collector{}
	query := func(sql string, tx int, start time.Time) {
		c.AddQuery("pg", pgwire.Query{SQL: sql, Conn: 1, Tx: tx, Start: start})
	}
	query("startup", 0, time.Now())
	settle(t, c)

	first := c.Begin()
	query("read", 0, time.Now())
	slow := time.Now()
	query("begin", 1, time.Now())
	c.Responded()
	time.Sleep(time.Millisecond)
	query("audit", 0, time.Now())
	settle(t, c)
	between := time.Now()
	time.Sleep(time.Millisecond)

	second := c.Begin()
	query("next", 0, time.Now())
	query("slow", 0, slow)         // started in the first step, finished only now
	query("commit", 1, time.Now()) // of the transaction of the first step
	query("between", 0, between)
	c.Responded()
	settle(t, c)

	for _, tt := range []struct {
		step int
		want string
	}{
		{first, "read begin audit(late) slow commit(late) "},
		{second, "next "},
		{NoStep, "startup between "},
	} {
		if got := sqlOf(c.Events(tt.step)); got != tt.want {
			t.Errorf("step %d has %q, want %q", tt.step, got, tt.want)
		}
	}
}

func TestSettle(t *testing.T) {
	t.Run("quiet", func(t *testing.T) {
		if ok, took := settle(t, &Collector{}); !ok || took < quiet || took > limit {
			t.Errorf("settled = %v after %s", ok, took)
		}
	})
	t.Run("waits for running work", func(t *testing.T) {
		var busy atomic.Bool
		busy.Store(true)
		time.AfterFunc(3*quiet, func() { busy.Store(false) })
		if ok, took := settle(t, &Collector{Busy: busy.Load}); !ok || took < 3*quiet+quiet/2 {
			t.Errorf("settled = %v after %s", ok, took)
		}
	})
	t.Run("gives up at the limit", func(t *testing.T) {
		if ok, took := settle(t, &Collector{Busy: func() bool { return true }}); ok || took < limit {
			t.Errorf("settled = %v after %s", ok, took)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := (&Collector{}).Settle(ctx, quiet, limit); err == nil {
			t.Error("no error")
		}
	})
}
