package mysqlwire

import (
	"encoding/binary"
	"testing"
)

// FuzzSession feeds any bytes from both sides. Every record of the input is a
// direction, a length and that many bytes of one message.
func FuzzSession(f *testing.F) {
	for _, tc := range cases {
		if tc.name == "row longer than a packet" {
			continue
		}
		var in []byte
		for _, st := range tc.steps {
			side := byte(0)
			if st.client {
				side = 1
			}
			in = binary.LittleEndian.AppendUint16(append(in, side), uint16(len(st.data)))
			in = append(in, st.data...)
		}
		f.Add(tc.caps, in)
	}
	f.Fuzz(func(t *testing.T, caps uint32, in []byte) {
		var steps []step
		for len(in) >= 3 {
			n := min(int(binary.LittleEndian.Uint16(in[1:])), len(in)-3)
			steps = append(steps, step{in[0]&1 == 1, in[3 : 3+n]})
			in = in[3+n:]
		}
		if r := play(caps, 5, steps); r.err != nil && r.busy.Load() != 0 {
			t.Errorf("busy %d after %v", r.busy.Load(), r.err)
		}
	})
}

func FuzzRestrict(f *testing.F) {
	f.Add([]byte("\x0a8.4.0\x00123456789012345678901234567890123456789012345"))
	f.Fuzz(func(_ *testing.T, body []byte) {
		if len(body) > 0 {
			_, _ = restrict(body)
		}
	})
}
