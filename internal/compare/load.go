package compare

import (
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

type loaded struct {
	name     string
	requests []string // as written, without the values of variables
	steps    []*step
	stopped  string // why the remaining requests were not sent
}

// step is a request with its effects, prepared for comparison.
type step struct {
	// References for values that depend on the clock.
	started, seeded time.Time

	response driver.Response
	reads    []*query
	writes   []*query // only what was committed
	failed   []*query
	calls    []*query // to other services
	stored   []*query // the rows that changed, by any means
	rows     bool     // whether stored is known
	all      []*query // everything, also what was rolled back
}

// query is a statement, a call or a changed row. They are compared in the same
// way.
type query struct {
	*shape
	call     *observe.Call // of class remote
	row      *observe.RowChange
	values   []value
	returned []value
	rows     int // affected or returned, from the command tag
	code     string
	message  string
	sql      statement
	undone   bool // rolled back
	late     bool // started after the response was complete
	// truncated means that only the beginning of it was seen.
	truncated bool
}

// statement is SQL as it was sent.
type statement struct {
	dialect dialect
	sql     string
}

// value is a parameter or literal as text.
type value struct {
	name string // column, if known
	text string
	null bool
}

func (v value) String() string {
	if v.null {
		return "NULL"
	}
	return v.text
}

func load(r Run) []loaded {
	committed := commits(r)
	shapes := map[statement]*shape{}
	types := pgtype.NewMap()
	names := sharedNames(r.Dependencies)

	var out []loaded
	for _, result := range r.Results {
		s := loaded{name: result.Scenario.Name, stopped: result.Stopped}
		for i, in := range result.Steps {
			st := &step{started: in.Start, seeded: r.Started, response: in.Response, rows: r.Rows}
			events := slices.Clone(in.Events)
			slices.SortStableFunc(events, func(a, b observe.Event) int { return a.Start().Compare(b.Start()) })
			for _, e := range events {
				if e.Row != nil {
					item := names.rename(loadRow(e.Row), e.Source)
					item.late = e.Late
					st.stored = append(st.stored, item)
					continue
				}
				if e.Call != nil {
					item := loadCall(e.Source, e.Call)
					item.late, item.truncated = e.Late, e.Call.Truncated
					st.calls, st.all = append(st.calls, item), append(st.all, item)
					continue
				}
				if e.Command != nil {
					item := names.rename(loadCommand(e.Command), e.Source)
					item.late, item.truncated = e.Late, e.Command.Truncated
					st.place(item, !item.undone)
					continue
				}
				q := e.Query
				id := statement{dialectOf(e.Source), q.SQL}
				sh := shapes[id]
				if sh == nil {
					sh = parseSQL(id.dialect, q.SQL)
					shapes[id] = sh
				}
				// Further portions of a result belong to the first one.
				if sh.class == ignored || q.Continued || q.Aborted {
					continue
				}
				item := &query{shape: sh, values: values(types, sh, q.Params), rows: affected(q.Tags), code: q.Code, message: q.Message, sql: id, late: e.Late, truncated: q.Truncated}
				for _, p := range q.Returned {
					item.returned = append(item.returned, decode(types, p)...)
				}
				st.place(names.rename(item, e.Source), q.Tx == 0 || committed[txKey{e.Source, q.Conn, q.Tx}])
			}
			s.requests = append(s.requests, result.Scenario.Steps[i].Request)
			s.steps = append(s.steps, st)
		}
		out = append(out, s)
	}
	return out
}

// place puts a statement or command where it belongs. done is false when it was
// taken back.
func (st *step) place(q *query, done bool) {
	switch {
	case q.class == ignored:
		return
	case q.code != "":
		st.failed = append(st.failed, q)
	case q.class == read:
		st.reads = append(st.reads, q)
	case done:
		st.writes = append(st.writes, q)
	default:
		q.undone = true
	}
	st.all = append(st.all, q)
}

type txKey struct {
	source   string
	conn, tx int
}

// commits returns the transactions that took effect. A COMMIT after an error
// has the tag ROLLBACK.
func commits(r Run) map[txKey]bool {
	out := map[txKey]bool{}
	for _, e := range r.Stray {
		if e.Query != nil && slices.Contains(e.Query.Tags, "COMMIT") {
			out[txKey{e.Source, e.Query.Conn, e.Query.Tx}] = true
		}
	}
	for _, result := range r.Results {
		for _, s := range result.Steps {
			for _, e := range s.Events {
				if e.Query != nil && slices.Contains(e.Query.Tags, "COMMIT") {
					out[txKey{e.Source, e.Query.Conn, e.Query.Tx}] = true
				}
			}
		}
	}
	return out
}

func affected(tags []string) (n int) {
	for _, t := range tags {
		last, err := strconv.Atoi(t[strings.LastIndexByte(t, ' ')+1:])
		if err == nil {
			n += last
		}
	}
	return n
}

func values(types *pgtype.Map, s *shape, params []pgwire.Param) []value {
	var out []value
	for _, sl := range s.slots {
		if sl.param == 0 {
			out = append(out, value{name: sl.name, text: sl.literal})
			continue
		}
		if sl.param > len(params) {
			continue
		}
		for _, v := range decode(types, params[sl.param-1]) {
			v.name = sl.name
			out = append(out, v)
		}
	}
	return out
}

// decode turns a value from the wire into text, an array into its elements.
func decode(types *pgtype.Map, p pgwire.Param) []value {
	if p.Null {
		return []value{{null: true}}
	}
	text := string(p.Value)
	t, known := types.TypeForOID(p.OID)
	if known && p.Binary {
		if _, isArray := t.Codec.(*pgtype.ArrayCodec); isArray {
			return binaryElements(types, p.Value)
		}
		text = binaryText(types, t, p)
	}
	if known {
		if _, isArray := t.Codec.(*pgtype.ArrayCodec); isArray {
			return elements(text)
		}
		if p.OID == pgtype.TimestamptzOID || p.OID == pgtype.TimestampOID {
			if at, ok := parseTime(text); ok {
				text = at.UTC().Format(time.RFC3339Nano)
			}
		}
	}
	return []value{{text: text}}
}

func binaryText(types *pgtype.Map, t *pgtype.Type, p pgwire.Param) string {
	v, err := t.Codec.DecodeDatabaseSQLValue(types, p.OID, pgtype.BinaryFormatCode, p.Value)
	if err != nil {
		return string(p.Value) // still good enough to tell whether it is equal
	}
	switch v := v.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case time.Time:
		return v.Format(time.RFC3339Nano)
	}
	return string(p.Value)
}

