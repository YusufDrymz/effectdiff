package database

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// This file reads the text of the test_decoding plugin, one line per value of
// pg_logical_slot_get_changes. Values can hold anything, newlines included.
// https://github.com/postgres/postgres/blob/REL_18_0/contrib/test_decoding/test_decoding.c

// Column is one value of a row in the text form PostgreSQL gives it.
type Column struct {
	Name, Text string
	Null       bool
	OID        uint32
	// Unchanged marks a TOAST value that was not sent with the new row. Text
	// still holds it when the old row is known.
	Unchanged bool
}

// Change is one row written by a committed transaction, or one truncated table.
type Change struct {
	XID      uint32
	Commit   time.Time
	Schema   string
	Table    string
	Op       string   // insert, update, delete or truncate
	Old, New []Column // Old: as far as known
	Key      []string // columns of the primary key
}

type value struct {
	Column
	typ string // name of the type, resolved to OID by the caller
}

type line struct {
	tables   [][2]string // schema and name, more than one only for truncate
	op       string
	old, new []value
}

var errDecode = errors.New("unexpected output of test_decoding")

type scanner struct{ s string }

func (s *scanner) skip(prefix string) bool {
	rest, ok := strings.CutPrefix(s.s, prefix)
	s.s = rest
	return ok
}

// quoted reads up to the closing q; a doubled q stands for itself.
func (s *scanner) quoted(q byte) (string, error) {
	var b strings.Builder
	for {
		i := strings.IndexByte(s.s, q)
		if i < 0 {
			return "", errDecode
		}
		b.WriteString(s.s[:i])
		s.s = s.s[i+1:]
		if s.s == "" || s.s[0] != q {
			return b.String(), nil
		}
		b.WriteByte(q)
		s.s = s.s[1:]
	}
}

// ident reads an identifier written by quote_identifier.
func (s *scanner) ident() (string, error) {
	if s.skip(`"`) {
		return s.quoted('"')
	}
	i := strings.IndexAny(s.s, ".:,[ ")
	if i <= 0 {
		return "", errDecode
	}
	name := s.s[:i]
	s.s = s.s[i:]
	return name, nil
}

// typeName reads up to the "]:" that ends the type, which may itself be an
// array or a quoted name.
func (s *scanner) typeName() (string, error) {
	inQuotes := false
	for i := 0; i < len(s.s); i++ {
		switch {
		case s.s[i] == '"':
			inQuotes = !inQuotes
		case !inQuotes && strings.HasPrefix(s.s[i:], "]:"):
			name := s.s[:i]
			s.s = s.s[i+2:]
			return name, nil
		}
	}
	return "", errDecode
}

func (s *scanner) value() (v value, err error) {
	if v.Name, err = s.ident(); err != nil {
		return v, err
	}
	if !s.skip("[") {
		return v, errDecode
	}
	if v.typ, err = s.typeName(); err != nil {
		return v, err
	}
	switch {
	case s.skip("'"):
		v.Text, err = s.quoted('\'')
		return v, err
	case s.skip("B'"):
		v.Text, err = s.quoted('\'')
		return v, err
	}
	word := s.s
	if i := strings.IndexByte(s.s, ' '); i >= 0 {
		word = s.s[:i]
	}
	s.s = s.s[len(word):]
	switch {
	case word == "null":
		v.Null = true
	case word == "unchanged-toast-datum":
		v.Unchanged = true
	case word == "true" && v.typ == "boolean":
		v.Text = "t"
	case word == "false" && v.typ == "boolean":
		v.Text = "f"
	default:
		v.Text = word // numbers are not quoted
	}
	return v, nil
}

// parseLine reads a "table ..." line.
func parseLine(data string) (l line, err error) {
	s := &scanner{data}
	if !s.skip("table ") {
		return l, errDecode
	}
	for {
		var t [2]string
		if t[0], err = s.ident(); err != nil || !s.skip(".") {
			return l, errDecode
		}
		if t[1], err = s.ident(); err != nil {
			return l, errDecode
		}
		l.tables = append(l.tables, t)
		if !s.skip(", ") {
			break
		}
	}
	if !s.skip(": ") {
		return l, errDecode
	}
	op, rest, ok := strings.Cut(s.s, ":")
	if !ok {
		return l, errDecode
	}
	l.op, s.s = strings.ToLower(op), rest
	if l.op == "truncate" {
		return l, nil
	}
	into := &l.new
	if l.op == "delete" {
		into = &l.old
	}
	for s.s != "" {
		switch {
		case s.skip(" old-key:"):
			into = &l.old
		case s.skip(" new-tuple:"):
			into = &l.new
		case s.skip(" (no-tuple-data)"):
		case s.skip(" "):
			v, err := s.value()
			if err != nil {
				return l, fmt.Errorf("%w: %s.%s", err, l.tables[0][0], l.tables[0][1])
			}
			*into = append(*into, v)
		default:
			return l, errDecode
		}
	}
	return l, nil
}

// parseCommit reads the time of "COMMIT 123 (at 2026-01-02 15:04:05.5+00)".
func parseCommit(data string) (time.Time, error) {
	_, at, ok := strings.Cut(data, "(at ")
	if !ok {
		return time.Time{}, errDecode
	}
	t, err := time.Parse("2006-01-02 15:04:05.999999-07", strings.TrimSuffix(at, ")"))
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %w", errDecode, err)
	}
	return t.UTC(), nil
}
