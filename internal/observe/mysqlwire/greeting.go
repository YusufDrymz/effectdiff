package mysqlwire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"slices"
)

// Capability flags.
const (
	capLongPassword     = 1 << 0 // MariaDB clears it to announce its own flags
	capCompress         = 1 << 5
	capProtocol41       = 1 << 9
	capSSL              = 1 << 11
	capDeprecateEOF     = 1 << 24
	capOptionalMetadata = 1 << 25
	capZstd             = 1 << 26
	capQueryAttributes  = 1 << 27

	capUnreadable = capSSL | capCompress | capZstd
)

const maxGreeting = 1 << 16

// readGreeting reads the first packet of the server, header included.
func readGreeting(r io.Reader) ([]byte, error) {
	head := make([]byte, headerSize)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, err
	}
	size := int(head[0]) | int(head[1])<<8 | int(head[2])<<16
	if size == 0 || size > maxGreeting {
		return nil, errPacket
	}
	packet := slices.Concat(head, make([]byte, size))
	if _, err := io.ReadFull(r, packet[headerSize:]); err != nil {
		return nil, err
	}
	return packet, nil
}

// restrict removes from a greeting what the proxy could not read later, and
// returns what is still offered. A server that refuses the client sends an error
// instead, which is left as it is.
func restrict(body []byte) (uint32, error) {
	if body[0] == headerErr {
		return 0, nil
	}
	end := bytes.IndexByte(body[1:], 0) // the server version
	// version, thread id, 8 bytes of scramble and a filler precede the flags
	low := 1 + end + 1 + 4 + 8 + 1
	if body[0] != 10 || end < 0 || len(body) < low+2 {
		return 0, errors.New("unknown greeting of the server")
	}
	caps := uint32(binary.LittleEndian.Uint16(body[low:])) &^ capUnreadable
	binary.LittleEndian.PutUint16(body[low:], uint16(caps))
	high := low + 2 + 1 + 2 // charset and status in between
	if len(body) >= high+2 {
		upper := uint32(binary.LittleEndian.Uint16(body[high:])) << 16 &^ capUnreadable
		binary.LittleEndian.PutUint16(body[high:], uint16(upper>>16))
		caps |= upper
	}
	// length of the scramble and 6 reserved bytes, then the flags of MariaDB
	if mariadb := high + 2 + 1 + 6; caps&capLongPassword == 0 && len(body) >= mariadb+4 {
		clear(body[mariadb : mariadb+4])
	}
	return caps, nil
}
