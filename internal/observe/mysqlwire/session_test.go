package mysqlwire

import (
	"encoding/binary"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe/budget"
)

// packet builds the packets of one message. Strings are taken as they are, bytes
// are single bytes, int16 and int32 have their wire size.
func packet(fields ...any) []byte {
	var body []byte
	for _, f := range fields {
		switch f := f.(type) {
		case string:
			body = append(body, f...)
		case byte:
			body = append(body, f)
		case int:
			body = append(body, byte(f))
		case int16:
			body = binary.LittleEndian.AppendUint16(body, uint16(f))
		case int32:
			body = binary.LittleEndian.AppendUint32(body, uint32(f))
		case []byte:
			body = append(body, f...)
		}
	}
	var out []byte
	for seq := 0; ; seq++ {
		n := min(len(body), maxPayload)
		out = append(out, byte(n), byte(n>>8), byte(n>>16), byte(seq))
		out = append(out, body[:n]...)
		body = body[n:]
		if n < maxPayload {
			return out
		}
	}
}

func okay(affected, id, status int) []byte { return packet(0, affected, id, int16(status), int16(0)) }
func eof(status int) []byte                { return packet(0xfe, int16(0), int16(status)) }
func last(status int) []byte               { return packet(0xfe, 0, 0, int16(status), int16(0)) }
func failure(code int) []byte              { return packet(0xff, int16(code), "#HY000oops") }
func query(sql string) []byte              { return packet(comQuery, sql) }
func prepare(sql string) []byte            { return packet(comPrepare, sql) }
func prepared(id, columns, params int) []byte {
	return packet(0, int32(id), int16(columns), int16(params), 0, int16(0))
}
func execute(id, flags int, rest ...any) []byte {
	return packet(append([]any{comExecute, int32(id), flags, int32(1)}, rest...)...)
}

var (
	definition = packet("\x03def")
	row        = packet("\x011")
)

type step struct {
	client bool
	data   []byte
}

func c(m ...[]byte) step { return step{true, join(m)} }
func s(m ...[]byte) step { return step{false, join(m)} }

func join(m [][]byte) (out []byte) {
	for _, b := range m {
		out = append(out, b...)
	}
	return out
}

type run struct {
	got  []Query
	busy atomic.Int64
	err  error
}

// play runs the steps of a connection that agreed on caps and is logged in.
func play(caps uint32, chunk int, steps []step) *run {
	r := &run{}
	ses := newSession(1, func(q Query) { r.got = append(r.got, q) }, &r.busy)
	ses.now = func() time.Time { return time.Time{} }
	ses.serverCaps = caps | capProtocol41
	ses.queued = &budget.Queue{}
	client := &framer{limit: maxKept, handle: ses.client}
	server := &framer{limit: maxServerKept, handle: ses.server}
	login := []step{c(packet(int32(caps|capProtocol41), int32(0), 33)), s(okay(0, 0, 2))}
	for _, st := range append(login, steps...) {
		f := server
		if st.client {
			f = client
		}
		for data := st.data; len(data) > 0; {
			n := min(chunk, len(data))
			if r.err = f.write(data[:n]); r.err != nil {
				return r
			}
			data = data[n:]
		}
	}
	return r
}

func lines(queries []Query) (out []string) {
	for _, q := range queries {
		line := q.SQL
		if len(q.Params) > 0 {
			var p []string
			for _, v := range q.Params {
				if v.Null {
					p = append(p, "NULL")
				} else {
					p = append(p, v.Text)
				}
			}
			line += " [" + strings.Join(p, "|") + "]"
		}
		line += fmt.Sprintf(" -> %d id=%d tx=%d", q.Rows, q.InsertID, q.Tx)
		if q.Code != "" {
			line += " !" + q.Code + " " + q.Message
		}
		if q.Aborted {
			line += " aborted"
		}
		out = append(out, line)
	}
	return out
}

const (
	inTrans = statusInTrans
	more    = statusMoreResults
)