// binaryElements reads an array from its binary form: the number of dimensions,
// a flag, the element type, length and lower bound of each dimension, elements.
func binaryElements(types *pgtype.Map, b []byte) []value {
	whole := []value{{text: string(b)}}
	next := func() (n int32, ok bool) {
		if len(b) < 4 {
			return 0, false
		}
		n = int32(binary.BigEndian.Uint32(b))
		b = b[4:]
		return n, true
	}
	dimensions, _ := next()
	_, _ = next()
	oid, ok := next()
	if !ok || dimensions < 0 || int64(dimensions)*8 > int64(len(b)) {
		return whole
	}
	b = b[dimensions*8:]
	var out []value
	for len(b) > 0 {
		size, ok := next()
		if !ok || int64(size) > int64(len(b)) {
			return whole
		}
		p := pgwire.Param{Null: size < 0, Binary: true, OID: uint32(oid)}
		if !p.Null {
			p.Value, b = b[:size], b[size:]
		}
		out = append(out, decode(types, p)...)
	}
	return out
}

// elements splits "{a,\"b c\",NULL}". Nested arrays stay in one piece.
func elements(text string) []value {
	whole := []value{{text: text}}
	inner, ok := strings.CutSuffix(strings.TrimPrefix(text, "{"), "}")
	if !ok || inner == "" {
		return whole
	}
	var (
		out      []value
		b        strings.Builder
		inQuotes bool
		quoted   bool
	)
	end := func() {
		out = append(out, value{text: b.String(), null: !quoted && b.String() == "NULL"})
		b.Reset()
		quoted = false
	}
	for i := 0; i < len(inner); i++ {
		switch c := inner[i]; {
		case c == '\\' && i+1 < len(inner):
			i++
			b.WriteByte(inner[i])
		case c == '"':
			inQuotes, quoted = !inQuotes, true
		case !inQuotes && c == ',':
			end()
		case !inQuotes && (c == '{' || c == '}'):
			return whole
		default:
			b.WriteByte(c)
		}
	}
	end()
	return out
}
