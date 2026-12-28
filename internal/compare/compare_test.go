package compare

import (
	"fmt"
	"math/big"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
)

var epoch = time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)

// answer is a request with its effects. Its body can contain NOW, which becomes
// the time of the request.
type answer struct {
	status   int
	body     string
	header   http.Header
	err      error
	queries  []pgwire.Query
	calls    []observe.Call
	rows     []observe.RowChange
	commands []observe.Command
}

func ok(body string, queries ...pgwire.Query) answer {
	return answer{status: 200, body: body, queries: queries}
}

// q is a statement. Arguments are text parameters, nil is NULL. A tag that
// starts with "!" is an error code.
func q(sql, tag string, args ...any) pgwire.Query {
	out := pgwire.Query{SQL: sql}
	if code, failed := strings.CutPrefix(tag, "!"); failed {
		out.Code = code
	} else {
		out.Tags = []string{tag}
	}
	for _, a := range args {
		p := pgwire.Param{Null: a == nil, OID: pgtype.TextOID}
		if a != nil {
			p.Value = fmt.Append(nil, a)
		}
		out.Params = append(out.Params, p)
	}
	return out
}

func inTx(tx int, q pgwire.Query) pgwire.Query { q.Tx = tx; return q }

func returning(q pgwire.Query, values ...string) pgwire.Query {
	for _, v := range values {
		q.Returned = append(q.Returned, pgwire.Param{OID: pgtype.TextOID, Value: []byte(v)})
	}
	return q
}

// play makes a run that began after the given time.
func play(after time.Duration, answers ...answer) Run {
	start := epoch.Add(after)
	s := &scenario.Scenario{Name: "s"}
	r := driver.Result{Scenario: s}
	watched := false
	for i, a := range answers {
		at := start.Add(time.Duration(i+1) * time.Second)
		s.Steps = append(s.Steps, scenario.Step{Request: "GET /"})
		st := driver.Step{Start: at, Response: driver.Response{
			Status: a.status, Header: a.header, Err: a.err,
			Body: []byte(strings.ReplaceAll(a.body, "NOW", at.Format(time.RFC3339))),
		}}
		for k, q := range a.queries {
			q.Start = at.Add(time.Duration(k) * time.Millisecond)
			st.Events = append(st.Events, observe.Event{Source: "pg", Query: &q})
		}
		for k, c := range a.calls {
			c.Start = at.Add(time.Duration(k) * time.Millisecond)
			st.Events = append(st.Events, observe.Event{Source: "http.pay", Call: &c})
		}
		for k, c := range a.commands {
			c.Start = at.Add(time.Duration(k) * time.Millisecond)
			st.Events = append(st.Events, observe.Event{Source: "redis.main", Command: &c})
		}
		for _, c := range a.rows {
			c.Commit = at
			st.Events = append(st.Events, observe.Event{Source: "pg", Row: &c})
		}
		watched = watched || a.rows != nil
		r.Steps = append(r.Steps, st)
	}
	return Run{Started: start, Results: []driver.Result{r}, Rows: watched}
}

func one(a answer) []answer { return []answer{a} }

type comparisonTest struct {
	name              string
	base, again, head []answer // again is base when empty
	want              []string // "kind: text", empty for no difference
}

func check(t *testing.T, tests []comparisonTest) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.again == nil {
				tt.again = tt.base
			}
			var got []string
			for _, f := range Compare(play(0, tt.base...), play(20*time.Second, tt.again...), play(90*time.Second, tt.head...)) {
				got = append(got, string(f.Kind)+": "+f.Text())
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(tt.want, "\n  "))
			}
		})
	}
}

