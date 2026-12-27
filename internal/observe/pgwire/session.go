package pgwire

import (
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type opKind int

const (
	opSimple opKind = iota
	opParse
	opBind
	opDescribe
	opExecute
	opClose
	opSync
	opFunction
	opCopyEnd // the client finished COPY data, the server does not answer to it
)

// op is a client message the server still has to answer.
type op struct {
	kind   opKind
	seq    int
	stmt   *statement
	portal *portal
	undo   func()
	query  Query
}

// session follows one connection. Clients may send many messages before the
// first answer, so it keeps a queue of what is open and matches answers to it.
type session struct {
	mu   sync.Mutex
	conn int
	now  func() time.Time
	emit func(Query)
	busy *atomic.Int64 // counts the connections of the proxy with open work
	mine bool          // whether this one is counted
	open bool          // the server accepted the client

	statements map[string]*statement
	portals    map[string]*portal
	queue      []*op
	seq        int
	failed     bool // the server skips messages until the next Sync
	copyIn     bool // the server reads COPY data and ignores Sync
	inTx       bool
	tx         int
}

func newSession(conn int, emit func(Query), busy *atomic.Int64) *session {
	s := &session{
		conn: conn, now: time.Now, emit: emit, busy: busy,
		statements: map[string]*statement{}, portals: map[string]*portal{},
	}
	s.count()
	return s
}

// count tells the proxy whether a statement is running, a transaction is open or
// the client is still connecting. Someone who connects is about to do something.
func (s *session) count() {
	if working := !s.open || len(s.queue) > 0 || s.inTx; working != s.mine {
		s.mine = working
		if working {
			s.busy.Add(1)
		} else {
			s.busy.Add(-1)
		}
	}
}

func (s *session) push(o *op) *op {
	s.seq++
	o.seq = s.seq
	o.query.Conn, o.query.Start = s.conn, s.now()
	s.queue = append(s.queue, o)
	return o
}

func keepClient(typ byte) bool { return strings.IndexByte("QPBDEC", typ) >= 0 }

// client handles a message from the client. It has to run before the message is
// forwarded, so that the answer finds its entry in the queue.
func (s *session) client(typ byte, body []byte, truncated bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.count()
	r := reader{b: body, ok: true}
	switch typ {
	case 'Q':
		s.push(&op{kind: opSimple, query: Query{SQL: r.string(), Truncated: truncated}})
	case 'P':
		name := r.string()
		stmt := &statement{sql: r.string(), truncated: truncated}
		for range r.int16() {
			oid := r.int32()
			if !r.ok {
				break
			}
			stmt.oids = append(stmt.oids, uint32(oid))
		}
		s.push(&op{kind: opParse, stmt: stmt, undo: set(s.statements, name, stmt)})
	case 'B':
		name, stmtName := r.string(), r.string()
		p := &portal{stmt: s.statements[stmtName], truncated: truncated}
		if p.stmt == nil {
			p.stmt = &statement{} // the server will reject this Bind
		}
		p.params = bindParams(&r, p.stmt.oids)
		p.formats = readFormats(&r)
		o := s.push(&op{kind: opBind, stmt: p.stmt, portal: p, undo: set(s.portals, name, p)})
		p.seq = o.seq
	case 'D':
		o := &op{kind: opDescribe}
		if r.byte() == 'S' {
			o.stmt = s.statements[r.string()]
		} else if o.portal = s.portals[r.string()]; o.portal != nil {
			o.stmt = o.portal.stmt
		}
		s.push(o)
	case 'E':
		o := &op{kind: opExecute, portal: s.portals[r.string()]}
		if o.portal != nil {
			o.stmt = o.portal.stmt
		}
		s.push(o)
	case 'C':
		o := &op{kind: opClose}
		if r.byte() == 'S' {
			o.undo = set(s.statements, r.string(), nil)
		} else {
			o.undo = set(s.portals, r.string(), nil)
		}
		s.push(o)
	case 'S':
		if !s.copyIn {
			s.push(&op{kind: opSync})
		}
	case 'F':
		s.push(&op{kind: opFunction})
	case 'c', 'f':
		s.copyIn = false
		s.push(&op{kind: opCopyEnd})
	}
}

func keepServer(typ byte) bool { return strings.IndexByte("CDEZTt", typ) >= 0 }

// server handles a message from the server. It has to run before the message is
// forwarded, so that a query is recorded by the time the client sees the result.
func (s *session) server(typ byte, body []byte, _ bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.count()
	r := reader{b: body, ok: true}

	if typ == 'Z' {
		s.ready(r.byte())
		return
	}
	s.skipCopyEnd()
	if len(s.queue) == 0 || s.failed {
		return
	}
	front := s.queue[0]
	switch typ {
	case '1':
		s.popIf(opParse)
	case '2':
		s.popIf(opBind)
	case '3':
		s.popIf(opClose)
	case 't': // parameter types, the client may have left them open
		if front.kind == opDescribe && front.stmt != nil {
			oids := make([]uint32, 0, len(body)/4)
			for range r.int16() {
				oid := r.int32()
				if !r.ok {
					break
				}
				oids = append(oids, uint32(oid))
			}
			front.stmt.oids = oids
		}
	case 'T', 'n':
		if typ == 'T' {
			if front.stmt == nil { // a simple query has no statement of its own
				front.stmt = &statement{sql: front.query.SQL, truncated: front.query.Truncated}
			}
			front.stmt.columns = rowTypes(body)
		}
		s.popIf(opDescribe)
	case 'D':
		front.query.Rows++
		if front.stmt != nil && len(front.query.Returned) < maxReturned && returning.MatchString(front.stmt.sql) {
			var formats []int16
			if front.portal != nil {
				formats = front.portal.formats
			}
			front.query.Returned = append(front.query.Returned, returnedRow(body, front.stmt.columns, formats)...)
		}
	case 'G', 'W':
		s.startCopyIn()
	case 'C':
		s.complete(front, r.string())
	case 'I':
		s.complete(front, "")
	case 's':
		if front.kind == opExecute {
			s.finish(front)
			s.queue = s.queue[1:]
		}
	case 'E':
		s.fail(front, &r)
	}
}

var returning = regexp.MustCompile(`(?i)\breturning\b`)

func (s *session) popIf(kind opKind) {
	if s.queue[0].kind == kind {
		s.queue = s.queue[1:]
	}
}

func (s *session) skipCopyEnd() {
	for len(s.queue) > 0 && s.queue[0].kind == opCopyEnd {
		s.queue = s.queue[1:]
	}
}

// startCopyIn drops the Syncs the server is going to ignore. libpq sends one
// right after Execute, before it knows that the statement is a COPY.
func (s *session) startCopyIn() {
	for i := 1; i < len(s.queue); i++ {
		switch s.queue[i].kind {
		case opCopyEnd:
			return // the client has already sent all data
		case opSync:
			s.queue = slices.Delete(s.queue, i, i+1)
			i--
		}
	}
	s.copyIn = true
}

func (s *session) complete(o *op, tag string) {
	switch o.kind {
	case opSimple:
		o.query.Tags = append(o.query.Tags, tag)
		s.follow(o, tag)
	case opExecute:
		o.query.Tags = []string{tag}
		s.follow(o, tag)
		s.finish(o)
		s.queue = s.queue[1:]
	}
}

// follow keeps track of transactions between two ReadyForQuery messages.
func (s *session) follow(o *op, tag string) {
	switch tag {
	case "BEGIN", "START TRANSACTION":
		s.enterTx()
	case "COMMIT", "ROLLBACK", "PREPARE TRANSACTION":
		// ROLLBACK TO SAVEPOINT has the tag of a full ROLLBACK. ReadyForQuery
		// corrects the state, only the transaction number has to survive.
		o.query.Tx = s.currentTx()
		if !strings.Contains(strings.ToUpper(o.sql()), " TO ") {
			s.inTx = false
		}
	}
}

func (o *op) sql() string {
	if o.kind != opSimple && o.stmt != nil {
		return o.stmt.sql
	}
	return o.query.SQL
}

func (s *session) enterTx() {
	if !s.inTx {
		s.inTx = true
		s.tx++
	}
}

func (s *session) currentTx() int {
	if s.inTx {
		return s.tx
	}
	return 0
}

func (s *session) fail(o *op, r *reader) {
	var fatal bool
	for r.ok {
		field := r.byte()
		if field == 0 {
			break
		}
		switch value := r.string(); field {
		case 'C':
			o.query.Code = value
		case 'M':
			o.query.Message = value
		case 'V':
			fatal = value == "FATAL" || value == "PANIC"
		}
	}
	s.copyIn = false
	switch o.kind {
	case opSimple, opFunction, opSync:
		// Reported with the ReadyForQuery that follows. A failing Sync is a
		// COMMIT that was refused, for example by a deferred constraint.
		if fatal && o.kind == opSimple {
			s.finish(o)
			s.queue = s.queue[1:]
		}
	default:
		s.finish(o)
		s.failed = true
	}
}

// ready handles ReadyForQuery, the answer to a simple query or a Sync.
func (s *session) ready(status byte) {
	s.open = true
	end := slices.IndexFunc(s.queue, func(o *op) bool {
		// After an error only a Sync gets the server going again.
		return o.kind == opSync || !s.failed && (o.kind == opSimple || o.kind == opFunction)
	})
	if end < 0 {
		// The first one, after authentication. Or a Sync that was taken for one
		// the server ignores during COPY, when the COPY had already failed.
		if s.failed {
			s.skip(s.queue)
			s.queue, s.failed = nil, false
		}
		return
	}
	last := s.queue[end]
	if last.kind == opSimple || last.query.Code != "" {
		s.finish(last)
	}
	s.skip(s.queue[:end])
	s.queue = s.queue[end+1:]
	s.failed, s.copyIn = false, false

	if status == 'I' {
		s.inTx = false
		for name, p := range s.portals {
			if p.seq < last.seq {
				delete(s.portals, name)
			}
		}
	} else {
		s.enterTx()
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

func (s *session) finish(o *op) {
	q := o.query
	q.Duration = s.now().Sub(q.Start)
	if o.stmt != nil {
		q.SQL, q.Truncated = o.stmt.sql, o.stmt.truncated
	}
	if p := o.portal; p != nil {
		q.Params, q.Truncated = p.params, q.Truncated || p.truncated
		// The types may have arrived after the Bind was sent.
		for i := range q.Params {
			if q.Params[i].OID == 0 && i < len(p.stmt.oids) {
				q.Params[i].OID = p.stmt.oids[i]
			}
		}
		if o.kind == opExecute {
			q.Continued = p.fetched
			p.fetched = true
		}
	}
	if q.Tx == 0 {
		q.Tx = s.currentTx()
	}
	s.emit(q)
}

// close reports what was still running when the connection ended.
func (s *session) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.count()
	for _, o := range s.queue {
		if o.kind == opSimple || o.kind == opExecute && !s.failed {
			o.query.Aborted = true
			s.finish(o)
		}
	}
	s.queue, s.inTx, s.open = nil, false, true
}
