package respwire

import (
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe/budget"
)

var errUnmatched = errors.New("respwire: a reply that no command asked for")

// pending is a command that has not been reported, or not answered in full.
type pending struct {
	cmd      Command
	blocking bool
	noReply  bool // CLIENT REPLY turned the answer off
	failed   bool // refused while a transaction was being queued
	need     int  // confirmations of a (un)subscribe
	got      int
	size     int // charged to the budget of the proxy
}

// session follows one connection. Clients may send many commands before the
// first answer, and the server answers them in order.
type session struct {
	mu   sync.Mutex
	conn int
	now  func() time.Time
	emit func(Command)
	busy *atomic.Int64 // counts the connections of the proxy with open work
	// queued is the budget of the proxy.
	queued *budget.Queue
	mine   bool // whether this one is counted
	dead   bool // no longer observed

	queue    []*pending
	db       int
	inTx     bool
	tx       int
	held     []*pending // queued in the transaction
	resp3    bool
	monitor  bool
	replyOff bool
	skip     bool // CLIENT REPLY SKIP: no answer to the next command
	subs     map[string]map[string]bool
}

func newSession(conn int, emit func(Command), busy *atomic.Int64) *session {
	return &session{conn: conn, now: time.Now, emit: emit, busy: busy, subs: map[string]map[string]bool{}}
}

// count tells the proxy whether a command is running or a transaction is open. A
// command that waits for another client is not work: a queue consumer would
// keep the proxy busy for ever, and whatever is behind it waits too.
func (s *session) count() {
	working := !s.dead && (s.inTx || len(s.queue) > 0 && !s.queue[0].blocking)
	if working != s.mine {
		s.mine = working
		if working {
			s.busy.Add(1)
		} else {
			s.busy.Add(-1)
		}
	}
}

// lose stops observing. Both directions depend on each other.
func (s *session) lose() (first bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.count()
	first = !s.dead
	s.release()
	s.dead, s.queue, s.held = true, nil, nil
	return first
}

// client handles a request. It has to run before the request is forwarded, so
// that the answer finds its entry in the queue.
func (s *session) client(v value) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.count()
	if s.dead {
		return nil
	}
	cmd, blocking := newCommand(v)
	switch cmd.Name {
	case "SYNC", "PSYNC":
		return errors.New("respwire: replication is not supported")
	}
	cmd.Conn, cmd.Start = s.conn, s.now()
	p := &pending{cmd: cmd, blocking: blocking}
	mode := ""
	if cmd.Name == "CLIENT REPLY" && len(cmd.Args) == 1 {
		mode = upper(cmd.Args[0])
	}
	switch {
	case mode == "ON":
		s.replyOff, s.skip = false, false
	case mode == "OFF":
		s.replyOff, p.noReply = true, true
	case mode == "SKIP":
		s.skip, p.noReply = !s.replyOff, true
	case s.replyOff:
		p.noReply = true
	case s.skip:
		s.skip, p.noReply = false, true
	}
	s.charge(p)
	s.queue = append(s.queue, p)
	s.flush()
	return nil
}

// flush reports the commands at the front that will not be answered.
func (s *session) flush() {
	for len(s.queue) > 0 && s.queue[0].noReply {
		p := s.pop()
		if s.inTx {
			s.held = append(s.held, p)
			continue
		}
		s.report(p)
	}
}

func (s *session) pop() *pending {
	p := s.queue[0]
	s.queue[0] = nil // the array behind the slice must not keep it
	s.queue = s.queue[1:]
	return p
}

// server handles a value from the server. It has to run before the value is
// forwarded, so that a command is recorded by the time the client sees the
// result.
func (s *session) server(v value) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.count()
	if s.dead || s.pushed(v) {
		return nil
	}
	if s.monitor && v.typ == '+' && len(v.text) > 0 && v.text[0] >= '0' && v.text[0] <= '9' {
		return nil // what MONITOR shows, it begins with a timestamp
	}
	if len(s.queue) == 0 {
		if v.typ == '-' {
			return nil // "max number of clients reached", before any command
		}
		return errUnmatched
	}
	s.answer(s.pop(), v)
	s.flush()
	return nil
}

func (s *session) answer(p *pending, v value) {
	p.cmd.Reply, p.cmd.Err = reply(v)
	p.cmd.Duration = s.now().Sub(p.cmd.Start)
	ok := p.cmd.Err == ""
	switch p.cmd.Name {
	case "EXEC":
		if s.inTx {
			s.settle(v)
			s.report(p)
			s.inTx = false
			return
		}
	case "DISCARD":
		if s.inTx && ok {
			s.discard()
			s.report(p)
			s.inTx = false
			return
		}
	case "RESET":
		if ok {
			s.discard()
			s.inTx, s.db, s.resp3, s.monitor = false, 0, false, false
			clear(s.subs)
		}
	case "QUIT":
	default:
		if s.inTx {
			p.failed = !ok
			if p.failed || p.cmd.Reply == "QUEUED" {
				p.cmd.Reply = ""
				s.held = append(s.held, p)
				return
			}
		}
		if p.cmd.Name == "MULTI" && ok && !s.inTx {
			s.inTx = true
			s.tx++
		}
	}
	s.report(p)
	if ok {
		s.effect(p)
	}
}

// effect follows what changes how later commands are read.
func (s *session) effect(p *pending) {
	args := p.cmd.Args
	switch p.cmd.Name {
	case "SELECT":
		if len(args) == 1 {
			if n, err := strconv.Atoi(string(args[0])); err == nil {
				s.db = n
			}
		}
	case "HELLO":
		if len(args) > 0 {
			s.resp3 = string(args[0]) == "3"
		}
	case "MONITOR":
		s.monitor = true
	}
}

// settle reports the commands of a transaction with their part of the answer to
// EXEC. A nil answer (a watched key changed) or an error means none happened.
func (s *session) settle(v value) {
	ran := v.typ == '*' && !v.null
	results := v.items
	for _, p := range s.held {
		switch {
		case !ran || p.failed:
			p.cmd.Discarded = true
		case p.noReply:
		case len(results) > 0:
			p.cmd.Reply, p.cmd.Err = reply(results[0])
			results = results[1:]
		}
		p.cmd.Duration = s.now().Sub(p.cmd.Start)
		s.report(p)
		if !p.cmd.Discarded && p.cmd.Err == "" {
			s.effect(p)
		}
	}
	s.held = nil
}

func (s *session) discard() {
	for _, p := range s.held {
		p.cmd.Discarded = true
		p.cmd.Duration = s.now().Sub(p.cmd.Start)
		s.report(p)
	}
	s.held = nil
}

func (s *session) report(p *pending) {
	s.queued.Give(p.size)
	p.size = 0
	p.cmd.DB = s.db
	if s.inTx {
		p.cmd.Tx = s.tx
	}
	if s.emit != nil {
		s.emit(p.cmd)
	}
}

// close reports what was not finished when the connection ended.
func (s *session) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.count()
	if s.dead {
		return
	}
	// Without an EXEC on its way the server throws the transaction away.
	executing := false
	for _, p := range s.queue {
		executing = executing || p.cmd.Name == "EXEC"
	}
	for _, p := range s.held {
		p.cmd.Aborted, p.cmd.Discarded = executing, !executing
	}
	for _, p := range append(s.held, s.queue...) {
		if p.need > 0 {
			continue // reported with its first confirmation
		}
		p.cmd.Aborted = p.cmd.Aborted || !p.cmd.Discarded
		p.cmd.Duration = s.now().Sub(p.cmd.Start)
		s.report(p)
	}
	s.queue, s.held, s.inTx = nil, nil, false
}
