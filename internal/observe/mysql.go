package observe

import (
	"fmt"
	"strings"
	"sync"

	"github.com/YusufDrymz/effectdiff/internal/observe/mysqlwire"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

// MySQL turns what a MySQL proxy sees into the form the comparison works with.
type MySQL struct {
	mu    sync.Mutex
	conns map[int]*openTx
}

type openTx struct {
	tx    int
	ended bool // by a statement that says so
}

// Convert returns q, preceded by the end of a transaction that no statement
// shows: MySQL commits when a table is created or another transaction begins.
func (m *MySQL) Convert(q mysqlwire.Query) (out []pgwire.Query) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conns == nil {
		m.conns = map[int]*openTx{}
	}
	open := m.conns[q.Conn]
	if open != nil && open.tx != q.Tx && !open.ended {
		out = append(out, pgwire.Query{Conn: q.Conn, Tx: open.tx, SQL: "COMMIT", Tags: []string{"COMMIT"}, Start: q.Start})
	}
	switch {
	case q.Tx == 0:
		delete(m.conns, q.Conn)
	case open == nil || open.tx != q.Tx:
		m.conns[q.Conn] = &openTx{tx: q.Tx}
	}

	p := pgwire.Query{
		Conn: q.Conn, Tx: q.Tx, SQL: q.SQL, Rows: q.Rows, Code: q.Code, Message: q.Message,
		Aborted: q.Aborted, Truncated: q.Truncated, Dropped: q.Dropped, Start: q.Start, Duration: q.Duration,
	}
	for _, v := range q.Params {
		p.Params = append(p.Params, pgwire.Param{Null: v.Null, Value: []byte(v.Text)})
	}
	if q.InsertID != 0 {
		p.Returned = []pgwire.Param{{Value: fmt.Append(nil, q.InsertID)}}
	}
	words := strings.Fields(strings.ToUpper(strings.TrimRight(q.SQL, "; \n")))
	if q.Code == "" && !q.Aborted {
		p.Tags = []string{fmt.Sprintf("OK %d", q.Rows)}
		// ROLLBACK TO a savepoint does not end anything.
		if len(words) > 0 && (words[0] == "COMMIT" || words[0] == "ROLLBACK" && (len(words) == 1 || words[len(words)-1] == "WORK")) {
			p.Tags = []string{words[0]}
			if now := m.conns[q.Conn]; now != nil {
				now.ended = true
			}
		}
	}
	return append(out, p)
}
