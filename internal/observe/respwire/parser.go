package respwire

import (
	"bytes"
	"errors"
	"strconv"
)

const (
	maxLine  = 64 << 10 // the server's limit for an inline command
	maxDepth = 64
	maxItems = 100_000
	maxKept  = 8 << 20 // bytes of one value, over all items
	maxBulk  = 1 << 32
)

var (
	errProtocol = errors.New("respwire: cannot decode the RESP stream")
	errTLS      = errors.New("respwire: TLS is not supported")
)

// value is what is left of a RESP value: enough to describe it, however large
// it was.
type value struct {
	typ   byte // the RESP type byte
	text  []byte
	size  int  // length of a bulk string, before cutting
	cut   bool // text or items are incomplete
	null  bool
	count int     // elements of an aggregate, a map has two per entry
	items []value // elements of a top level aggregate, their own are only counted
}

type frame struct {
	v    value
	left int // elements still to come, -1 until the end marker
}

// parser reads one direction of a connection, however the bytes are chunked.
type parser struct {
	request bool // client side: arrays of bulk strings, or inline commands
	keep    int  // bytes kept of each string
	emit    func(value) error

	line    []byte
	long    bool // the line was longer than maxLine
	stack   []frame
	bulk    value
	left    int // bytes of the bulk string still to come
	crlf    int // bytes of the line end after it
	chunked bool
	kept    int
	started bool
}

func (p *parser) write(b []byte) error {
	if !p.started && len(b) > 0 {
		p.started = true
		if p.request && b[0] == 0x16 { // a TLS handshake record
			return errTLS
		}
	}
	for len(b) > 0 {
		var err error
		switch {
		case p.left > 0:
			n := min(p.left, len(b))
			p.collect(b[:n])
			p.left -= n
			b = b[n:]
			if p.left == 0 {
				p.crlf = 2
			}
		case p.crlf > 0:
			if b[0] != "\r\n"[2-p.crlf] {
				return errProtocol
			}
			p.crlf--
			b = b[1:]
			if p.crlf == 0 && !p.chunked {
				err = p.done(p.bulk)
			}
		default:
			b, err = p.readLine(b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *parser) collect(b []byte) {
	p.bulk.size += len(b)
	keep := p.keep
	if len(p.stack) > 1 {
		keep = 0 // only counted, it must not use up what the others may keep
	}
	n := max(0, min(keep-len(p.bulk.text), maxKept-p.kept, len(b)))
	p.bulk.text = append(p.bulk.text, b[:n]...)
	p.kept += n
	p.bulk.cut = p.bulk.cut || n < len(b)
}

func (p *parser) readLine(b []byte) ([]byte, error) {
	i := bytes.IndexByte(b, '\n')
	part, rest := b, []byte(nil)
	if i >= 0 {
		part, rest = b[:i], b[i+1:]
	}
	if n := maxLine - len(p.line); len(part) > n {
		part, p.long = part[:n], true
	}
	p.line = append(p.line, part...)
	if i < 0 {
		// Simple strings and errors may be long, nothing else is.
		if p.long && p.request {
			return nil, errProtocol
		}
		return nil, nil
	}
	line, long := bytes.TrimSuffix(p.line, []byte{'\r'}), p.long
	p.line, p.long = p.line[:0], false
	return rest, p.header(line, long)
}

func (p *parser) header(line []byte, long bool) error {
	if p.request && len(p.stack) == 0 && (len(line) == 0 || line[0] != '*') {
		return p.inline(line)
	}
	if len(line) == 0 {
		return errProtocol
	}
	typ, rest := line[0], line[1:]
	if p.chunked {
		return p.chunk(typ, rest)
	}
	if p.request && typ != '$' && (typ != '*' || len(p.stack) > 0) {
		return errProtocol
	}
	v := value{typ: typ}
	switch typ {
	case '+', '-', ':', ',', '(', '#':
		v.cut = long || len(rest) > p.keep
		v.text = bytes.Clone(rest[:min(len(rest), p.keep)])
		return p.done(v)
	case '_':
		v.null = true
		return p.done(v)
	case '.':
		n := len(p.stack)
		if n == 0 || p.stack[n-1].left >= 0 {
			return errProtocol
		}
		f := p.stack[n-1]
		p.stack = p.stack[:n-1]
		return p.close(f.v)
	case '$', '=', '!':
		if string(rest) == "?" && typ == '$' {
			p.chunked, p.bulk = true, v
			return nil
		}
		n, err := length(rest)
		if err != nil {
			return err
		}
		if n < 0 {
			v.null = true
			return p.done(v)
		}
		p.bulk, p.left = v, n
		if n == 0 {
			p.crlf = 2
		}
		return nil
	case '*', '~', '>', '%', '|':
		left := -1
		if string(rest) != "?" {
			n, err := length(rest)
			if err != nil {
				return err
			}
			if n < 0 {
				if p.request {
					return nil // the server ignores it
				}
				v.null = true
				return p.done(v)
			}
			if typ == '%' || typ == '|' {
				n *= 2
			}
			left = n
		}
		if len(p.stack) == maxDepth {
			return errProtocol
		}
		if left == 0 {
			return p.close(v)
		}
		p.stack = append(p.stack, frame{v: v, left: left})
		return nil
	}
	return errProtocol
}

// chunk handles the parts of a streamed string, ";4" and finally ";0".
func (p *parser) chunk(typ byte, rest []byte) error {
	n, err := length(rest)
	if typ != ';' || err != nil || n < 0 {
		return errProtocol
	}
	if n == 0 {
		p.chunked = false
		return p.done(p.bulk)
	}
	p.left = n
	return nil
}

// close finishes an aggregate. Attributes only describe the value after them.
func (p *parser) close(v value) error {
	if v.typ == '|' {
		return nil
	}
	return p.done(v)
}

func (p *parser) done(v value) error {
	n := len(p.stack)
	if n == 0 {
		p.kept = 0
		if p.request && (v.typ != '*' || v.count == 0) {
			return nil // the server does not answer an empty command
		}
		return p.emit(v)
	}
	f := &p.stack[n-1]
	f.v.count++
	if n == 1 && f.v.typ != '|' {
		if len(f.v.items) < maxItems {
			f.v.items = append(f.v.items, v)
		} else {
			f.v.cut = true
		}
	}
	if f.left > 0 {
		f.left--
		if f.left == 0 {
			done := f.v
			p.stack = p.stack[:n-1]
			return p.close(done)
		}
	}
	return nil
}

func length(b []byte) (int, error) {
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil || n < -1 || n > maxBulk {
		return 0, errProtocol
	}
	return int(n), nil
}
