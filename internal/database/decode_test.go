package database

import (
	"reflect"
	"testing"
	"time"
)

func TestParseLine(t *testing.T) {
	col := func(name, typ, text string) value { return value{Column: Column{Name: name, Text: text}, typ: typ} }
	null := func(name, typ string) value { return value{Column: Column{Name: name, Null: true}, typ: typ} }
	for _, tt := range []struct {
		name, data string
		want       line
	}{
		{"insert", `table public.t: INSERT: id[integer]:1 n[numeric]:-1.50 ok[boolean]:true note[text]:null empty[text]:''`,
			line{tables: [][2]string{{"public", "t"}}, op: "insert", new: []value{
				col("id", "integer", "1"), col("n", "numeric", "-1.50"), col("ok", "boolean", "t"), null("note", "text"), col("empty", "text", "")}}},
		{"quoted", `table "My ""S"""."a.b: c": INSERT: "Col [x]"[public."od]:d"[]]:'{it''s}' s[text]:'two
lines \ '' table x: INSERT: ' b[bit varying]:B'101' d[double precision]:-Infinity`,
			line{tables: [][2]string{{`My "S"`, "a.b: c"}}, op: "insert", new: []value{
				col("Col [x]", `public."od]:d"[]`, "{it's}"), col("s", "text", "two\nlines \\ ' table x: INSERT: "),
				col("b", "bit varying", "101"), col("d", "double precision", "-Infinity")}}},
		{"update with old", `table public.t: UPDATE: old-key: id[integer]:1 new-tuple: id[integer]:2 big[text]:unchanged-toast-datum`,
			line{tables: [][2]string{{"public", "t"}}, op: "update", old: []value{col("id", "integer", "1")}, new: []value{
				col("id", "integer", "2"), {Column: Column{Name: "big", Unchanged: true}, typ: "text"}}}},
		{"update", `table public.t: UPDATE: id[integer]:1`,
			line{tables: [][2]string{{"public", "t"}}, op: "update", new: []value{col("id", "integer", "1")}}},
		{"delete", `table public.t: DELETE: id[integer]:1`,
			line{tables: [][2]string{{"public", "t"}}, op: "delete", old: []value{col("id", "integer", "1")}}},
		{"delete unknown row", `table public.t: DELETE: (no-tuple-data)`,
			line{tables: [][2]string{{"public", "t"}}, op: "delete"}},
		{"truncate", `table public.a, s."B, c": TRUNCATE: restart_seqs cascade`,
			line{tables: [][2]string{{"public", "a"}, {"s", "B, c"}}, op: "truncate"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseLine(tt.data)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
	for _, data := range []string{"", "table t", "table public.t: INSERT: a[integer", "table public.t: INSERT: a[text]:'open"} {
		if _, err := parseLine(data); err == nil {
			t.Errorf("%q: no error", data)
		}
	}
}

func TestParseCommit(t *testing.T) {
	got, err := parseCommit("COMMIT 7 (at 2026-01-02 15:04:05.5+00)")
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 1, 2, 15, 4, 5, 500_000_000, time.UTC); !got.Equal(want) {
		t.Errorf("got %s, want %s", got, want)
	}
}