func TestResponses(t *testing.T) {
	header := func(kv ...string) http.Header {
		h := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			h.Add(kv[i], kv[i+1])
		}
		return h
	}
	check(t, []comparisonTest{
		{"same", one(ok(`{"a":[1,{"b":null}]}`)), nil, one(ok(`{"a":[1, {"b":null}]}`)), nil},
		{"status", one(ok(`{"a":1}`)), nil, one(answer{status: 500, body: "oops"}), []string{"status: status 200 → 500"}},
		{"a new endpoint", one(answer{status: 404}), nil, one(ok("1")), []string{"succeeds: succeeds now: status 404 → 200"}},
		{"status varies in base", one(ok("")), one(answer{status: 503}), one(answer{status: 500}), nil},
		{"no answer", one(ok("")), nil, one(answer{err: fmt.Errorf("EOF")}), []string{"no_answer: no answer: EOF"}},
		{
			"fields", one(ok(`{"gone":1,"null":"x","type":1,"value":5,"was_null":null}`)), nil,
			one(ok(`{"null":null,"type":"1","value":6,"was_null":2,"new":true}`)),
			[]string{
				"field_missing: $.gone is gone, was 1", `field_null: $.null is null, was "x"`,
				`field_type: $.type has another type: number 1 → string "1"`, "value: $.value: 5 → 6", "value: $.was_null: null → 2",
				"field_new: $.new is new: true",
			},
		},
		{"numbers are compared as numbers", one(ok(`{"a":1.50,"b":1e2}`)), nil, one(ok(`{"a":1.5,"b":100}`)), nil},
		{
			"one finding for all elements", one(ok(`[{"e":"a"},{"e":"b"},{"e":"c"}]`)), nil, one(ok(`[{"e":null},{"e":null},{"e":null}]`)),
			[]string{`field_null: $[].e is null, was "a" (3 times)`},
		},
		{"one element less", one(ok(`[1,2,3]`)), nil, one(ok(`[1,3]`)), []string{"list_length: $ has 2 elements, had 3"}},
		{"another order", one(ok(`[{"n":1},{"n":2}]`)), nil, one(ok(`[{"n":2},{"n":1}]`)), []string{"list_order: $ has the same elements in another order"}},
		{"order is random", one(ok(`[1,2,3]`)), one(ok(`[2,1,3]`)), one(ok(`[3,1,2]`)), nil},
		{"order is random and an element is gone", one(ok(`[1,2,3]`)), one(ok(`[2,1,3]`)), one(ok(`[3,1]`)), []string{"list_length: $ has 2 elements, had 3"}},
		{"length is random", one(ok(`[1,2,3]`)), one(ok(`[1,2]`)), one(ok(`[1]`)), nil},
		{"random value", one(ok(`{"token":"abc"}`)), one(ok(`{"token":"def"}`)), one(ok(`{"token":"xyz"}`)), nil},
		{"random value is null now", one(ok(`{"token":"abc"}`)), one(ok(`{"token":"def"}`)), one(ok(`{"token":null}`)), []string{`field_null: $.token is null, was (hidden)`}},
		{"random value is gone", one(ok(`{"token":"abc"}`)), one(ok(`{"token":"def"}`)), one(ok(`{}`)), []string{`field_missing: $.token is gone, was (hidden)`}},
		{"field is not always there", one(ok(`{"a":1}`)), one(ok(`{}`)), one(ok(`{}`)), nil},
		{"field appears sometimes", one(ok(`{}`)), one(ok(`{"a":1}`)), one(ok(`{"a":1}`)), nil},
		{"text", one(ok("a\nb\nc")), nil, one(ok("a\nx\nc")), []string{"body: body changed: b → x"}},
		{"text with a random part", one(ok("<p>1")), one(ok("<p>2")), one(ok("<p>3")), nil},
		{
			"headers",
			one(answer{status: 200, header: header("X-Gone", "1", "Cache-Control", "no-store", "Date", "x", "Set-Cookie", "s=1; Path=/; HttpOnly; Secure")}), nil,
			one(answer{status: 200, header: header("X-New", "1", "Cache-Control", "public", "Date", "y", "Set-Cookie", "s=1; Path=/; Secure")}),
			[]string{
				"header: header Cache-Control: no-store → public", "header: header Set-Cookie s attributes: Path=/; HttpOnly; Secure → Path=/; Secure",
				"header_missing: header X-Gone is gone, was 1", "header_new: header X-New is new: 1",
			},
		},
		{
			"random cookie and header",
			one(answer{status: 200, header: header("X-Id", "1", "Set-Cookie", "s=1")}), one(answer{status: 200, header: header("X-Id", "2", "Set-Cookie", "s=2")}),
			one(answer{status: 200, header: header("X-Id", "3", "Set-Cookie", "s=3")}), nil,
		},
		{"base stops first", []answer{ok("1")}, nil, []answer{ok("1"), ok("2")}, nil},
	})
}

