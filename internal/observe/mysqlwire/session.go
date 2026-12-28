package mysqlwire

import (
	"errors"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe/budget"
)

// Commands of the client.
const (
	comQuit        = 0x01
	comQuery       = 0x03
	comFieldList   = 0x04
	comProcessInfo = 0x0a
	comChangeUser  = 0x11
	comBinlogDump  = 0x12
	comPrepare     = 0x16
	comExecute     = 0x17
	comLongData    = 0x18
	comStmtClose   = 0x19
	comStmtReset   = 0x1a
	comFetch       = 0x1c
	comBinlogGTID  = 0x1e
	comReset       = 0x1f
	comClone       = 0x20
	comBulkExecute = 0xfa // MariaDB, only after flags the proxy removes

	cursorParamCount = 0x08 // flag of COM_STMT_EXECUTE
)

// op is a command the server still has to answer.
type op struct {
	com   byte
	phase phase
	left  int // definitions still to come
	stmt  *statement
	query Query
	begun bool // a result has been seen
	size  int  // charged to the budget of the proxy
}

// session follows one connection. Clients may send several commands before the
// first answer, so it keeps a queue of what is open.
type session struct {
	mu   sync.Mutex
	conn int
	now  func() time.Time
	emit func(Query)
	busy *atomic.Int64 // counts the connections of the proxy with open work
	// queued is the budget of the proxy.
	queued *budget.Queue
	mine   bool // whether this one is counted

	serverCaps uint32
	caps       uint32 // what both sides agreed on
	greeted    bool   // the client answered the greeting
	open       bool   // the server accepted the client
	blind      bool   // no longer observed

	statements map[uint32]*statement
	queue      []*op
	infile     bool // the client is sending a file
	inTx       bool
	tx         int
}

func newSession(conn int, emit func(Query), busy *atomic.Int64) *session {
	s := &session{conn: conn, now: time.Now, emit: emit, busy: busy, statements: map[uint32]*statement{}}
	s.count()
	return s
}

// count tells the proxy whether a statement is running, a transaction is open or
// the client is still connecting. Someone who connects is about to do something.
func (s *session) count() {
	working := !s.blind && (!s.open || len(s.queue) > 0 || s.inTx)
	if working != s.mine {
		s.mine = working
		if working {
			s.busy.Add(1)
		} else {
			s.busy.Add(-1)
		}
	}
}

// stop ends the observation.
func (s *session) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.release()
	s.blind, s.statements = true, nil
	s.count()
}

// client handles a message from the client. It has to run before the message is
// forwarded, so that the answer finds its entry in the queue.
func (s *session) client(body []byte, size int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.count()
	switch {
	case s.blind:
		return nil
	case !s.greeted:
		return s.hello(body)
	case !s.open:
		return nil // authentication
	case s.infile:
		s.infile = size > 0
		return nil
	case len(s.queue) > 0 && s.queue[0].com == comChangeUser:
		return nil // authentication again
	case size == 0:
		return s.lose("empty command")
	}
	return s.command(body, size > len(body))
}

// hello reads the client's answer to the greeting.
func (s *session) hello(body []byte) error {
	r := reader{b: body, ok: true}
	flags := uint32(r.uint(4))
	switch {
	case !r.ok || flags&capProtocol41 == 0:
		return s.lose("client uses a protocol older than 4.1")
	case flags&capSSL != 0:
		return s.lose("client uses TLS")
	}
	// A client that asks for compression although the server does not offer it
	// does not get it.
	s.caps, s.greeted = flags&s.serverCaps, true
	return nil
}

func (s *session) lose(why string) error {
	s.release()
	s.blind, s.statements = true, nil
	return errors.New(why)
}

