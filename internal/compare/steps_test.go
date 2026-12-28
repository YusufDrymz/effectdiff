package compare

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

func TestSteps(t *testing.T) {
	const byID = "SELECT name FROM products WHERE id = $1"
	list := q("SELECT id FROM orders", "SELECT 3")
	product := func(id int) pgwire.Query { return q(byID, "SELECT 1", id) }
	tests := []struct {
		name       string
		base, head []pgwire.Query
		want       []string // kind, times in base, times in head
	}{
		{"equal", []pgwire.Query{list, product(1)}, []pgwire.Query{list, product(1)}, []string{"same 1 1", "same 1 1"}},
		{"equal ones in a row are one", []pgwire.Query{product(1), product(2)}, []pgwire.Query{product(1), product(2)}, []string{"same 2 2"}},
		{"another order", []pgwire.Query{list, product(1)}, []pgwire.Query{product(1), list}, []string{"same 1 1", "same 1 1"}},
		{"only head repeats", []pgwire.Query{list}, []pgwire.Query{list, product(1), product(2), product(3)}, []string{"same 1 1", "head 0 3"}},
		{"head repeats more", []pgwire.Query{list, product(1)}, []pgwire.Query{product(1), list, product(2), product(3), product(4)}, []string{"count 1 4", "same 1 1"}},
		{
			"a statement took the place of another",
			[]pgwire.Query{q("DELETE FROM orders WHERE id = $1", "DELETE 1", 1), list},
			[]pgwire.Query{q("UPDATE orders SET hidden = true WHERE id = $1", "UPDATE 1", 1), list},
			[]string{"changed 1 1", "same 1 1"},
		},
		{
			"a write is gone",
			[]pgwire.Query{list, q("INSERT INTO audit (what) VALUES ($1)", "INSERT 0 1", "x"), product(1)}, []pgwire.Query{list, product(1)},
			[]string{"same 1 1", "base 1 0", "same 1 1"},
		},
		{
			"another value",
			[]pgwire.Query{q("INSERT INTO audit (what) VALUES ($1)", "INSERT 0 1", "x")}, []pgwire.Query{q("INSERT INTO audit (what) VALUES ($1)", "INSERT 0 1", "y")},
			[]string{"values 1 1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := []Run{play(0, ok("{}", tt.base...)), play(0, ok("{}", tt.base...))}
			head := []Run{play(0, ok("{}", tt.head...))}
			found, _ := Decide(base, head)
			steps := Steps(base, head, found)
			if len(steps) != 1 || steps[0].Base != "200" || steps[0].Head != "200" {
				t.Fatalf("got %+v", steps)
			}
			var got []string
			for _, r := range steps[0].Rows {
				got = append(got, fmt.Sprintf("%s %d %d", r.Kind, r.BaseCount, r.HeadCount))
				if (r.Kind == RowSame) != (len(r.Findings) == 0) {
					t.Errorf("%s row has findings %v", r.Kind, r.Findings)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStepsWithoutFindings(t *testing.T) {
	once := play(0, ok("{}", q("SELECT 1 FROM a", "SELECT 1")))
	twice := play(0, ok("{}", q("SELECT 1 FROM a", "SELECT 1"), q("SELECT 1 FROM a", "SELECT 1")))
	if rows := Steps([]Run{once, twice}, []Run{twice}, nil)[0].Rows; rows[0].Kind != RowVaries {
		t.Errorf("noise is shown as %s", rows[0].Kind)
	}
}

func TestStepsOutcome(t *testing.T) {
	insert := inTx(1, q("INSERT INTO a (b) VALUES ($1)", "INSERT 0 1", 1))
	base := []Run{play(0, ok("{}", insert, inTx(1, q("COMMIT", "COMMIT")))), play(0, ok("{}", insert, inTx(1, q("COMMIT", "COMMIT"))))}
	head := []Run{play(0, ok("{}", insert, inTx(1, q("ROLLBACK", "ROLLBACK"))))}
	found, _ := Decide(base, head)
	rows := Steps(base, head, found)[0].Rows
	if len(rows) != 1 || rows[0].Kind != RowChanged || rows[0].BaseNote != "" || rows[0].HeadNote != "rolled back" {
		t.Errorf("got %+v", rows)
	}
	if found[0].Kind != finding.WriteLost || !slices.Equal(rows[0].Findings, []string{found[0].Fingerprint}) {
		t.Errorf("the row is not linked to %+v", found)
	}
}

func TestStepsWhenHeadStops(t *testing.T) {
	base := []Run{play(0, ok("{}"), ok("{}")), play(0, ok("{}"), ok("{}"))}
	steps := Steps(base, []Run{play(0, ok("{}"))}, nil)
	if len(steps) != 2 || steps[1].Base != "200" || steps[1].Head != "" {
		t.Errorf("got %+v", steps)
	}
}

func TestDisplay(t *testing.T) {
	tests := []struct{ in, want string }{
		{"SELECT a,\n\t b -- why\nFROM \"T\"  WHERE id = $1;", `SELECT a, b FROM "T" WHERE id = $1`},
		{"SELECT 1 WHERE name = 'ada' AND n = 4.5", "SELECT ? WHERE name = ? AND n = ?"},
		{"INSERT INTO a (\n  b\n) VALUES ($1::text)", "INSERT INTO a (b) VALUES ($1::text)"},
		{"SELECT 1 WHERE id IN (" + strings.Repeat("$1, ", 40) + "$41)", "SELECT ? WHERE id IN ($1, …, $41)"},
		{"INSERT INTO a (b, c) VALUES " + strings.Repeat("($1, $2), ", 40) + "($3, $4)", "INSERT INTO a (b, c) VALUES ($1, $2), …"},
		{"SELECT 'open", "SELECT ?"},
	}
	for _, tt := range tests {
		if got := display(postgres, tt.in); got != tt.want {
			t.Errorf("got  %s\nwant %s", got, tt.want)
		}
	}
}
