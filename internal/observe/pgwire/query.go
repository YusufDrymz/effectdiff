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
	Returned  []Param  // values of a RETURNING clause, only the first rows
	Code      string   // SQLSTATE when it failed
	Message   string
	Continued bool // fetched more rows of the previous execution
	Aborted   bool // the connection ended before the answer
	Truncated bool // SQL or Params are incomplete, the message was too large
	Dropped   bool // values were left out, too much was waiting for an answer
	Start     time.Time
	Duration  time.Duration
}

type statement struct {
	sql       string
	oids      []uint32
	columns   []uint32 // types of the result
	truncated bool
	dropped   bool
}

type portal struct {
	stmt      *statement
	params    []Param
	formats   []int16 // of the result
	truncated bool
	fetched   bool
	dropped   bool
	seq       int
}

func readFormats(r *reader) []int16 {
	var formats []int16
	for range r.int16() {
		f := r.int16()
		if !r.ok {
			return nil
		}
		formats = append(formats, f)
	}
	return formats
}

// isBinary applies the rule for format lists: none means text, one is for all.
func isBinary(formats []int16, i int) bool {
	if len(formats) == 1 {
		i = 0
	}
	return i < len(formats) && formats[i] == 1
}

func bindParams(r *reader, oids []uint32) []Param {
	formats := readFormats(r)
	var params []Param
	for i := range int(r.int16()) {
		size := r.int32()
		if !r.ok {
			break
		}
		p := Param{Null: size < 0, Binary: isBinary(formats, i)}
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

// maxReturned limits the values kept from RETURNING clauses.
const maxReturned = 1000

// returnedRow reads a DataRow.
func returnedRow(body []byte, columns []uint32, formats []int16) []Param {
	r := reader{b: body, ok: true}
	var out []Param
	for i := range int(r.int16()) {
		size := r.int32()
		p := Param{Null: size < 0, Binary: isBinary(formats, i)}
		if i < len(columns) {
			p.OID = columns[i]
		}
		if !p.Null {
			p.Value = slices.Clone(r.take(int(size)))
		}
		if !r.ok {
			break
		}
		out = append(out, p)
	}
	return out
}

// rowTypes reads the column types of a RowDescription.
func rowTypes(body []byte) []uint32 {
	r := reader{b: body, ok: true}
	var out []uint32
	for range r.int16() {
		_ = r.string()
		_ = r.take(6) // table and column number
		oid := r.int32()
		_ = r.take(8) // size, modifier and format
		if !r.ok {
			break
		}
		out = append(out, uint32(oid))
	}
	return out
}
