package mysqlwire

import "github.com/YusufDrymz/effectdiff/internal/observe/budget"

// charge counts what o holds against the budget. What does not fit is dropped,
// the statement is still reported.
func (s *session) charge(o *op) {
	n := budget.Entry
	// The SQL of an execution belongs to its statement and is not held twice.
	if o.com != comExecute {
		n += len(o.query.SQL)
	}
	for _, p := range o.query.Params {
		n += 32 + len(p.Text)
	}
	if s.queued.Take(n) {
		o.size = n
		return
	}
	o.query.SQL, o.query.Params = budget.Cut(o.query.SQL), nil
	o.query.Truncated, o.query.Dropped = true, true
	if o.com == comPrepare {
		o.stmt.sql, o.stmt.truncated, o.stmt.dropped = o.query.SQL, true, true
	}
}

func (s *session) pop() {
	s.queued.Give(s.queue[0].size)
	s.queue[0] = nil // the array behind the slice must not keep it
	s.queue = s.queue[1:]
}

// release gives up the whole queue.
func (s *session) release() {
	for _, o := range s.queue {
		s.queued.Give(o.size)
	}
	s.queue = nil
}
