package pgwire

import (
	"slices"
	"time"
)

// Param is a value bound to a statement, as it was on the wire.
type Param struct {
	Null   bool
	Binary bool
	OID    uint32 // 0 when neither side named the type
	Value  []byte
}

// Query is one statement a client ran.
type Query struct {
	Conn      int
	Tx        int // counts the transactions of a connection, 0 outside of one
	SQL       string
	Params    []Param
	Tags      []string // "SELECT 5", one per statement in SQL
	Rows      int      // rows sent to the client
	Code      string   // SQLSTATE when it failed
	Message   string
	Continued bool // fetched more rows of the previous execution
	Aborted   bool // the connection ended before the answer
	Truncated bool // SQL or Params are incomplete, the message was too large
	Start     time.Time
	Duration  time.Duration
}

type statement struct {
	sql       string
	oids      []uint32
	truncated bool
}

type portal struct {
	stmt      *statement
	params    []Param
	truncated bool
	fetched   bool
	seq       int
}

func bindParams(r *reader, oids []uint32) []Param {
	var formats []int16
	for range r.int16() {
		f := r.int16()
		if !r.ok {
			return nil
		}
		formats = append(formats, f)
	}
	var params []Param
	for i := range int(r.int16()) {
		size := r.int32()
		if !r.ok {
			break
		}
		p := Param{Null: size < 0}
		// No format means text, one format applies to all.
		if len(formats) == 1 {
			p.Binary = formats[0] == 1
		} else if i < len(formats) {
			p.Binary = formats[i] == 1
		}
		if i < len(oids) {
			p.OID = oids[i]
		}
		if !p.Null {
			value := r.take(int(size))
			if !r.ok {
				break
			}
			p.Value = slices.Clone(value)
		}
		params = append(params, p)
	}
	return params
}

// set changes m and returns how to take it back.
func set[T any](m map[string]*T, name string, value *T) (undo func()) {
	old, had := m[name]
	if value == nil {
		delete(m, name)
	} else {
		m[name] = value
	}
	return func() {
		if had {
			m[name] = old
		} else {
			delete(m, name)
		}
	}
}