func TestTimes(t *testing.T) {
	seed := func(after time.Duration) string { return epoch.Add(after - 24*time.Hour).Format(time.RFC3339) }
	expiry := func(after, life time.Duration) string {
		return fmt.Sprintf(`{"exp":%d}`, epoch.Add(after+life).Unix())
	}
	check(t, []comparisonTest{
		// play starts the three runs at 0s, 20s and 90s.
		{"follows the request", one(ok(`{"at":"NOW"}`)), nil, one(ok(`{"at":"NOW"}`)), nil},
		{"follows the test data", one(ok(`"` + seed(0) + `"`)), one(ok(`"` + seed(20*time.Second) + `"`)), one(ok(`"` + seed(90*time.Second) + `"`)), nil},
		{"unix time", one(ok(expiry(0, time.Hour))), one(ok(expiry(20*time.Second, time.Hour))), one(ok(expiry(90*time.Second, time.Hour))), nil},
		{
			"expires later than before", one(ok(expiry(0, time.Hour))), one(ok(expiry(20*time.Second, time.Hour))), one(ok(expiry(90*time.Second, 2*time.Hour))),
			[]string{fmt.Sprintf("value: $.exp: %d → %d", epoch.Add(time.Hour).Unix(), epoch.Add(2*time.Hour+90*time.Second).Unix())},
		},
		{
			"a fixed date changed", one(ok(`"2020-01-01T00:00:00Z"`)), nil, one(ok(`"2020-01-02T00:00:00Z"`)),
			[]string{`value: $: "2020-01-01T00:00:00Z" → "2020-01-02T00:00:00Z"`},
		},
	})
}

func TestTokens(t *testing.T) {
	// {"sub":"7","iat":...} at the start of base and of head
	const base, head = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiI3IiwiaWF0IjoxNzc4MDUxMjg5LCJqdGkiOiJhIn0.x", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiI3IiwiaWF0IjoxNzc4MDUxMzc5LCJqdGkiOiJiIn0.y"
	const other = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiI4IiwiaWF0IjoxNzc4MDUxMzc5LCJqdGkiOiJiIn0.y"
	p := &pair{a: &step{started: epoch, seeded: epoch}, b: &step{started: epoch.Add(90 * time.Second), seeded: epoch.Add(90 * time.Second)}}
	if !p.same("token", base, head) {
		t.Errorf("same claims are different: %v %v", claims(base), claims(head))
	}
	if p.same("token", base, other) {
		t.Error("another subject counts as the same")
	}
	if claims("a.b.c") != nil || claims("eyJ.!.x") != nil {
		t.Error("read claims from something else")
	}
}

const (
	insertOrder = "INSERT INTO orders (note) VALUES ($1) RETURNING id"
	insertAudit = "INSERT INTO audit (order_id, action) VALUES ($1, 'created')"
	uuidA       = "aaaaaaaa-0000-4000-8000-000000000001"
	uuidB       = "bbbbbbbb-0000-4000-8000-000000000001"
	uuidC       = "cccccccc-0000-4000-8000-000000000001"
	uuidX       = "dddddddd-0000-4000-8000-000000000001"
)

