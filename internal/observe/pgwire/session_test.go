package pgwire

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

// msg builds a protocol message. Strings get their terminator, integers their
// wire size.
func msg(typ byte, fields ...any) []byte {
	var body []byte
	for _, f := range fields {
		switch f := f.(type) {
		case string:
			body = append(append(body, f...), 0)
		case byte:
			body = append(body, f)
		case int16:
			body = binary.BigEndian.AppendUint16(body, uint16(f))
		case int:
			body = binary.BigEndian.AppendUint32(body, uint32(f))
		case []byte:
			body = append(body, f...)
		}
	}
	out := binary.BigEndian.AppendUint32([]byte{typ}, uint32(len(body)+4))
	return append(out, body...)
}

// The messages most tests need.
func parse(name, sql string) []byte { return msg('P', name, sql, int16(0)) }
func bind(portal, stmt string) []byte {
	return msg('B', portal, stmt, int16(0), int16(0), int16(0))
}
func execute(portal string) []byte { return msg('E', portal, 0) }
func done(tag string) []byte       { return msg('C', tag) }
func ready(status byte) []byte     { return msg('Z', status) }
func failure(code string) []byte {
	return msg('E', byte('S'), "ERROR", byte('C'), code, byte('M'), "oops", byte(0))
}

var (
	sync1  = msg('S')
	parsed = msg('1')
	bound  = msg('2')
)

// step is what one side sends.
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

func play(t testing.TB, chunk int, steps []step) []Query {
	t.Helper()
	var got []Query
	var busy atomic.Int64
	ses := newSession(1, func(q Query) { got = append(got, q) }, &busy)
	ses.now = func() time.Time { return time.Time{} }
	ses.queued = &budget.Queue{}
	client := &framer{keep: keepClient, handle: ses.client}
	server := &framer{keep: keepServer, handle: ses.server}
	for _, st := range steps {
		f := server
		if st.client {
			f = client
		}
		for data := st.data; len(data) > 0; {
			n := min(chunk, len(data))
			if err := f.write(data[:n]); err != nil {
				return got
			}
			data = data[n:]
		}
	}
	ses.close()
	if n := busy.Load(); n != 0 {
		t.Errorf("still busy after the connection ended: %d", n)
	}
	if n := ses.queued.Used(); n != 0 {
		t.Errorf("budget not given back: %d", n)
	}
	return got
}

// text shows a query the way the tests below spell it.
func text(q Query) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s", q.SQL)
	for _, p := range q.Params {
		if p.Null {
			b.WriteString(" NULL")
		} else {
			fmt.Fprintf(&b, " %q", p.Value)
		}
	}
	if q.Tx != 0 {
		fmt.Fprintf(&b, " tx%d", q.Tx)
	}
	fmt.Fprintf(&b, " -> %s", strings.Join(q.Tags, ","))
	if q.Rows > 0 {
		fmt.Fprintf(&b, " (%d rows)", q.Rows)
	}
	if q.Code != "" {
		fmt.Fprintf(&b, " !%s", q.Code)
	}
	if q.Continued {
		b.WriteString(" continued")
	}
	if q.Aborted {
		b.WriteString(" aborted")
	}
	return b.String()
}

