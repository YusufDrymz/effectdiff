package mysqlwire

import (
	"encoding/binary"
	"errors"
)

const (
	headerSize = 4
	// A packet of this size is continued in the next one.
	maxPayload = 1<<24 - 1
	// Commands longer than this are forwarded in full but observed only up to here.
	maxKept = 16 << 20
	// Of what the server sends only the start of a packet is of interest.
	maxServerKept = 64 << 10
)

var errPacket = errors.New("not a MySQL packet")

// framer cuts a byte stream into protocol messages, joining the packets of long
// ones. It takes chunks as they come from the network.
type framer struct {
	limit int // bytes of a message to keep
	// handle gets every message. body is only valid during the call, size is the
	// full length of the message.
	handle func(body []byte, size int) error

	header [headerSize]byte
	have   int // bytes of header read so far
	left   int // bytes of the packet still to come
	more   bool
	size   int
	body   []byte
}

func (f *framer) write(p []byte) error {
	for len(p) > 0 {
		if f.have < headerSize {
			n := copy(f.header[f.have:], p)
			f.have += n
			p = p[n:]
			if f.have < headerSize {
				return nil
			}
			f.left = int(f.header[0]) | int(f.header[1])<<8 | int(f.header[2])<<16
			f.more = f.left == maxPayload
		}
		n := min(f.left, len(p))
		f.body = append(f.body, p[:min(n, f.limit-len(f.body))]...)
		f.size += n
		f.left -= n
		p = p[n:]
		if f.left > 0 {
			return nil
		}
		f.have = 0
		if f.more {
			continue
		}
		err := f.handle(f.body, f.size)
		f.size, f.body = 0, f.body[:0]
		if cap(f.body) > 1<<20 {
			f.body = nil // do not hold on to the memory of one huge message
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// reader takes values off the front of a message. After the first short read
// every further value is zero and ok is false.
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

// uint reads a little endian integer of n bytes.
func (r *reader) uint(n int) uint64 {
	var buf [8]byte
	copy(buf[:], r.take(n))
	return binary.LittleEndian.Uint64(buf[:])
}

// lenenc reads a length encoded integer.
func (r *reader) lenenc() uint64 {
	switch first := r.uint(1); first {
	case 0xfc:
		return r.uint(2)
	case 0xfd:
		return r.uint(3)
	case 0xfe:
		return r.uint(8)
	default:
		return first
	}
}

// bytes reads a length encoded string.
func (r *reader) bytes() []byte {
	n := r.lenenc()
	if n > uint64(len(r.b)) {
		r.ok = false
		return nil
	}
	return r.take(int(n))
}
