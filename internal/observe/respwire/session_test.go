package respwire

import (
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

// req encodes words as a client sends them.
func req(line string) string {
	words := strings.Fields(line)
	out := fmt.Sprintf("*%d\r\n", len(words))
	for _, w := range words {
		out += fmt.Sprintf("$%d\r\n%s\r\n", len(w), w)
	}
	return out
}

func line(c Command) string {
	out := c.Name
	for _, a := range c.Args {
		out += " " + string(a)
	}
	out += " -> " + c.Reply + c.Err
	if c.Tx > 0 {
		out += fmt.Sprintf(" tx%d", c.Tx)
	}
	if c.DB > 0 {
		out += fmt.Sprintf(" db%d", c.DB)
	}
	if c.Discarded {
		out += " discarded"
	}
	if c.Aborted {
		out += " aborted"
	}
	return out
}

type trace struct {
	s              *session
	client, server *parser
	busy           atomic.Int64
	log            []string
}

func newTrace() *trace {
	t := &trace{}
	t.s = newSession(1, func(c Command) { t.log = append(t.log, line(c)) }, &t.busy)
	t.client = &parser{request: true, keep: maxArg, emit: t.s.client}
	t.server = &parser{keep: keepReply, emit: t.s.server}
	return t
}

func TestSession(t *testing.T) {
	// Steps beginning with ">" are sent by the client, "<" by the server, "busy"
	// and "idle" check the proxy.
	for name, tc := range map[string]struct {
		steps []string
		want  []string
	}{
		"pipeline": {
			[]string{">" + req("set a 1") + req("get a") + req("get b"), "busy", "<+OK\r\n$1\r\n1\r\n$-1\r\n", "idle"},
			[]string{"SET a 1 -> OK", "GET a -> 1", "GET b -> (nil)"},
		},
		"inline": {
			[]string{">\r\nset \"a b\" 'c'\r\n", "<+OK\r\n"},
			[]string{"SET a b c -> OK"},
		},
		"transaction": {
			[]string{
				">" + req("MULTI") + req("INCR a") + req("SELECT 2") + req("LPOP a") + req("EXEC"),
				"<+OK\r\n+QUEUED\r\n", "busy",
				"<+QUEUED\r\n+QUEUED\r\n*3\r\n:1\r\n+OK\r\n-WRONGTYPE no\r\n", "idle",
			},
			[]string{"MULTI -> OK tx1", "INCR a -> 1 tx1", "SELECT 2 -> OK tx1", "LPOP a -> WRONGTYPE no tx1 db2", "EXEC -> [3 elements] tx1 db2"},
		},
		"watched key changed": {
			[]string{">" + req("WATCH a") + req("MULTI") + req("INCR a") + req("EXEC"), "<+OK\r\n+OK\r\n+QUEUED\r\n*-1\r\n"},
			[]string{"WATCH a -> OK", "MULTI -> OK tx1", "INCR a ->  tx1 discarded", "EXEC -> (nil) tx1"},
		},
		"queueing failed": {
			[]string{">" + req("MULTI") + req("NOPE") + req("INCR a") + req("EXEC"), "<+OK\r\n-ERR unknown\r\n+QUEUED\r\n-EXECABORT x\r\n"},
			[]string{"MULTI -> OK tx1", "NOPE -> ERR unknown tx1 discarded", "INCR a ->  tx1 discarded", "EXEC -> EXECABORT x tx1"},
		},
		"discard": {
			[]string{">" + req("MULTI") + req("INCR a") + req("DISCARD") + req("GET a"), "<+OK\r\n+QUEUED\r\n+OK\r\n$-1\r\n", "idle"},
			[]string{"MULTI -> OK tx1", "INCR a ->  tx1 discarded", "DISCARD -> OK tx1", "GET a -> (nil)"},
		},
		"closed in a transaction": {
			[]string{">" + req("MULTI") + req("INCR a"), "<+OK\r\n+QUEUED\r\n", "close", "idle"},
			[]string{"MULTI -> OK tx1", "INCR a ->  tx1 discarded"},
		},
		"closed before the answer of EXEC": {
			[]string{">" + req("MULTI") + req("INCR a") + req("EXEC"), "<+OK\r\n+QUEUED\r\n", "close"},
			[]string{"MULTI -> OK tx1", "INCR a ->  tx1 aborted", "EXEC ->  tx1 aborted"},
		},
		"blocking": {
			[]string{">" + req("BLPOP q 0") + req("SET a 1"), "idle", "<*2\r\n$1\r\nq\r\n$1\r\nx\r\n", "busy", "<+OK\r\n", "idle"},
			[]string{"BLPOP q 0 -> [2 elements]", "SET a 1 -> OK"},
		},
		"xread": {
			[]string{">" + req("XREAD BLOCK 0 STREAMS s $"), "idle", "<*-1\r\n", ">" + req("XREAD STREAMS s 0"), "busy", "<*-1\r\n"},
			[]string{"XREAD BLOCK 0 STREAMS s $ -> (nil)", "XREAD STREAMS s 0 -> (nil)"},
		},
		"subscribe resp2": {
			[]string{
				">" + req("SUBSCRIBE a b"), "<*3\r\n$9\r\nsubscribe\r\n$1\r\na\r\n:1\r\n", "busy",
				"<*3\r\n$7\r\nmessage\r\n$1\r\na\r\n$2\r\nhi\r\n*3\r\n$9\r\nsubscribe\r\n$1\r\nb\r\n:2\r\n", "idle",
				">" + req("PING"), "<*2\r\n$4\r\npong\r\n$0\r\n\r\n",
				">" + req("UNSUBSCRIBE") + req("LRANGE l 0 -1"),
				"<*3\r\n$11\r\nunsubscribe\r\n$1\r\na\r\n:1\r\n*3\r\n$11\r\nunsubscribe\r\n$1\r\nb\r\n:0\r\n",
				"<*3\r\n$7\r\nmessage\r\n$1\r\na\r\n$1\r\nb\r\n", "idle",
			},
			[]string{"SUBSCRIBE a b -> OK", "PING -> [2 elements]", "UNSUBSCRIBE -> OK", "LRANGE l 0 -1 -> [3 elements]"},
		},
		"resp3": {
			[]string{
				">" + req("HELLO 3 AUTH me secret"), "<%1\r\n$5\r\nproto\r\n:3\r\n",
				">" + req("SUBSCRIBE a") + req("GET k"),
				"<>3\r\n$9\r\nsubscribe\r\n$1\r\na\r\n:1\r\n>3\r\n$7\r\nmessage\r\n$1\r\na\r\n$2\r\nhi\r\n",
				"<>2\r\n$10\r\ninvalidate\r\n*1\r\n$1\r\nk\r\n|1\r\n+ttl\r\n:5\r\n=7\r\ntxt:abc\r\n",
				">" + req("A") + req("B") + req("C") + req("D") + req("E"),
				"<,1.5\r\n#t\r\n(12345\r\n~2\r\n+a\r\n+b\r\n$?\r\n;4\r\nHell\r\n;1\r\no\r\n;0\r\n",
				">" + req("F") + req("G") + req("H"), "<*?\r\n:1\r\n%?\r\n+a\r\n:1\r\n.\r\n.\r\n_\r\n!9\r\nERR bulky\r\n",
			},
			[]string{
				"HELLO 3 AUTH (hidden) (hidden) -> {1 entries}", "SUBSCRIBE a -> OK", "GET k -> abc",
				"A -> 1.5", "B -> true", "C -> 12345", "D -> [2 elements]", "E -> Hello",
				"F -> [2 elements]", "G -> (nil)", "H -> ERR bulky",
			},
		},
		"monitor": {
			[]string{">" + req("MONITOR"), "<+OK\r\n+1339518083.1 [0 x] \"get\" \"a\"\r\n", "idle", ">" + req("RESET"), "<+1339518084.1 [0 x] \"reset\"\r\n+RESET\r\n"},
			[]string{"MONITOR -> OK", "RESET -> RESET"},
		},
		"replies turned off": {
			[]string{
				">" + req("CLIENT REPLY SKIP") + req("SET a 1") + req("CLIENT REPLY OFF") + req("SET b 1") + req("CLIENT REPLY ON") + req("GET a"),
				"<+OK\r\n$1\r\n1\r\n", "idle",
			},
			[]string{"CLIENT REPLY SKIP -> ", "SET a 1 -> ", "CLIENT REPLY OFF -> ", "SET b 1 -> ", "CLIENT REPLY ON -> OK", "GET a -> 1"},
		},
		"secrets": {
			[]string{
				">" + req("auth me pw") + req("config set requirepass pw") + req("acl setuser u on >pw") + req("migrate h 1 k 0 1 AUTH2 me pw"),
				"<+OK\r\n+OK\r\n+OK\r\n+OK\r\n",
			},
			[]string{
				"AUTH (hidden) (hidden) -> OK", "CONFIG SET requirepass (hidden) -> OK",
				"ACL SETUSER u on (hidden) -> OK", "MIGRATE h 1 k 0 1 AUTH2 (hidden) (hidden) -> OK",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Whole chunks and byte by byte: the result must be the same.
			for _, size := range []int{1 << 20, 1} {
				tr := newTrace()
				for i, step := range tc.steps {
					switch step {
					case "busy", "idle":
						if got := tr.busy.Load() > 0; got != (step == "busy") {
							t.Errorf("step %d: busy = %v, want %s", i, got, step)
						}
						continue
					case "close":
						tr.s.close()
						continue
					}
					p := tr.client
					if step[0] == '<' {
						p = tr.server
					}
					for b := []byte(step[1:]); len(b) > 0; {
						n := min(size, len(b))
						if err := p.write(b[:n]); err != nil {
							t.Fatalf("step %d: %v", i, err)
						}
						b = b[n:]
					}
				}
				if !reflect.DeepEqual(tr.log, tc.want) {
					t.Fatalf("chunks of %d: saw\n  %s\nwant\n  %s", size, strings.Join(tr.log, "\n  "), strings.Join(tc.want, "\n  "))
				}
			}
		})
	}
}

func TestCannotDecode(t *testing.T) {
	for name, tc := range map[string]struct {
		request bool
		in      string
	}{
		"tls":            {true, "\x16\x03\x01\x00"},
		"quotes":         {true, "get \"a\r\n"},
		"not a bulk":     {true, "*1\r\n:1\r\n"},
		"unknown type":   {false, "?\r\n"},
		"bad length":     {false, "$x\r\n"},
		"no line end":    {false, "$1\r\nab\r\n"},
		"no reply asked": {false, "+OK\r\n"},
		"deep":           {false, strings.Repeat("*1\r\n", maxDepth+1)},
	} {
		tr := newTrace()
		p := tr.server
		if tc.request {
			p = tr.client
		}
		if err := p.write([]byte(tc.in)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestLimits(t *testing.T) {
	var got []Command
	var busy atomic.Int64
	s := newSession(1, func(c Command) { got = append(got, c) }, &busy)
	client := &parser{request: true, keep: maxArg, emit: s.client}
	server := &parser{keep: keepReply, emit: s.server}
	big := strings.Repeat("x", 100_000)
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(client.write([]byte(req("SET k "+big) + req("GET k") + req("ECHO x"))))
	must(server.write([]byte("+OK\r\n$100000\r\n" + big + "\r\n+" + big + "\r\n")))
	if len(got) != 3 || !got[0].Truncated || len(got[0].Args[1]) != maxArg {
		t.Fatalf("%d commands, first one %v", len(got), got[0].Truncated)
	}
	if want := strings.Repeat("x", keepReply) + "... (100000 bytes)"; got[1].Reply != want {
		t.Errorf("reply %q", got[1].Reply)
	}
	if want := strings.Repeat("x", keepReply) + "..."; got[2].Reply != want {
		t.Errorf("reply %q", got[2].Reply)
	}
}

func FuzzParser(f *testing.F) {
	for _, seed := range []string{
		req("SET a 1") + req("MULTI") + req("SUBSCRIBE a") + req("EXEC"), "ping \"a\\x41\"\r\n",
		"+OK\r\n*2\r\n$1\r\na\r\n:1\r\n>3\r\n$7\r\nmessage\r\n$1\r\na\r\n$1\r\nb\r\n",
		"%?\r\n+a\r\n|1\r\n+b\r\n:1\r\n$?\r\n;1\r\nx\r\n;0\r\n.\r\n-ERR\r\n_\r\n",
		req("XREAD STREAMS a 0") + req("SORT a STORE b") + req("MIGRATE h 1 k 0 1 KEYS a b") + req("EVAL x 9"),
	} {
		f.Add(seed, seed, byte(3))
	}
	f.Fuzz(func(t *testing.T, client, server string, size byte) {
		tr := newTrace()
		for _, side := range []struct {
			p  *parser
			in string
		}{{tr.client, client}, {tr.server, server}} {
			for b := []byte(side.in); len(b) > 0; {
				n := min(int(size)+1, len(b))
				if side.p.write(b[:n]) != nil {
					break
				}
				b = b[n:]
			}
		}
		tr.s.close()
		if tr.busy.Load() != 0 {
			t.Error("still busy after close")
		}
	})
}
