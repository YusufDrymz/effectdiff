package pgwire

import (
	"slices"

	"github.com/YusufDrymz/effectdiff/internal/observe/budget"
)

// charge counts what o holds against the budget. What does not fit is dropped,
// the statement is still reported.
func (s *session) charge(o *op) {
	n := budget.Entry + len(o.query.SQL)
	// A statement is charged once, when it is parsed, its parameters for as long
	// as something refers to the portal.
	if o.kind == opParse {
		n += len(o.stmt.sql)
	}
	if o.kind == opBind || o.kind == opExecute {
		if o.portal != nil {
			for _, p := range o.portal.params {
				n += 32 + len(p.Value)
			}
		}
	}
	if s.queued.Take(n) {
		o.size = n
		return
	}
	o.query.SQL, o.query.Truncated, o.query.Dropped = budget.Cut(o.query.SQL), true, true
	if o.kind == opParse {
		o.stmt.sql, o.stmt.truncated, o.stmt.dropped = budget.Cut(o.stmt.sql), true, true
	}
	if o.kind == opBind && o.portal != nil {
		o.portal.params, o.portal.truncated, o.portal.dropped = nil, true, true
	}
}

// remove takes queue[i:j] out of the queue.
func (s *session) remove(i, j int) {
	for _, o := range s.queue[i:j] {
		s.queued.Give(o.size)
	}
	if i > 0 {
		s.queue = slices.Delete(s.queue, i, j)
		return
	}
	clear(s.queue[:j]) // the array behind the slice must not keep them
	s.queue = s.queue[j:]
}

func (s *session) popIf(kind opKind) {
	if s.queue[0].kind == kind {
		s.remove(0, 1)
	}
}

// skip takes back messages the server ignored after an error.
func (s *session) skip(ops []*op) {
	for _, o := range slices.Backward(ops) {
		if o.undo != nil {
			o.undo()
		}
	}
}
