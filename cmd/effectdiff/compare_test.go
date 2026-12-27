//go:build unix

package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

func newOrderProject(t *testing.T) (p testProject, source string) {
	t.Helper()
	p = newPostgresProject(t)
	order, err := os.ReadFile("../../examples/go-postgres/scenarios/order.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p.write("order.yaml", string(order))
	p.git("checkout", "-q", "main.go")
	data, err := os.ReadFile("../../examples/go-postgres/main.go")
	if err != nil {
		t.Fatal(err)
	}
	return p, string(data)
}

func (p testProject) compare() (r report, code int) {
	p.t.Helper()
	cmd, stderr := p.command()
	cmd.Args = []string{cmd.Args[0], "run", "--json", "order.yaml"}
	var out strings.Builder
	cmd.Stdout = &out
	_ = cmd.Run()
	p.nothingLeft()
	if err := json.Unmarshal([]byte(out.String()), &r); err != nil {
		p.t.Fatalf("%v\n%s", err, stderr)
	}
	return r, cmd.ProcessState.ExitCode()
}

func TestCompareVersions(t *testing.T) {
	const create = `"INSERT INTO items (order_id, sku) SELECT $1, unnest($2::text[])", id, items)`
	tests := []struct {
		name     string
		old, new string
		want     []finding.Kind // without info
	}{
		{"no change", "", "", nil},

		{"null field", "array_agg(i.sku ORDER BY i.id)", "NULL::text[]", []finding.Kind{finding.FieldNull}},
		{"other status", "http.StatusCreated", "http.StatusOK", []finding.Kind{finding.Status}},
		{"lost write", `"INSERT INTO audit (order_id) VALUES ($1)", id`, `"SELECT $1::int", id`, []finding.Kind{finding.WriteLost}},
		{"wrong record", `"INSERT INTO audit (order_id) VALUES ($1)", id`, `"INSERT INTO audit (order_id) VALUES ($1)", 1`, []finding.Kind{finding.Identity}},
		{"query per order", "func list(", queryPerOrder + "\nfunc old(", []finding.Kind{finding.Repeated}},
		{"rolled back", "return err\n	})\n	return id, err", "_ = err\n		return tx.Rollback(ctx)\n	})\n	return id, nil", []finding.Kind{finding.WriteLost, finding.WriteLost, finding.WriteLost, finding.QueryError, finding.ListLength}},

		{"harmless: sql is formatted", "GROUP BY o.id ORDER BY o.id", "group by o.id -- one per order\n		order  by o.id", nil},
		{"harmless: other join order", "FROM orders o JOIN items i", "FROM items i JOIN orders o", nil},
		{"harmless: one insert per item", "_, err := tx.Exec(ctx, " + create + "\n		return err", `for _, sku := range items {
			if _, err := tx.Exec(ctx, "INSERT INTO items (order_id, sku) VALUES ($1, $2)", id, sku); err != nil {
				return err
			}
		}
		return nil`, nil},
		{"harmless: ids are shifted", `if err := tx.QueryRow(ctx, "INSERT INTO orders`, `if _, err := tx.Exec(ctx, "SELECT nextval('orders_id_seq')"); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "INSERT INTO orders`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p, source := newOrderProject(t)
			if tt.old != "" {
				if strings.Count(source, tt.old) != 1 {
					t.Fatalf("%q is not in the example exactly once", tt.old)
				}
				p.write("main.go", strings.Replace(source, tt.old, tt.new, 1))
			}
			r, code := p.compare()
			var got []finding.Kind
			for _, f := range r.Findings {
				if f.Severity != finding.Info {
					got = append(got, f.Kind)
				}
			}
			want := exitOK
			if len(tt.want) > 0 {
				want = exitDifferent
			}
			if !slices.Equal(got, tt.want) || code != want || len(r.Unstable) > 0 {
				for _, f := range append(r.Findings, r.Unstable...) {
					t.Logf("%s request %d: %s", f.Severity, f.Step, f.Text())
				}
				t.Errorf("exit code %d, found %v, want %v", code, got, tt.want)
			}
		})
	}
}
