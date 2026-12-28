//go:build unix

package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

func TestCompareMySQL(t *testing.T) {
	if os.Getenv(dockerEnv) == "" {
		t.Skipf("set %s=1 to run tests that need Docker", dockerEnv)
	}
	read := func(name string) string {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	const dir = "../../examples/go-mysql/"
	source, config := read(dir+"main.go"), read(dir+"effectdiff.yaml")
	mariadb := strings.NewReplacer("mysql.main", "mariadb.main", "version: 8.4", "version: 11").Replace(config)

	tests := []struct {
		name, config string
		old, new     string
		want         []finding.Kind // without info
	}{
		{"no change", config, "", "", nil},
		{"no change on mariadb", mariadb, "", "", nil},
		{"another value on mariadb", mariadb, "id, sku); err", `id, "x"+sku); err`, []finding.Kind{finding.WriteValue, finding.Value}},
		{"lost write", config, `"INSERT INTO audit (order_id) VALUES (?)"`, `"SELECT ?"`, []finding.Kind{finding.WriteLost}},
		{"wrong record", config, `audit (order_id) VALUES (?)", id`, `audit (order_id) VALUES (?)", 1`, []finding.Kind{finding.Identity}},
		{"rolled back", config, "return id, tx.Commit()", "return id, tx.Rollback()", []finding.Kind{
			finding.WriteLost, finding.WriteLost, finding.WriteLost, finding.Status, finding.WriteRows,
		}},
		{"ids are shifted, one statement fails", config, `	res, err := tx.ExecContext(ctx, "INSERT INTO orders`, `	if _, err := db.ExecContext(ctx, "INSERT INTO orders (id, customer) VALUES (NULL, NULL)"); err == nil {
		return 0, errors.New("customer cannot be NULL")
	}
	res, err := tx.ExecContext(ctx, "INSERT INTO orders`, []finding.Kind{finding.QueryError}},
		{"harmless: sql is formatted", config, "SELECT id, customer, created_at FROM orders", "select id,customer,  created_at /* all */ from `orders`", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := testProject{t, t.TempDir(), t.TempDir()}
			for name, content := range map[string]string{
				"main.go": source, "effectdiff.yaml": tt.config, "schema.sql": read(dir + "schema.sql"),
				"order.yaml": read(dir + "scenarios/order.yaml"), "go.mod": read("../../go.mod"), "go.sum": read("../../go.sum"),
			} {
				p.write(name, content)
			}
			p.git("init", "-q", "-b", "main")
			p.commit()
			if tt.old != "" {
				if strings.Count(source, tt.old) != 1 {
					t.Fatalf("%q is not in the example exactly once", tt.old)
				}
				p.write("main.go", strings.Replace(source, tt.old, tt.new, 1))
			}
			r, _ := p.compare()
			var got []finding.Kind
			for _, f := range r.Findings {
				if f.Severity != finding.Info {
					got = append(got, f.Kind)
				}
			}
			slices.Sort(got)
			want := slices.Sorted(slices.Values(tt.want))
			if !slices.Equal(got, want) || len(r.Unstable) > 0 || len(r.Warnings) > 0 {
				for _, f := range append(r.Findings, r.Unstable...) {
					t.Logf("%s request %d: %s", f.Severity, f.Step, f.Text())
				}
				t.Errorf("found %v, want %v, warnings %q", got, want, r.Warnings)
			}
		})
	}
}