func TestSession(t *testing.T) {
	row := msg('D', int16(0))
	tests := []struct {
		name  string
		steps []step
		want  []string
	}{
		{"startup only", []step{s(msg('R', 0), msg('S', "a", "b"), msg('K', 1, 2), ready('I'))}, nil},
		{
			"simple",
			[]step{c(msg('Q', "select 1")), s(msg('T', int16(0)), row, done("SELECT 1"), ready('I'))},
			[]string{"select 1 -> SELECT 1 (1 rows)"},
		},
		{
			"several statements in one message",
			[]step{c(msg('Q', "a; b")), s(done("INSERT 0 1"), done("SELECT 0"), ready('I'))},
			[]string{"a; b -> INSERT 0 1,SELECT 0"},
		},
		{
			"empty query",
			[]step{c(msg('Q', "")), s(msg('I'), ready('I'))},
			[]string{" -> "},
		},
		{
			"simple error",
			[]step{c(msg('Q', "bad")), s(failure("42601"), ready('I')), c(msg('Q', "good")), s(done("SELECT 0"), ready('I'))},
			[]string{"bad ->  !42601", "good -> SELECT 0"},
		},
		{
			"parameters",
			[]step{
				c(parse("", "x"), msg('B', "", "", int16(0), int16(3), 1, []byte("7"), -1, 0, int16(0)), execute(""), sync1),
				s(parsed, bound, done("INSERT 0 1"), ready('I')),
			},
			[]string{`x "7" NULL "" -> INSERT 0 1`},
		},
		{
			"named statement used twice",
			[]step{
				c(parse("s1", "x"), msg('D', byte('S'), "s1"), sync1),
				s(parsed, msg('t', int16(0)), msg('n'), ready('I')),
				c(bind("", "s1"), execute(""), sync1), s(bound, done("SELECT 1"), ready('I')),
				c(bind("", "s1"), execute(""), sync1), s(bound, done("SELECT 2"), ready('I')),
			},
			[]string{"x -> SELECT 1", "x -> SELECT 2"},
		},
		{
			"pipeline: an error skips the rest up to the sync",
			[]step{
				c(parse("", "a"), bind("", ""), execute(""), parse("", "b"), bind("", ""), execute(""), parse("", "c"), bind("", ""), execute(""), sync1),
				c(parse("", "d"), bind("", ""), execute(""), sync1),
				s(parsed, bound, done("SELECT 1"), parsed, failure("23505"), ready('I')),
				s(parsed, bound, done("SELECT 4"), ready('I')),
			},
			[]string{"a -> SELECT 1", "b ->  !23505", "d -> SELECT 4"},
		},
		{
			"a skipped Close leaves the statement in place",
			[]step{
				c(parse("s1", "old"), sync1), s(parsed, ready('I')),
				c(parse("", "bad"), msg('C', byte('S'), "s1"), parse("s1", "new"), sync1), s(failure("42601"), ready('I')),
				c(bind("", "s1"), execute(""), sync1), s(bound, done("SELECT 1"), ready('I')),
			},
			[]string{"bad ->  !42601", "old -> SELECT 1"},
		},
		{
			"rows fetched in portions",
			[]step{
				c(msg('Q', "BEGIN")), s(done("BEGIN"), ready('T')),
				c(parse("", "x"), bind("p", ""), execute("p"), sync1), s(parsed, bound, row, row, msg('s'), ready('T')),
				c(execute("p"), sync1), s(row, done("SELECT 1"), ready('T')),
				c(msg('Q', "COMMIT")), s(done("COMMIT"), ready('I')),
			},
			[]string{"BEGIN tx1 -> BEGIN", "x tx1 ->  (2 rows)", "x tx1 -> SELECT 1 (1 rows) continued", "COMMIT tx1 -> COMMIT"},
		},
		{
			"transactions are numbered, also inside a pipeline",
			[]step{
				c(parse("", "begin"), bind("", ""), execute(""), parse("", "a"), bind("", ""), execute(""), parse("", "commit"), bind("", ""), execute(""), parse("", "b"), bind("", ""), execute(""), sync1),
				s(parsed, bound, done("BEGIN"), parsed, bound, done("SELECT 0"), parsed, bound, done("COMMIT"), parsed, bound, done("SELECT 0"), ready('I')),
				c(msg('Q', "begin")), s(done("BEGIN"), ready('T')),
				c(msg('Q', "rollback to savepoint x")), s(done("ROLLBACK"), ready('T')),
				c(msg('Q', "c")), s(done("SELECT 0"), ready('T')),
			},
			[]string{
				"begin tx1 -> BEGIN", "a tx1 -> SELECT 0", "commit tx1 -> COMMIT", "b -> SELECT 0",
				"begin tx2 -> BEGIN", "rollback to savepoint x tx2 -> ROLLBACK", "c tx2 -> SELECT 0",
			},
		},
		{
			"commit refused at sync",
			[]step{
				c(parse("", "a"), bind("", ""), execute(""), sync1), s(parsed, bound, done("INSERT 0 1"), failure("23503"), ready('I')),
				c(msg('Q', "b")), s(done("SELECT 0"), ready('I')),
			},
			[]string{"a -> INSERT 0 1", " ->  !23503", "b -> SELECT 0"},
		},
		{
			"copy in",
			[]step{
				c(msg('Q', "copy")), s(msg('G', byte(0), int16(0))),
				c(msg('d', []byte("1\n")), msg('c')), s(done("COPY 1"), ready('I')),
				c(msg('Q', "b")), s(done("SELECT 0"), ready('I')),
			},
			[]string{"copy -> COPY 1", "b -> SELECT 0"},
		},
		{
			"copy in, the first sync is ignored by the server",
			[]step{
				c(parse("", "copy"), bind("", ""), execute(""), sync1), s(parsed, bound, msg('G', byte(0), int16(0))),
				c(msg('d', []byte("1\n")), msg('c'), sync1), s(done("COPY 1"), ready('I')),
				c(msg('Q', "b")), s(done("SELECT 0"), ready('I')),
			},
			[]string{"copy -> COPY 1", "b -> SELECT 0"},
		},
		{
			"copy cancelled by the client",
			[]step{
				c(msg('Q', "copy")), s(msg('G', byte(0), int16(0))),
				c(msg('f', "no")), s(failure("57014"), ready('I')),
				c(msg('Q', "b")), s(done("SELECT 0"), ready('I')),
			},
			[]string{"copy ->  !57014", "b -> SELECT 0"},
		},
		{
			"copy into a missing table",
			[]step{
				c(parse("", "copy"), bind("", ""), execute(""), sync1), s(failure("42P01"), ready('I')),
				c(msg('Q', "b")), s(done("SELECT 0"), ready('I')),
			},
			[]string{"copy ->  !42P01", "b -> SELECT 0"},
		},
		{
			"connection ends in the middle",
			[]step{c(msg('Q', "pg_sleep"))},
			[]string{"pg_sleep ->  aborted"},
		},
		{
			"unknown statement",
			[]step{c(bind("", "nope"), execute(""), sync1), s(failure("26000"), ready('I'))},
			[]string{" ->  !26000"},
		},
	}
	for _, tt := range tests {
		for _, chunk := range []int{1 << 20, 1, 7} {
			t.Run(fmt.Sprintf("%s/%d", tt.name, chunk), func(t *testing.T) {
				var got []string
				for _, q := range play(t, chunk, tt.steps) {
					got = append(got, text(q))
				}
				if !reflect.DeepEqual(got, tt.want) {
					t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(tt.want, "\n  "))
				}
			})
		}
	}
}

