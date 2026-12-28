// Package observe collects what a service does and assigns it to the request
// that caused it.
package observe

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

// NoStep marks events that belong to no request.
const NoStep = -1

// Event is something the service did: a statement, a call or a changed row.
type Event struct {
	Step    int    // index from Begin, or NoStep
	Source  string // dependency, for example "postgres.main"
	Late    bool   // started after the response was complete
	Query   *pgwire.Query
	Call    *Call
	Row     *RowChange
	Command *Command
}

// Collector gathers the events of one version. Requests are sent one at a time,
// so an event belongs to the request that was being worked on when it started.
type Collector struct {
	// Busy reports whether work is going on that has not produced an event yet.
	Busy func() bool
	// Settled runs whenever Settle is done, before the next step can begin. What
	// has to be fetched, like the changed rows, belongs here.
	Settled func(ctx context.Context)
	// MaxKept bounds the bytes of the values that are kept, budget.Default if
	// zero.
	MaxKept int64

	mu         sync.Mutex
	steps      []window
	owners     map[transaction]int
	events     []Event
	last       time.Time
	kept       int64
	incomplete bool
}

type window struct{ start, response, end time.Time }

type transaction struct {
	source   string
	conn, tx int
}

// Begin opens the next step. Call it right before the request is sent.
func (c *Collector) Begin() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.steps = append(c.steps, window{start: time.Now()})
	return len(c.steps) - 1
}

// Responded marks the point where the client had the whole response.
func (c *Collector) Responded() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.steps[len(c.steps)-1].response = time.Now()
}

// AddQuery records a statement.
func (c *Collector) AddQuery(source string, q pgwire.Query) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last = time.Now()

	step := c.stepAt(q.Start)
	if q.Tx != 0 {
		// A transaction is one piece of work, even when it runs into the next step.
		key := transaction{source, q.Conn, q.Tx}
		if owner, ok := c.owners[key]; ok {
			step = owner
		} else {
			if c.owners == nil {
				c.owners = map[transaction]int{}
			}
			c.owners[key] = step
		}
	}
	c.add(Event{Step: step, Source: source, Query: &q})
}

// AddCall records a call to another service.
func (c *Collector) AddCall(source string, call Call) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last = time.Now()
	c.add(Event{Step: c.stepAt(call.Start), Source: source, Call: &call})
}

func (c *Collector) add(e Event) {
	if e.Step != NoStep {
		response := c.steps[e.Step].response
		e.Late = !response.IsZero() && e.Start().After(response)
	}
	c.keep(e)
}

func (c *Collector) stepAt(t time.Time) int {
	for i, w := range slices.Backward(c.steps) {
		if !t.Before(w.start) {
			if w.end.IsZero() || t.Before(w.end) {
				return i
			}
			break
		}
	}
	return NoStep
}

// Settle waits until nothing happened for quiet, at most limit, and closes the
// current step. It reports false when the service was still working.
func (c *Collector) Settle(ctx context.Context, quiet, limit time.Duration) (settled bool, err error) {
	const poll = 5 * time.Millisecond
	start := time.Now()
	active := start
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		now := time.Now()
		c.mu.Lock()
		if c.last.After(active) {
			active = c.last
		}
		if c.Busy != nil && c.Busy() {
			active = now
		}
		settled = now.Sub(active) >= quiet
		if settled || now.Sub(start) >= limit {
			if n := len(c.steps); n > 0 {
				c.steps[n-1].end = now
			}
			c.mu.Unlock()
			if c.Settled != nil {
				c.Settled(ctx)
			}
			return settled, ctx.Err()
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-tick.C:
		}
	}
}

// Events returns the events of one step in the order they finished.
func (c *Collector) Events(step int) []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []Event
	for _, e := range c.events {
		if e.Step == step {
			out = append(out, e)
		}
	}
	return out
}