var cases = []struct {
	name  string
	caps  uint32
	steps []step
	want  []string
	busy  int64
}{
	{
		name:  "result with EOF packets",
		steps: []step{c(query("SELECT 1")), s(packet(1), definition, eof(2), row, row, eof(2))},
		want:  []string{"SELECT 1 -> 2 id=0 tx=0"},
	},
	{
		name:  "result without them",
		caps:  capDeprecateEOF,
		steps: []step{c(query("SELECT 1")), s(packet(1), definition, row, last(2))},
		want:  []string{"SELECT 1 -> 1 id=0 tx=0"},
	},
	{
		name: "optional metadata",
		caps: capOptionalMetadata | capDeprecateEOF,
		steps: []step{
			c(query("SELECT 1")), s(packet(0, 1), row, last(2)),
			c(query("SELECT 2")), s(packet(1, 1), definition, row, last(2)),
			c(query("DO 1")), s(okay(0, 0, 2)),
		},
		want: []string{"SELECT 1 -> 1 id=0 tx=0", "SELECT 2 -> 1 id=0 tx=0", "DO 1 -> 0 id=0 tx=0"},
	},
	{
		name: "query attributes",
		caps: capQueryAttributes,
		steps: []step{
			c(packet(comQuery, 0, 1, "DO 1")), s(okay(0, 0, 2)),
			c(packet(comQuery, 1, 1, 0, 1, 0xfe, 0, 1, "a", 1, "x", "DO 2")), s(okay(0, 0, 2)),
		},
		want: []string{"DO 1 -> 0 id=0 tx=0", "DO 2 -> 0 id=0 tx=0"},
	},
	{
		name: "several results and transactions",
		steps: []step{
			c(query("BEGIN; INSERT; SELECT; COMMIT")),
			s(okay(0, 0, inTrans|more), okay(2, 7, inTrans|more), packet(1), definition, eof(inTrans|more), row, eof(inTrans|more), okay(0, 0, 2)),
			c(query("begin")), s(okay(0, 0, inTrans)),
			c(query("BEGIN")), s(okay(0, 0, inTrans)),
			c(query("COMMIT")), s(okay(0, 0, 2)),
		},
		want: []string{
			"BEGIN; INSERT; SELECT; COMMIT -> 3 id=7 tx=1", "begin -> 0 id=0 tx=2",
			"BEGIN -> 0 id=0 tx=3", "COMMIT -> 0 id=0 tx=3",
		},
	},
	{
		name: "errors",
		steps: []step{
			c(query("A")), s(failure(1064)),
			c(query("B")), s(okay(0, 0, inTrans)),
			c(query("C")), s(failure(1062)),
			c(query("D")), s(failure(errDeadlock)),
			c(prepare("E ?")), s(failure(1054)),
			c(query("F")), s(packet(1), definition, eof(2), row, failure(1317)),
			s(failure(4031)), // before the server hangs up
		},
		want: []string{
			"A -> 0 id=0 tx=0 !1064 oops", "B -> 0 id=0 tx=1", "C -> 0 id=0 tx=1 !1062 oops",
			"D -> 0 id=0 tx=1 !1213 oops", "E ? -> 0 id=0 tx=0 !1054 oops", "F -> 1 id=0 tx=0 !1317 oops",
		},
	},
	{
		name: "prepared",
		steps: []step{
			c(prepare("Q ? ? ?")), s(prepared(1, 1, 3), definition, definition, definition, eof(2), definition, eof(2)),
			// types sent, then reused
			c(execute(1, 0, 4, 1, 3, 0, 8, 0x80, 0xfd, 0, int32(-5), int32(-1), int32(-1))), s(okay(1, 1, 2)),
			c(execute(1, 0, 0, 0, int32(9), int32(1), int32(0), 2, "hi")), s(okay(1, 2, 2)),
			c(packet(comStmtClose, int32(1))),
			c(execute(1, 0)), s(failure(1243)),
		},
		want: []string{"Q ? ? ? [-5|18446744073709551615|NULL] -> 1 id=1 tx=0", "Q ? ? ? [9|1|hi] -> 1 id=2 tx=0"},
	},
	{
		name: "long data and reset",
		caps: capDeprecateEOF,
		steps: []step{
			c(prepare("Q ?")), s(prepared(1, 0, 1), definition),
			c(packet(comLongData, int32(1), int16(0), "ab")), c(packet(comLongData, int32(1), int16(0), "cd")),
			c(execute(1, 0, 0, 1, 0xfc, 0)), s(okay(0, 0, 2)),
			c(packet(comLongData, int32(1), int16(0), "gone")),
			c(packet(comStmtReset, int32(1))), s(okay(0, 0, 2)),
			c(execute(1, 0, 0, 0, 1, "e")), s(okay(0, 0, 2)),
			c(packet(comReset)), s(okay(0, 0, 2)),
			c(execute(1, 0)), s(failure(1243)),
		},
		want: []string{"Q ? [abcd] -> 0 id=0 tx=0", "Q ? [e] -> 0 id=0 tx=0"},
	},
	{
		name: "attributes of a prepared statement",
		caps: capQueryAttributes | capDeprecateEOF,
		steps: []step{
			c(prepare("Q")), s(prepared(1, 0, 0)),
			c(execute(1, cursorParamCount, 1, 0, 1, 1, 0, 1, "a", int32(3))), s(okay(0, 0, 2)),
		},
		want: []string{"Q -> 0 id=0 tx=0"},
	},
	{
		name: "cursor",
		steps: []step{
			c(prepare("Q")), s(prepared(1, 1, 0), definition, eof(2)),
			c(execute(1, 1)), s(packet(1), definition, eof(statusCursorExists)),
			c(packet(comFetch, int32(1), int32(2))), s(packet(0, 1), packet(0, 2), eof(statusCursorExists)),
			c(packet(comFetch, int32(1), int32(2))), s(packet(0, 3), eof(statusLastRowSent)),
			c(execute(1, 1)), s(packet(1), definition, eof(statusCursorExists)),
			c(packet(comStmtClose, int32(1))),
		},
		want: []string{"Q -> 3 id=0 tx=0", "Q -> 0 id=0 tx=0"},
	},
	{
		name: "cursor without EOF packets",
		caps: capDeprecateEOF,
		steps: []step{
			c(prepare("Q")), s(prepared(1, 1, 0), definition),
			c(execute(1, 1)), s(packet(1), definition, last(statusCursorExists)),
			c(packet(comFetch, int32(1), int32(9))), s(packet(0, 1), last(statusLastRowSent)),
		},
		want: []string{"Q -> 1 id=0 tx=0"},
	},
	{
		name: "file sent by the client",
		steps: []step{
			c(query("LOAD")), s(packet(0xfb, "f")),
			c(packet(comQuery, "data, not a command"), packet()), s(okay(3, 0, 2)),
		},
		want: []string{"LOAD -> 3 id=0 tx=0"},
	},
	{
		name: "pipelined and other commands",
		steps: []step{
			c(query("A"), packet(0x0e), packet(0x02, "db"), packet(comFieldList, "t\x00"), query("B"), packet(comQuit)),
			s(okay(1, 0, 2), okay(0, 0, 2), okay(0, 0, 2), definition, eof(2), okay(2, 0, 2)),
		},
		want: []string{"A -> 1 id=0 tx=0", "B -> 2 id=0 tx=0"},
	},
	{
		name: "change user",
		steps: []step{
			c(query("BEGIN")), s(okay(0, 0, inTrans)),
			c(packet(comChangeUser, "u")), s(packet(0xfe, "plugin")), c(packet("scramble")), s(okay(0, 0, 2)),
			c(query("A")), s(okay(0, 0, 2)),
		},
		want: []string{"BEGIN -> 0 id=0 tx=1", "A -> 0 id=0 tx=0"},
	},
	{
		name:  "row longer than a packet",
		steps: []step{c(query("Q")), s(packet(1), definition, eof(2), packet(0xfe, strings.Repeat("x", maxPayload+5)), eof(2))},
		want:  []string{"Q -> 1 id=0 tx=0"},
	},
	{
		name:  "running",
		steps: []step{c(query("A"))},
		busy:  1,
	},
	{
		name:  "open transaction",
		steps: []step{c(query("BEGIN")), s(okay(0, 0, inTrans))},
		want:  []string{"BEGIN -> 0 id=0 tx=1"},
		busy:  1,
	},
}

func TestSession(t *testing.T) {
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunks := []int{1, 7, 1 << 30}
			if len(tc.steps) == 2 {
				chunks = chunks[1:]
			}
			for _, chunk := range chunks {
				if chunk == 7 && len(join([][]byte{tc.steps[len(tc.steps)-1].data})) > 1<<20 {
					chunk = 4096
				}
				r := play(tc.caps, chunk, tc.steps)
				if r.err != nil {
					t.Fatalf("chunks of %d: %v", chunk, r.err)
				}
				if got := lines(r.got); !reflect.DeepEqual(got, tc.want) {
					t.Errorf("chunks of %d: saw\n  %s\nwant\n  %s", chunk, strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
				}
				if got := r.busy.Load(); got != tc.busy {
					t.Errorf("chunks of %d: busy %d, want %d", chunk, got, tc.busy)
				}
			}
		})
	}
}