func TestIdentities(t *testing.T) {
	create := func(id, audited string) []answer {
		return []answer{
			ok(`{"id":`+id+`}`, returning(q(insertOrder, "INSERT 0 1", "n"), id), q(insertAudit, "INSERT 0 1", audited)),
			{status: 302, header: http.Header{"Location": {"/orders/" + id + "?x=1"}}, body: `{"order_id":` + id + `,"qty":4}`},
		}
	}
	withUUID := func(id, audited string) []answer {
		return one(ok(`{"id":"`+id+`"}`, q("INSERT INTO orders (id) VALUES ($1)", "INSERT 0 1", id), q(insertAudit, "INSERT 0 1", audited)))
	}
	quantity := create("5", "5")
	quantity[1].body = `{"order_id":5,"qty":5}`
	check(t, []comparisonTest{
		{"shifted sequence", create("4", "4"), nil, create("5", "5"), nil},
		{"wrong record, same ids", create("4", "4"), nil, create("4", "1"), []string{"identity: audit.order_id points to another record: 4 → 1"}},
		{"wrong record, shifted ids", create("4", "4"), nil, create("5", "1"), []string{"identity: audit.order_id points to another record: 4 → 1"}},
		{"a quantity is not an id", create("4", "4"), nil, quantity, []string{"value: $.qty: 4 → 5"}},
		{"random ids", withUUID(uuidA, uuidA), withUUID(uuidB, uuidB), withUUID(uuidC, uuidC), nil},
		{"wrong record, random ids", withUUID(uuidA, uuidA), withUUID(uuidB, uuidB), withUUID(uuidC, uuidX), []string{"identity: audit.order_id points to another record: " + uuidA + " → " + uuidX}},
		{
			"wrong record in the response", withUUID(uuidA, uuidA), withUUID(uuidB, uuidB),
			one(ok(`{"id":"`+uuidX+`"}`, withUUID(uuidC, uuidC)[0].queries...)),
			[]string{"identity: $.id points to another record: " + uuidA + " → " + uuidX},
		},
	})
}

