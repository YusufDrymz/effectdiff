package compare

import (
	"fmt"
	"strings"
	"testing"
)

func TestShape(t *testing.T) {
	tests := []struct{ sql, text, kind, slots string }{
		{"SELECT a.b, 'it''s', 1.5e-3, -2 FROM \"Tab\" a WHERE x=$1;", `select a . b , ? from "Tab" a where x = ?`, "read", "it's 1.5e-3 -2 x=$1"},
		{"SELECT a-1, $$te'xt$$, $f$x$f$, E'a\\'b'", "select a - ?", "read", `a=1 te'xt x a\'b`},
		{"SELECT * FROM t WHERE id IN (1, 2, 3) AND b = ANY($1)", "select * from t where id in ( ? ) and b = any ( ? )", "read", "id=1 2 3 b=$1"},
		{"INSERT INTO shop.items (a, b) VALUES ($1, now()), ($2, lower('X')) ON CONFLICT (a) DO UPDATE SET b = 3", "insert into shop . items ( a , b ) values ( ? , now ( ) ) , ( ? , lower ( ? ) ) on conflict ( a ) do update set b = ?", "insert items", "a=$1 a=$2 b=X b=3"},
		{"INSERT INTO t VALUES (1,2),(3,4)", "insert into t values ( ? )", "insert t", "1 2 3 4"},
		{"UPDATE ONLY t SET a = $1 WHERE id >= $2", "update only t set a = ? where id >= ?", "update t", "a=$1 id=$2"},
		{"DELETE FROM \"Users\" WHERE id=1", `delete from "Users" where id = ?`, "delete Users", "id=1"},
		{"WITH x AS (INSERT INTO log (m) VALUES ('a') RETURNING id) SELECT * FROM x", "with x as ( insert into log ( m ) values ( ? ) returning id ) select * from x", "insert log", "m=a"},
		{"SELECT * FROM jobs FOR UPDATE SKIP LOCKED", "select * from jobs for update skip locked", "read", ""},
		{"COPY t (a) FROM STDIN", "copy t ( a ) from stdin", "copy t", ""},
		{"COPY t TO STDOUT", "copy t to stdout", "read", ""},
		{"TRUNCATE TABLE a", "truncate table a", "truncate a", ""},
		{"CREATE TABLE a (b int)", "create table a ( b int )", "create a", ""},
		{"SELECT update, delete FROM settings", "select update , delete from settings", "read", ""},
		{"BEGIN", "begin", "ignored", ""},
		{"", "", "ignored", ""},
		{"SELECT ? 'x", "select ? ?", "read", "x"},
		{"SELECT $x, \"open /* never closed", `select $ x , open /* never closed`, "read", ""},
	}
	for _, tt := range tests {
		s := parseSQL(tt.sql)
		kind := map[class]string{read: "read", ignored: "ignored", write: strings.TrimSpace(s.verb + " " + s.table)}[s.class]
		var slots []string
		for _, sl := range s.slots {
			text := sl.literal
			if sl.param > 0 {
				text = fmt.Sprintf("$%d", sl.param)
			}
			if sl.name != "" {
				text = sl.name + "=" + text
			}
			slots = append(slots, text)
		}
		if s.text != tt.text || kind != tt.kind || strings.Join(slots, " ") != tt.slots {
			t.Errorf("%s\n got %s | %s | %s\nwant %s | %s | %s", tt.sql, s.text, kind, strings.Join(slots, " "), tt.text, tt.kind, tt.slots)
		}
	}
}

func FuzzParseSQL(f *testing.F) {
	for _, s := range []string{"SELECT 'a' FROM b WHERE c IN ($1,$2)", "INSERT INTO a (b) VALUES (1),(2) -- x", "$a$ /* \" E'\\'"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, sql string) {
		a, b := parseSQL(sql), parseSQL("\n "+sql)
		if a.text != b.text || len(a.slots) != len(b.slots) {
			t.Errorf("white space matters: %q and %q", a.text, b.text)
		}
	})
}