func TestParameterTypes(t *testing.T) {
	got := play(t, 1<<20, []step{
		// The describe of the same pipeline names the type after the Bind was sent.
		c(parse("s", "x"), msg('D', byte('S'), "s"), msg('B', "", "s", int16(1), int16(1), int16(1), 4, 42, int16(0)), execute(""), sync1),
		s(parsed, msg('t', int16(1), 23), msg('n'), bound, done("SELECT 1"), ready('I')),
	})
	if len(got) != 1 || len(got[0].Params) != 1 {
		t.Fatalf("got %+v", got)
	}
	if p := got[0].Params[0]; p.OID != 23 || !p.Binary || len(p.Value) != 4 {
		t.Errorf("param = %+v", p)
	}
}

func TestHugeMessage(t *testing.T) {
	sql := strings.Repeat("x", maxKept+100)
	got := play(t, 1<<20, []step{c(msg('Q', sql)), s(done("SELECT 1"), ready('I')), c(msg('Q', "b")), s(done("SELECT 0"), ready('I'))})
	if len(got) != 2 || !got[0].Truncated || len(got[0].SQL) != maxKept || got[1].SQL != "b" {
		t.Errorf("got %d queries", len(got))
	}
}

func TestBadFrame(t *testing.T) {
	f := &framer{keep: keepClient, handle: func(byte, []byte, bool) {}}
	if err := f.write([]byte{'Q', 0, 0, 0, 1}); err == nil {
		t.Error("accepted a length below 4")
	}
}

// FuzzSession plays a random conversation. The input is a list of messages:
// one byte picks side and type, the next the size of the body.
func FuzzSession(f *testing.F) {
	const clientTypes, serverTypes = "QPBDECSFcfdHX", "12345CDEGHIKNRSTWZnstA"
	f.Add([]byte{0, 2, 'a', 0, 0x80 | 5, 2, 'b', 0, 0x80 | 17, 1, 'I'})
	f.Add([]byte{1, 4, 0, 'x', 0, 0, 2, 6, 0, 0, 0, 0, 0, 1, 4, 5, 0, 0, 0, 0, 0, 6, 0, 0x80 | 7, 4, 'C', '1', 0, 0, 0x80 | 17, 1, 'I'})
	f.Add([]byte{0, 2, 'c', 0, 0x80 | 8, 1, 0, 6, 0, 8, 0, 6, 0, 0x80 | 5, 2, 'b', 0, 0x80 | 17, 1, 'T'})
	f.Fuzz(func(t *testing.T, data []byte) {
		var steps []step
		for len(data) >= 2 {
			client, pick, size := data[0]&0x80 == 0, int(data[0]&0x7f), min(int(data[1]), len(data)-2)
			types := serverTypes
			if client {
				types = clientTypes
			}
			steps = append(steps, step{client, msg(types[pick%len(types)], data[2:2+size])})
			data = data[2+size:]
		}
		whole := play(t, 1<<20, steps)
		if bytewise := play(t, 1, steps); !reflect.DeepEqual(whole, bytewise) {
			t.Errorf("result depends on how the stream is cut:\n%+v\n%+v", whole, bytewise)
		}
		if len(whole) > len(steps) {
			t.Errorf("%d queries out of %d messages", len(whole), len(steps))
		}
	})
}

// FuzzFramer feeds bytes that need not be messages at all.
func FuzzFramer(f *testing.F) {
	f.Add(join([][]byte{msg('Q', "select 1"), msg('S')}))
	f.Fuzz(func(t *testing.T, data []byte) {
		play(t, 1<<20, []step{{true, data}, {false, data}})
	})
}

func TestBusy(t *testing.T) {
	var busy atomic.Int64
	ses := newSession(1, func(Query) {}, &busy)
	expect := func(when string, want int64) {
		t.Helper()
		if got := busy.Load(); got != want {
			t.Errorf("%s: busy = %d, want %d", when, got, want)
		}
	}
	expect("connecting", 1)
	ses.server('Z', []byte{'I'}, false)
	expect("idle", 0)
	ses.client('Q', []byte("begin\x00"), false)
	expect("running", 1)
	ses.server('C', []byte("BEGIN\x00"), false)
	ses.server('Z', []byte{'T'}, false)
	expect("in a transaction", 1)
	ses.close()
	expect("closed", 0)

	newSession(2, func(Query) {}, &busy).close()
	expect("gave up while connecting", 0)
}