func TestQueries(t *testing.T) {
	const byID = "SELECT * FROM items WHERE order_id = $1"
	perRow := func(sql string, n int) (out []pgwire.Query) {
		for i := range n {
			out = append(out, q(sql, "SELECT 1", i))
		}
		return out
	}
	item := func(sql, tag string, args ...any) answer { return ok("", q(sql, tag, args...)) }
	check(t, []comparisonTest{
		{"only white space, comments and values", one(item("SELECT  1 -- x", "SELECT 1")), nil, one(item("select /* a /* b */ */ 1;", "SELECT 1")), nil},
		{"length of a list", one(item("SELECT * FROM a WHERE id IN ($1, $2)", "SELECT 1", 1, 2)), nil, one(item("SELECT * FROM a WHERE id IN ($1,$2)", "SELECT 1", 1, 2)), nil},
		{
			"one query per row", one(item("SELECT * FROM items WHERE order_id = ANY($1)", "SELECT 9", "{1,2,3}")), nil, one(ok("", perRow(byID, 3)...)),
			[]string{"repeated_query: runs 3 times, was 0: select * from items where order_id = ?", "queries: statements changed: select * from items where order_id = any ( ? ) → nothing"},
		},
		{"two lookups are not a loop", one(item("SELECT 1 FROM a", "SELECT 1")), nil, one(ok("", perRow(byID, 2)...)), []string{"queries: statements changed: select ? from a → select * from items where order_id = ?"}},
		{
			"a loop with another text", one(ok("", perRow(byID, 5)...)), nil, one(ok("", perRow("SELECT id FROM items WHERE order_id = $1", 5)...)),
			[]string{"queries: statements changed: select * from items where order_id = ? → select id from items where order_id = ?"},
		},
		{"number of queries varies", one(ok("", perRow(byID, 1)...)), one(ok("", perRow(byID, 6)...)), one(ok("", perRow(byID, 4)...)), nil},
		{"other parameters of a read", one(item(byID, "SELECT 1", 1)), nil, one(item(byID, "SELECT 1", 2)), []string{"queries: statements changed:  → other parameters"}},
		{"random parameters of a read", one(item(byID, "SELECT 1", 1)), one(item(byID, "SELECT 1", 2)), one(item(byID, "SELECT 1", 3)), nil},
		{"write is gone", one(item(insertAudit, "INSERT 0 1", 1)), nil, one(ok("")), []string{"write_lost: audit is not written any more: insert into audit ( order_id , action ) values ( ? )"}},
		{"write is new", one(ok("")), nil, one(item("UPDATE a SET b = 1", "UPDATE 2")), []string{"write_new: a is written now: update a set b = ?"}},
		{"new write without effect", one(ok("")), nil, one(item("UPDATE a SET b = 1", "UPDATE 0")), nil},
		{"written value", one(item("UPDATE a SET b = $1 WHERE id = 1", "UPDATE 1", "x")), nil, one(item("UPDATE a SET b = $1 WHERE id = 1", "UPDATE 1", nil)), []string{"write_value: a.b gets another value: x → NULL"}},
		{"random written value", one(item("UPDATE a SET b = $1", "UPDATE 1", "x")), one(item("UPDATE a SET b = $1", "UPDATE 1", "y")), one(item("UPDATE a SET b = $1", "UPDATE 1", "z")), nil},
		{"more rows", one(item("DELETE FROM a WHERE b = 1", "DELETE 1")), nil, one(item("DELETE FROM a WHERE b = 1", "DELETE 7")), []string{"write_rows: delete a affects 7 rows, was 1"}},
		{"more values", one(item("INSERT INTO a (b) VALUES ($1)", "INSERT 0 1", 1)), nil, one(item("INSERT INTO a (b) VALUES ($1), ($2)", "INSERT 0 2", 1, 2)), []string{"write_value: a gets another value: 1 values → 2 values"}},
		{
			"same rows, other statements", one(item("INSERT INTO i (o, s) SELECT $1, unnest($2::text[])", "INSERT 0 2", 7, "a")), nil,
			one(ok("", q("INSERT INTO i (o, s) VALUES ($1, $2)", "INSERT 0 1", 7, "a"), q("INSERT INTO i (o, s) VALUES ($1, $2)", "INSERT 0 1", 7, "a"))),
			[]string{"queries: statements changed: insert into i ( o , s ) select ? , unnest ( ? :: text [ ] ) → insert into i ( o , s ) values ( ? )"},
		},
		{"copy instead of insert", one(item("INSERT INTO i VALUES (1), (2)", "INSERT 0 2")), nil, one(item("COPY i FROM STDIN", "COPY 2")), []string{"queries: statements changed: insert into i values ( ? ) → copy i from stdin"}},
		{"soft delete", one(item("DELETE FROM a WHERE id = 1", "DELETE 1")), nil, one(item("UPDATE a SET gone = true WHERE id = 1", "UPDATE 1")), []string{"write_changed: a is written differently: delete from a where id = ? → update a set gone = true where id = ?"}},
		{
			"rolled back", one(ok("", inTx(1, q("BEGIN", "BEGIN")), inTx(1, q(insertAudit, "INSERT 0 1", 1)), inTx(1, q("COMMIT", "COMMIT")))), nil,
			one(ok("", inTx(1, q("BEGIN", "BEGIN")), inTx(1, q(insertAudit, "INSERT 0 1", 1)), inTx(1, q("COMMIT", "ROLLBACK")))),
			[]string{"write_lost: audit is not written any more: insert into audit ( order_id , action ) values ( ? )"},
		},
		{"failing statement", one(ok("")), nil, one(item("SELECT x", "!42703")), []string{"query_error: statement fails: 42703 : select x"}},
		{"fails in base too", one(item("SELECT x", "!42703")), nil, one(item("SELECT x", "!42703")), nil},
		{"drivers and settings", one(ok("")), nil, one(ok("", q("SET x = 1", "SET"), q("SELECT * FROM pg_catalog.pg_type", "SELECT 1"), q("-- ping", ""))), nil},
	})
}

func TestUnreliable(t *testing.T) {
	base := play(0, ok("1"), ok("1"), answer{status: 404})
	again := play(0, ok("1"), answer{status: 500}, answer{err: fmt.Errorf("EOF")})
	got := Unreliable(base, again)
	if len(got) != 2 || !strings.Contains(got[0], "request 2") || !strings.Contains(got[0], "status 200 and status 500") || !strings.Contains(got[1], "no answer (EOF)") {
		t.Errorf("got %q", got)
	}
}

