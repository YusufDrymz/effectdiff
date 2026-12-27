package pgwire

import (
	"encoding/binary"
	"errors"
)

// Messages longer than this are forwarded in full but observed only up to here.
const maxKept = 16 << 20

var errFrame = errors.New("not a PostgreSQL message")

// framer cuts a byte stream into protocol messages. It takes chunks as they come
// from the network, so a message may be spread over many calls.
type framer struct {
	// keep says whether the body of a message type is of interest.
	keep func(typ byte) bool
	// handle gets every message. body is only valid during the call.
	handle func(typ byte, body []byte, truncated bool)

	header [5]byte
	have   int // bytes of header read so far
	left   int // bytes of the body still to come
	kept   bool
	cut    bool
	body   []byte
}

func (f *framer) write(p []byte) error {
	for len(p) > 0 {
		if f.have < len(f.header) {
			n := copy(f.header[f.have:], p)
			f.have += n
			p = p[n:]
			if f.have < len(f.header) {
				return nil
			}
			size := binary.BigEndian.Uint32(f.header[1:])
			if size < 4 || size > 1<<30 {
				return errFrame
			}
			f.left = int(size) - 4
			f.kept, f.cut, f.body = f.keep(f.header[0]), false, f.body[:0]
		}
		n := min(f.left, len(p))
		if f.kept {
			room := maxKept - len(f.body)
			f.body = append(f.body, p[:min(n, room)]...)
			f.cut = f.cut || n > room
		}
		f.left -= n
		p = p[n:]
		if f.left == 0 {
			f.have = 0
			f.handle(f.header[0], f.body, f.cut)
			if cap(f.body) > 1<<20 {
				f.body = nil // do not hold on to the memory of one huge message
			}
		}
	}
	return nil
}

// reader takes values off the front of a message body. After the first short
// read every further value is zero and ok is false.
type reader struct {
	b  []byte
	ok bool
}

func (r *reader) take(n int) []byte {
	if !r.ok || n < 0 || n > len(r.b) {
		r.ok = false
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) byte() byte {
	if b := r.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (r *reader) int16() int16 {
	if b := r.take(2); b != nil {
		return int16(binary.BigEndian.Uint16(b))
	}
	return 0
}

func (r *reader) int32() int32 {
	if b := r.take(4); b != nil {
		return int32(binary.BigEndian.Uint32(b))
	}
	return 0
}

func (r *reader) string() string {
	for i, c := range r.b {
		if c == 0 {
			s := string(r.b[:i])
			r.b = r.b[i+1:]
			return s
		}
	}
	// A truncated message has no terminator, what is there is still useful.
	s := string(r.b)
	r.b, r.ok = nil, false
	return s
}
