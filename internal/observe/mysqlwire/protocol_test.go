package mysqlwire

import (
	"encoding/binary"
	"sync/atomic"
	"testing"
)

func TestValues(t *testing.T) {
	for _, tc := range []struct {
		typ      byte
		unsigned bool
		data     string
		want     string
	}{
		{typeTiny, false, "\xff", "-1"},
		{typeTiny, true, "\xff", "255"},
		{typeShort, false, "\x00\x80", "-32768"},
		{typeFloat, false, "\x00\x00\xc0\x3f", "1.5"},
		{typeDouble, false, "\x00\x00\x00\x00\x00\x00\xf8\xbf", "-1.5"},
		{typeDate, false, "\x04\xe8\x07\x03\x05", "2024-03-05"},
		{typeDatetime, false, "\x00", "0000-00-00 00:00:00"},
		{typeDatetime, false, "\x0b\xe8\x07\x03\x05\x0e\x1e\x09\xdc\x05\x00\x00", "2024-03-05 14:30:09.001500"},
		{typeTime, false, "\x08\x01\x01\x00\x00\x00\x02\x03\x04", "-26:03:04"},
		{typeTime, false, "\x00", "00:00:00"},
		{0xf6, false, "\x041.50", "1.50"},
	} {
		r := reader{b: []byte(tc.data), ok: true}
		if got := readValue(&r, paramType{tc.typ, tc.unsigned}); got != tc.want || !r.ok || len(r.b) != 0 {
			t.Errorf("type %#x of %q: %q, want %q", tc.typ, tc.data, got, tc.want)
		}
	}
}

func TestCannotObserve(t *testing.T) {
	for name, steps := range map[string][]step{
		"bulk execution":       {c(packet(comBulkExecute))},
		"binary log":           {c(packet(comBinlogDump))},
		"unasked answer":       {s(okay(0, 0, 2))},
		"unknown statement":    {c(execute(7, 1)), s(packet(1))},
		"broken result":        {c(query("A")), s(packet(0xfc))},
		"short parameters":     {c(prepare("?")), s(prepared(1, 0, 1), definition, eof(2)), c(execute(1, 0, 0, 1))},
		"short statement info": {c(prepare("?")), s(packet(0, 1))},
	} {
		if r := play(0, 1<<30, steps); r.err == nil || r.busy.Load() != 0 {
			t.Errorf("%s: error %v, busy %d", name, r.err, r.busy.Load())
		}
	}
	var busy atomic.Int64
	ses := newSession(1, nil, &busy)
	ses.serverCaps = capProtocol41
	if err := ses.client(packet(int32(capProtocol41 | capSSL))[headerSize:], 4); err == nil || busy.Load() != 0 {
		t.Errorf("TLS: error %v, busy %d", err, busy.Load())
	}
}

func TestClose(t *testing.T) {
	var got []Query
	var busy atomic.Int64
	ses := newSession(1, func(q Query) { got = append(got, q) }, &busy)
	ses.greeted, ses.open = true, true
	body := query("DO SLEEP(9)")[headerSize:]
	if err := ses.client(body, len(body)); err != nil {
		t.Fatal(err)
	}
	ses.close()
	if len(got) != 1 || !got[0].Aborted || busy.Load() != 0 {
		t.Errorf("saw %+v, busy %d", got, busy.Load())
	}
}

func TestRestrict(t *testing.T) {
	const offered = capLongPassword | capProtocol41 | capSSL | capCompress | capZstd | capDeprecateEOF
	for _, caps := range []uint32{offered, offered &^ capLongPassword} {
		body := packet(10, "8.4.0\x00", int32(1), "12345678", 0, int16(caps&0xffff), 33, int16(2),
			int16(caps>>16), 21, "\x00\x00\x00\x00\x00\x00", int32(-1), "123456789012\x00")[headerSize:]
		got, err := restrict(body)
		if want := caps &^ capUnreadable; err != nil || got != want {
			t.Errorf("offered %#x: got %#x, want %#x, %v", caps, got, want, err)
		}
		mariadb := binary.LittleEndian.Uint32(body[len(body)-17:])
		if cleared := mariadb == 0; cleared != (caps&capLongPassword == 0) {
			t.Errorf("offered %#x: MariaDB flags %#x", caps, mariadb)
		}
	}
	if _, err := restrict([]byte{9, 0}); err == nil {
		t.Error("old greeting accepted")
	}
}