func TestDecide(t *testing.T) {
	body := func(texts ...string) (out []Run) {
		for _, text := range texts {
			out = append(out, play(0, ok(text)))
		}
		return out
	}
	tests := []struct {
		name           string
		base, head     []Run
		sure, unstable int
	}{
		{"every time", body("1", "1", "1", "1", "1"), body("2", "2", "2", "2"), 1, 0},
		{"no difference", body("1", "1"), body("1"), 0, 0},
		{"first look", body("1", "1"), body("2"), 1, 0},
		{"not in the second run of head", body("1", "1", "1"), body("2", "1"), 0, 1},
		{"base does it as well", body("1", "1", "2"), body("2", "2"), 0, 1},
		{"base does it later", body("1", "1", "1", "2", "1"), body("2", "2", "2", "2"), 0, 1},
		{"not in the last run of head", body("1", "1", "1", "1", "1"), body("2", "2", "2", "1"), 0, 1},
	}
	for _, tt := range tests {
		sure, unstable := Decide(tt.base, tt.head)
		if len(sure) != tt.sure || len(unstable) != tt.unstable {
			t.Errorf("%s: %d sure and %d unstable, want %d and %d", tt.name, len(sure), len(unstable), tt.sure, tt.unstable)
		}
	}
}

func TestFingerprint(t *testing.T) {
	status := func(after time.Duration, code int) string {
		found := Compare(play(0, ok("")), play(0, ok("")), play(after, answer{status: code}))
		return found[0].Fingerprint
	}
	if status(0, 500) != status(time.Hour, 500) {
		t.Error("fingerprint changes from run to run")
	}
	if status(0, 500) == status(0, 404) {
		t.Error("fingerprint does not follow the behaviour")
	}
}

func TestDecode(t *testing.T) {
	m := pgtype.NewMap()
	encode := func(oid uint32, v any) pgwire.Param {
		data, err := m.Encode(oid, pgtype.BinaryFormatCode, v, nil)
		if err != nil {
			t.Fatal(err)
		}
		return pgwire.Param{OID: oid, Binary: true, Value: data}
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		in   pgwire.Param
		want string
	}{
		{encode(pgtype.Int8OID, int64(42)), "42"},
		{encode(pgtype.BoolOID, true), "true"},
		{encode(pgtype.Float8OID, 1.5), "1.5"},
		{encode(pgtype.TextOID, "x"), "x"},
		{encode(pgtype.UUIDOID, pgtype.UUID{Bytes: [16]byte{0xaa, 0xaa, 0xaa, 0xaa, 0, 0, 0x40, 0, 0x80, 0, 0, 0, 0, 0, 0, 1}, Valid: true}), uuidA},
		{encode(pgtype.NumericOID, pgtype.Numeric{Int: big.NewInt(1250), Exp: -2, Valid: true}), "12.50"},
		{encode(pgtype.TimestamptzOID, at), "2026-01-02T03:04:05Z"},
		{encode(pgtype.ByteaOID, []byte("raw")), "raw"},
		{encode(pgtype.TextArrayOID, []string{"a", "b"}), "a|b"},
		{encode(pgtype.Int4ArrayOID, []int32{1, 2}), "1|2"},
		{pgwire.Param{OID: pgtype.TimestamptzOID, Value: []byte("2026-01-02 05:04:05+02")}, "2026-01-02T03:04:05Z"},
		{pgwire.Param{OID: pgtype.TextArrayOID, Value: []byte(`{"a,b",c,"q\"",NULL,"NULL"}`)}, `a,b|c|q"|NULL|NULL`},
		{pgwire.Param{OID: pgtype.TextArrayOID, Value: []byte(`{{a},{b}}`)}, `{{a},{b}}`},
		{pgwire.Param{OID: pgtype.Int4OID, Binary: true, Value: []byte("broken")}, "broken"},
		{pgwire.Param{OID: pgtype.TextArrayOID, Binary: true, Value: []byte("\x00\x00\x00\x09broken")}, "\x00\x00\x00\tbroken"},
		{pgwire.Param{OID: 999999, Value: []byte("custom")}, "custom"},
		{pgwire.Param{Null: true}, "NULL"},
	}
	for _, tt := range tests {
		var got []string
		for _, v := range decode(m, tt.in) {
			got = append(got, v.String())
		}
		if s := strings.Join(got, "|"); s != tt.want {
			t.Errorf("oid %d: %q, want %q", tt.in.OID, s, tt.want)
		}
	}
}

