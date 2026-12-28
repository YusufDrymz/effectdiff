package compare

import (
	"slices"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

func columns(kv ...string) (out []observe.Column) {
	for i := 0; i < len(kv); i += 2 {
		out = append(out, observe.Column{Name: kv[i], Text: kv[i+1]})
	}
	return out
}

func inserted(table string, kv ...string) observe.RowChange {
	return observe.RowChange{Op: "insert", Table: table, New: columns(kv...), Key: []string{"id"}}
}

func updated(table string, old, now []observe.Column) observe.RowChange {
	return observe.RowChange{Op: "update", Table: table, Old: old, New: now, Key: []string{"id"}}
}

func storing(rows ...observe.RowChange) []answer {
	return []answer{{status: 200, body: "{}", rows: append([]observe.RowChange{}, rows...)}}
}

func withSQL(a []answer, queries ...pgwire.Query) []answer {
	a[0].queries = queries
	return a
}

func TestRows(t *testing.T) {
	order := inserted("orders", "id", "7", "total", "10")
	stock := func(was, is string) observe.RowChange {
		return updated("products", columns("id", "1", "name", "tea", "stock", was), columns("id", "1", "name", "tea", "stock", is))
	}
	single := q("INSERT INTO items (sku) VALUES ($1)", "INSERT 0 1", "a")
	bulk := q("INSERT INTO items (sku) SELECT unnest($1)", "INSERT 0 1", "a")
	check(t, []comparisonTest{
		{"same", storing(order), nil, storing(order), nil},
		{"generated key", storing(order), nil, storing(inserted("orders", "id", "8", "total", "10")), nil},
		{"value", storing(order), nil, storing(inserted("orders", "id", "7", "total", "11")), []string{"write_value: orders.total gets another value: 10 → 11"}},
		{"value computed by the database", storing(stock("9", "7")), nil, storing(stock("9", "8")), []string{"write_value: products.stock gets another value: 7 → 8"}},
		{"value that was wrong before", storing(stock("9", "7")), nil, storing(updated("products", columns("id", "1", "name", "coffee", "stock", "9"), columns("id", "1", "name", "coffee", "stock", "7"))), nil},
		{"trigger is gone", storing(order, inserted("audit", "id", "1")), nil, storing(order), []string{"write_lost: audit is not written any more: insert audit"}},
		{"trigger is new", storing(order), nil, storing(order, inserted("audit", "id", "1")), []string{"write_new: audit is written now: insert audit"}},
		{"more rows", storing(stock("9", "7")), nil, storing(stock("9", "7"), stock("5", "3")), []string{"write_rows: update products affects 2 rows, was 1"}},
		{
			"delete became update", storing(observe.RowChange{Op: "delete", Table: "orders", Old: columns("id", "7"), Key: []string{"id"}}), nil,
			storing(updated("orders", columns("id", "7", "hidden", "f"), columns("id", "7", "hidden", "t"))),
			[]string{"write_changed: orders is written differently: delete orders → update orders"},
		},
		{"varies in base", storing(inserted("a", "id", "1", "x", "p")), storing(inserted("a", "id", "1", "x", "q")), storing(inserted("a", "id", "1", "x", "r")), nil},
		{
			"other statement, same rows", withSQL(storing(inserted("items", "id", "1", "sku", "a")), single), nil, withSQL(storing(inserted("items", "id", "1", "sku", "a")), bulk),
			[]string{"queries: statements changed: insert into items ( sku ) values ( ? ) → insert into items ( sku ) select unnest ( ? )"},
		},
		{
			"a table without row changes", withSQL(storing(), q("INSERT INTO cache (k) VALUES ($1)", "INSERT 0 1", "a")), nil, storing(),
			[]string{"write_lost: cache is not written any more: insert into cache ( k ) values ( ? )"},
		},
	})
}

func TestRowsReferToTheRightRecord(t *testing.T) {
	run := func(after time.Duration, id, ref string) Run {
		r := play(after, storing(inserted("orders", "id", id), observe.RowChange{Op: "insert", Table: "audit", New: columns("order_id", ref)})...)
		return r
	}
	if got := Compare(run(0, "7", "7"), run(0, "7", "7"), run(0, "9", "9")); len(got) != 0 {
		t.Errorf("a shifted id is a difference: %+v", got)
	}
	if got := Compare(run(0, "7", "7"), run(0, "7", "7"), run(0, "9", "1")); len(got) != 1 || got[0].Subject != "audit.order_id" {
		t.Errorf("got %+v", got)
	}
}

func TestStepsShowStoredRows(t *testing.T) {
	insert := q("INSERT INTO orders (total) VALUES ($1)", "INSERT 0 1", 10)
	order, audit := inserted("orders", "id", "7", "total", "10"), inserted("audit", "id", "1")
	base := []Run{play(0, withSQL(storing(order, audit), insert)...), play(0, withSQL(storing(order, audit), insert)...)}
	head := []Run{play(0, withSQL(storing(order), insert)...)}
	found, _ := Decide(base, head)
	rows := Steps(base, head, found)[0].Rows
	if len(rows) != 2 || rows[0].Kind != RowSame || rows[1].Kind != RowBase || !rows[1].Stored || rows[1].Base != "insert audit" {
		t.Errorf("got %+v", rows)
	}
}

func TestLateRowsBelongToTheirRequest(t *testing.T) {
	audit := inserted("audit", "id", "1")
	run := func(first, second []observe.RowChange) Run {
		r := play(0, answer{status: 200, body: "{}", rows: first}, answer{status: 200, body: "{}", rows: second})
		for _, s := range r.Results[0].Steps {
			for i := range s.Events {
				s.Events[i].Late = true
			}
		}
		return r
	}
	usual, slow := run([]observe.RowChange{audit}, []observe.RowChange{}), run([]observe.RowChange{}, []observe.RowChange{audit})
	if got, _ := Decide([]Run{usual, usual}, []Run{slow}); len(got) != 0 {
		t.Errorf("a slow write is a difference: %+v", got)
	}
}

func TestReferencesAreNotGenerated(t *testing.T) {
	// An ORM returns the whole row, the reference included.
	run := func(id, ref string) Run {
		return play(0, withSQL(storing(inserted("orders", "id", id), inserted("audit", "id", "1", "order_id", ref)),
			returning(q("INSERT INTO orders (total) VALUES ($1) RETURNING id", "INSERT 0 1", 5), id),
			returning(q("INSERT INTO audit (order_id) VALUES ($1) RETURNING id, order_id", "INSERT 0 1", ref), "1", ref))...)
	}
	if got := Compare(run("4", "4"), run("4", "4"), run("6", "6")); len(got) != 0 {
		t.Errorf("a shifted id is a difference: %+v", got)
	}
	if got := Compare(run("4", "4"), run("4", "4"), run("4", "3")); len(got) != 1 || got[0].Subject != "audit.order_id" {
		t.Errorf("got %+v", got)
	}
}

func TestKeysLikeOtherNumbers(t *testing.T) {
	// The quantity 2 has nothing to do with the key 2.
	run := func(key string) Run {
		return play(0, withSQL(storing(inserted("items", "id", key, "qty", "2")), q("INSERT INTO items (qty) VALUES ($1)", "INSERT 0 1", 2))...)
	}
	if got := Compare(run("2"), run("2"), run("1")); len(got) != 0 {
		t.Errorf("a generated key is a difference: %+v", got)
	}
}

func TestNewColumns(t *testing.T) {
	old, now := inserted("orders", "id", "1", "total", "5"), inserted("orders", "id", "1", "total", "5", "sent_at", "")
	now.New[2].Null = true
	flag := updated("orders", columns("id", "1", "paid", "f"), columns("id", "1", "paid", "t"))
	check(t, []comparisonTest{
		{"insert", storing(old), nil, storing(now), []string{"column_new: orders.sent_at is a new column: NULL"}},
		{"update", storing(updated("orders", columns("id", "1"), columns("id", "1"))), nil, storing(flag), []string{"column_new: orders.paid is a new column: t"}},
		{"column is not written any more", storing(now), nil, storing(old), []string{"write_value: orders.sent_at gets another value: NULL → no such column"}},
	})
}

// A service that writes what it collected every few seconds does so during
// another request in every run.
func TestPeriodicWrites(t *testing.T) {
	flush := q("INSERT INTO stats (n) VALUES ($1)", "INSERT 0 1", 1)
	run := func(at, steps int, late bool) Run {
		answers := make([]answer, steps)
		for i := range answers {
			answers[i] = answer{status: 200, body: "{}", rows: []observe.RowChange{}}
			if i == at {
				answers[i].queries, answers[i].rows = []pgwire.Query{flush}, []observe.RowChange{inserted("stats", "id", "1", "n", "1")}
			}
		}
		r := play(0, answers...)
		for _, s := range r.Results[0].Steps {
			for i := range s.Events {
				s.Events[i].Late = late
			}
		}
		return r
	}
	find := func(base, head Run) int {
		found, _ := Decide([]Run{base, base}, []Run{head})
		return len(slices.DeleteFunc(found, func(f finding.Finding) bool { return f.Severity == finding.Info }))
	}
	if n := find(run(1, 5, true), run(4, 5, true)); n != 0 {
		t.Errorf("a write at another moment gives %d findings", n)
	}
	if n := find(run(1, 5, true), run(-1, 5, true)); n == 0 {
		t.Error("a write that is gone from the whole run is not found")
	}
	if n := find(run(1, 5, false), run(4, 5, false)); n == 0 {
		t.Error("a write of the request itself that moved is not found")
	}
}
