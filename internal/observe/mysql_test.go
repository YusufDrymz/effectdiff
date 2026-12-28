package observe

import (
	"slices"
	"strings"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/observe/mysqlwire"
)

func TestMySQLTransactions(t *testing.T) {
	tests := []struct {
		name string
		in   []mysqlwire.Query
		want string // the tags
	}{
		{"commit", []mysqlwire.Query{{Tx: 1, SQL: "INSERT", Rows: 1}, {Tx: 1, SQL: "commit"}, {SQL: "SELECT 1", Rows: 1}}, "OK 1,COMMIT,OK 1"},
		{"rollback", []mysqlwire.Query{{Tx: 1, SQL: "INSERT", Rows: 1}, {Tx: 1, SQL: "ROLLBACK;"}, {SQL: "SELECT 1", Rows: 1}}, "OK 1,ROLLBACK,OK 1"},
		{"savepoint", []mysqlwire.Query{{Tx: 1, SQL: "ROLLBACK TO a"}, {Tx: 1, SQL: "COMMIT"}}, "OK 0,COMMIT"},
		{"implicit", []mysqlwire.Query{{Tx: 1, SQL: "INSERT", Rows: 1}, {Tx: 1, SQL: "CREATE TABLE a (b int)"}, {SQL: "SELECT 1", Rows: 1}}, "OK 1,OK 0,COMMIT,OK 1"},
		{"another begin", []mysqlwire.Query{{Tx: 1, SQL: "INSERT", Rows: 1}, {Tx: 2, SQL: "INSERT", Rows: 1}}, "OK 1,COMMIT,OK 1"},
		{"connections", []mysqlwire.Query{{Conn: 1, Tx: 1, SQL: "INSERT", Rows: 1}, {Conn: 2, SQL: "SELECT 1", Rows: 1}}, "OK 1,OK 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var m MySQL
			var got []string
			for _, q := range tt.in {
				for _, p := range m.Convert(q) {
					got = append(got, p.Tags...)
				}
			}
			if !slices.Equal(got, strings.Split(tt.want, ",")) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