func (s *session) command(body []byte, truncated bool) error {
	o := &op{com: body[0], query: Query{Conn: s.conn, Start: s.now(), Tx: s.currentTx()}}
	r := reader{b: body[1:], ok: true}
	switch o.com {
	case comQuit:
		return nil
	case comStmtClose:
		id := uint32(r.uint(4))
		s.closeCursor(s.statements[id])
		delete(s.statements, id)
		return nil
	case comLongData:
		s.longData(&r, truncated)
		return nil
	case comBinlogDump, comBinlogGTID, comClone, comBulkExecute:
		return s.lose("command that cannot be observed")
	case comQuery:
		if s.caps&capQueryAttributes != 0 {
			count := r.lenenc()
			r.lenenc() // parameter sets, always one
			if count > 0 {
				readParams(&r, int(count), true, nil, nil)
			}
		}
		if !r.ok {
			return s.lose("cannot read the attributes of a query")
		}
		o.query.SQL, o.query.Truncated = string(r.b), truncated
	case comPrepare:
		o.stmt = &statement{sql: string(r.b), truncated: truncated}
		o.query.SQL, o.query.Truncated = o.stmt.sql, truncated
	case comExecute:
		if err := s.execute(o, &r, truncated); err != nil {
			return err
		}
	case comFetch, comStmtReset:
		o.stmt = s.statements[uint32(r.uint(4))]
		if o.com == comFetch {
			o.phase = phaseRows
		} else if o.stmt != nil {
			s.closeCursor(o.stmt)
			o.stmt.long, o.stmt.longSize, o.stmt.longCut = nil, 0, false
		}
	}
	s.charge(o)
	s.queue = append(s.queue, o)
	return nil
}

func (s *session) execute(o *op, r *reader, truncated bool) error {
	id := uint32(r.uint(4))
	flags := byte(r.uint(1))
	r.uint(4) // iteration count
	stmt := s.statements[id]
	if stmt == nil {
		return nil // the server answers with an error
	}
	s.closeCursor(stmt)
	o.stmt = stmt
	o.query.SQL, o.query.Truncated = stmt.sql, stmt.truncated || truncated || stmt.longCut
	o.query.Dropped = stmt.dropped
	attributes := s.caps&capQueryAttributes != 0
	if stmt.params > 0 || attributes && flags&cursorParamCount != 0 {
		count := stmt.params
		if attributes {
			count = int(r.lenenc())
		}
		if count > 0 {
			params, types := readParams(r, count, attributes, stmt.types, stmt.long)
			stmt.types = types
			// What follows the parameters of the statement are attributes.
			o.query.Params = params[:min(len(params), stmt.params)]
		}
		if !r.ok {
			if !truncated {
				return s.lose("cannot read the parameters of a statement")
			}
			o.query.Truncated = true
		}
	}
	stmt.long, stmt.longSize, stmt.longCut = nil, 0, false
	return nil
}

// longData collects a parameter that is sent ahead of the execution.
func (s *session) longData(r *reader, truncated bool) {
	stmt := s.statements[uint32(r.uint(4))]
	index := int(r.uint(2))
	if stmt == nil || !r.ok || index >= stmt.params {
		return
	}
	if stmt.long == nil {
		stmt.long = map[int][]byte{}
	}
	n := min(len(r.b), maxKept-stmt.longSize)
	stmt.long[index] = append(stmt.long[index], r.b[:n]...)
	stmt.longSize += n
	stmt.longCut = stmt.longCut || truncated || n < len(r.b)
}

var begin = regexp.MustCompile(`(?i)^\s*(begin|start\s+transaction)\b`)

// status follows the transaction after a result of o.
func (s *session) status(o *op, flags uint16) {
	in := flags&statusInTrans != 0
	// BEGIN inside a transaction commits it and opens the next one.
	if in && (!s.inTx || !o.begun && begin.MatchString(o.query.SQL)) {
		s.tx++
		o.query.Tx = s.tx
	}
	s.inTx, o.begun = in, true
}

func (s *session) currentTx() int {
	if s.inTx {
		return s.tx
	}
	return 0
}

func (s *session) finish(q Query) {
	q.Duration = s.now().Sub(q.Start)
	s.emit(q)
}

// closeCursor reports the statement of a cursor that will not be read further.
func (s *session) closeCursor(stmt *statement) {
	if stmt != nil && stmt.cursor != nil {
		s.finish(*stmt.cursor)
		stmt.cursor = nil
	}
}

// forget is what a reset of the connection does on the server.
func (s *session) forget() {
	for _, stmt := range s.statements {
		s.closeCursor(stmt)
	}
	s.statements, s.inTx = map[uint32]*statement{}, false
}

// close reports what was still running when the connection ended.
func (s *session) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.count()
	for _, o := range s.queue {
		if o.com == comQuery || o.com == comExecute && o.stmt != nil {
			o.query.Aborted = true
			s.finish(o.query)
		}
	}
	for _, stmt := range s.statements {
		s.closeCursor(stmt)
	}
	s.release()
	s.statements, s.blind = nil, true
}
