package mysqlwire

import "strconv"

type phase int

const (
	phaseFirst      phase = iota
	phaseColumns          // definitions of a result
	phaseColumnsEnd       // the EOF after them
	phaseRows
	phaseDefinitions // of a prepared statement
)

const (
	headerOK     = 0x00
	headerInfile = 0xfb
	headerEOF    = 0xfe
	headerErr    = 0xff

	statusInTrans      = 0x0001
	statusMoreResults  = 0x0008
	statusCursorExists = 0x0040
	statusLastRowSent  = 0x0080

	errDeadlock = 1213 // rolls back the whole transaction
)

// server handles a message from the server. It has to run before the message is
// forwarded, so that a query is recorded by the time the client sees the result.
func (s *session) server(body []byte, size int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.count()
	if s.blind {
		return nil
	}
	if size == 0 {
		return s.lose("empty packet from the server")
	}
	first := body[0]
	if !s.open {
		s.open = first == headerOK && s.greeted
		return nil
	}
	if len(s.queue) == 0 {
		if first == headerErr {
			return nil // the server says why it is about to hang up
		}
		return s.lose("answer without a command")
	}
	o := s.queue[0]
	// A row may start with these bytes as well, but errors and ends are short.
	end := first == headerEOF && size < maxPayload
	switch o.com {
	case comQuery, comExecute, comProcessInfo, comFetch:
		return s.result(o, body, size, end)
	case comPrepare:
		return s.prepared(o, body, end)
	case comFieldList:
		if first == headerErr || end {
			s.pop()
		}
	case comChangeUser:
		if first == headerOK {
			s.forget()
		}
		if first == headerOK || first == headerErr {
			s.pop()
		}
	default:
		if first == headerOK && o.com == comReset {
			s.forget()
		}
		s.pop()
	}
	return nil
}

func (s *session) pop() { s.queue = s.queue[1:] }

// result handles the answer to a statement: any number of results, each either
// an OK packet or columns and rows.
func (s *session) result(o *op, body []byte, size int, end bool) error {
	r := reader{b: body, ok: true}
	if o.com == comExecute && o.stmt == nil && body[0] != headerErr {
		return s.lose("result for an unknown statement")
	}
	switch o.phase {
	case phaseFirst:
		// Without metadata a column count may start like an OK packet, which is
		// never that short.
		optional := s.caps&capOptionalMetadata != 0
		switch first := body[0]; {
		case first == headerErr:
			s.fail(o, &r)
		case first == headerInfile && o.com == comQuery:
			s.infile = true
		case first == headerOK && (!optional || size >= 7):
			s.ok(o, &r)
		default:
			metadata := !optional || r.uint(1) == 1
			columns := r.lenenc()
			if !r.ok || columns == 0 || columns > 1<<16 {
				return s.lose("cannot read the start of a result")
			}
			switch {
			case metadata:
				o.phase, o.left = phaseColumns, int(columns)
			case s.caps&capDeprecateEOF == 0:
				o.phase = phaseColumnsEnd
			default:
				o.phase = phaseRows
			}
		}
	case phaseColumns:
		if o.left--; o.left == 0 {
			o.phase = phaseRows
			if s.caps&capDeprecateEOF == 0 {
				o.phase = phaseColumnsEnd
			}
		}
	case phaseColumnsEnd:
		if !end {
			return s.lose("expected the end of the columns")
		}
		r.take(3) // header and warnings
		if flags := uint16(r.uint(2)); o.com == comExecute && flags&statusCursorExists != 0 {
			s.openCursor(o, flags)
		} else {
			o.phase = phaseRows
		}
	case phaseRows:
		switch {
		case body[0] == headerErr:
			s.fail(o, &r)
		case end:
			s.endOfRows(o, &r)
		default:
			o.query.Rows++
		}
	}
	return nil
}

// endOfRows reads the EOF or OK packet after the rows.
func (s *session) endOfRows(o *op, r *reader) {
	r.take(1)
	if s.caps&capDeprecateEOF != 0 {
		r.lenenc() // affected rows
		r.lenenc() // insert id
	} else {
		r.take(2) // warnings
	}
	flags := uint16(r.uint(2))
	switch {
	case o.com == comFetch:
		if o.stmt != nil && o.stmt.cursor != nil {
			o.stmt.cursor.Rows += o.query.Rows
			if flags&statusLastRowSent != 0 {
				s.closeCursor(o.stmt)
			}
		}
		s.pop()
	case o.com == comExecute && flags&statusCursorExists != 0:
		s.openCursor(o, flags)
	default:
		s.next(o, flags)
	}
}

// openCursor ends the answer to an execution whose rows are fetched later.
func (s *session) openCursor(o *op, flags uint16) {
	s.status(o, flags)
	o.stmt.cursor = &o.query
	s.pop()
}

func (s *session) ok(o *op, r *reader) {
	r.take(1)
	o.query.Rows += int(r.lenenc())
	if id := r.lenenc(); o.query.InsertID == 0 {
		o.query.InsertID = id
	}
	s.next(o, uint16(r.uint(2)))
}

// next goes on to the following result, or reports the statement after the last.
func (s *session) next(o *op, flags uint16) {
	s.status(o, flags)
	if flags&statusMoreResults != 0 {
		o.phase = phaseFirst
		return
	}
	s.finish(o.query)
	s.pop()
}

func (s *session) fail(o *op, r *reader) {
	r.take(1)
	code := r.uint(2)
	if len(r.b) >= 6 && r.b[0] == '#' {
		r.take(6) // SQLSTATE
	}
	o.query.Code, o.query.Message = strconv.FormatUint(code, 10), string(r.b)
	if code == errDeadlock {
		s.inTx = false
	}
	switch {
	case o.com == comFetch:
		if o.stmt != nil && o.stmt.cursor != nil {
			o.stmt.cursor.Code, o.stmt.cursor.Message = o.query.Code, o.query.Message
			s.closeCursor(o.stmt)
		}
	case o.com == comQuery || o.com == comPrepare || o.com == comExecute && o.stmt != nil:
		s.finish(o.query)
	}
	s.pop()
}

// prepared handles the answer to COM_STMT_PREPARE.
func (s *session) prepared(o *op, body []byte, end bool) error {
	r := reader{b: body, ok: true}
	if o.phase == phaseDefinitions {
		if o.left--; o.left == 0 {
			s.pop()
		}
		return nil
	}
	if body[0] == headerErr {
		s.fail(o, &r)
		return nil
	}
	r.take(1)
	id := uint32(r.uint(4))
	columns, params := int(r.uint(2)), int(r.uint(2))
	if !r.ok || body[0] != headerOK || end {
		return s.lose("cannot read a prepared statement")
	}
	r.take(3) // filler and warnings
	if s.caps&capOptionalMetadata != 0 && len(r.b) > 0 && r.uint(1) == 0 {
		o.stmt.params, columns, params = params, 0, 0 // no definitions follow
	} else {
		o.stmt.params = params
	}
	s.closeCursor(s.statements[id])
	s.statements[id] = o.stmt
	// Each list of definitions has an EOF of its own on old clients.
	for _, n := range []int{params, columns} {
		if n > 0 {
			o.left += n
			if s.caps&capDeprecateEOF == 0 {
				o.left++
			}
		}
	}
	if o.left == 0 {
		s.pop()
		return nil
	}
	o.phase = phaseDefinitions
	return nil
}