func TestDoubtful(t *testing.T) {
	tests := []struct {
		name        string
		base, again string
		want        bool
	}{
		{"nothing random", `{"a":"x"}`, `{"a":"x"}`, false},
		{"token", `{"a":"x","t":"QzzPq1mSoFNA"}`, `{"a":"x","t":"b7Yk2mSoXNc"}`, false},
		{"time", `{"a":"x","t":"NOW"}`, `{"a":"x","t":"NOW"}`, false},
		{"random text", `{"a":"x","t":"What is a join?"}`, `{"a":"x","t":"What is an index?"}`, true},
		{"random number", `{"a":"x","t":3}`, `{"a":"x","t":4}`, true},
		{"random length", `{"a":"x","t":[1]}`, `{"a":"x","t":[1,1]}`, true},
	}
	for _, tt := range tests {
		// The second request has the difference, chance in the first one counts.
		found := Compare(play(0, ok(tt.base), ok("1")), play(time.Minute, ok(tt.again), ok("1")), play(2*time.Minute, ok(tt.base), ok("2")))
		if len(found) != 1 || found[0].Doubtful != tt.want {
			t.Errorf("%s: %+v", tt.name, found)
		}
	}
	// A random pick that comes back empty is a difference, but needs more runs.
	pick := Compare(play(0, ok(`[{"t":"What?"}]`)), play(0, ok(`[{"t":"Why?"}]`)), play(0, ok(`[]`)))
	if len(pick) != 1 || pick[0].Kind != finding.ListLength || !pick[0].Doubtful {
		t.Errorf("random pick: %+v", pick)
	}
	random := ok("1", q("SELECT id FROM q ORDER BY random() LIMIT 1", "SELECT 1"))
	other := random
	other.body = "2"
	if found := Compare(play(0, random), play(0, random), play(0, other)); len(found) != 1 || !found[0].Doubtful {
		t.Errorf("random query: %+v", found)
	}
}

func TestLateWorkThatSlipped(t *testing.T) {
	// The audit entry of the first request, late in every run.
	const audit = "INSERT INTO audit (action) VALUES ($1)"
	late := func(r Run, q pgwire.Query, step int, at time.Duration) Run {
		q.Start = r.Started.Add(at)
		e := observe.Event{Source: "pg", Query: &q, Late: true}
		if step < 0 {
			r.Stray = append(r.Stray, e)
		} else {
			e.Late = step == 0
			r.Results[0].Steps[step].Events = append(r.Results[0].Steps[step].Events, e)
		}
		return r
	}
	three := func() []answer { return []answer{ok("1"), ok("1"), ok("1")} }
	// play sends the requests at 1s, 2s and 3s.
	normal := func(action string) Run {
		return late(play(0, three()...), q(audit, "INSERT 0 1", action), 0, 1100*time.Millisecond)
	}
	stray := func(action string) Run {
		return late(play(0, three()...), q(audit, "INSERT 0 1", action), -1, 1900*time.Millisecond)
	}
	next := func(action string) Run {
		return late(play(0, three()...), q(audit, "INSERT 0 1", action), 1, 2100*time.Millisecond)
	}
	tests := []struct {
		name              string
		base, again, head Run
		want              []finding.Kind
	}{
		{"between two requests", normal("a"), stray("a"), normal("a"), nil},
		{"during the next request", normal("a"), normal("a"), next("a"), nil},
		{"in both base runs", stray("a"), next("a"), normal("a"), nil},
		{"with another value", stray("a"), normal("a"), next("b"), []finding.Kind{finding.WriteValue}},
		{"really gone", normal("a"), stray("a"), play(0, three()...), []finding.Kind{finding.WriteLost}},
		{"much later is something else", normal("a"), normal("a"), late(play(0, three()...), q(audit, "INSERT 0 1", "a"), -1, 3500*time.Millisecond), []finding.Kind{finding.WriteLost}},
	}
	for _, tt := range tests {
		var got []finding.Kind
		for _, f := range Compare(tt.base, tt.again, tt.head) {
			got = append(got, f.Kind)
			if f.Step != 1 {
				t.Errorf("%s: found at request %d", tt.name, f.Step)
			}
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}
