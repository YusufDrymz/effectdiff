package compare

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/observe"
)

func rowText(r *observe.RowChange) string { return r.Op + " " + r.Table }

func loadRow(r *observe.RowChange) *query {
	q := &query{shape: &shape{class: write, verb: r.Op, table: r.Table, text: rowText(r)}, row: r, rows: 1}
	for _, c := range written(r) {
		q.values = append(q.values, value{name: c.Name, text: c.Text, null: c.Null})
	}
	return q
}

// written returns the columns that say what happened to the row: all of a new
// one, the key and what is different of an old one. A wrong value that was
// written earlier must not show up again with every update of the row.
func written(r *observe.RowChange) (out []observe.Column) {
	old := map[string]observe.Column{}
	for _, c := range r.Old {
		old[c.Name] = c
	}
	row := r.New
	if r.Op == "delete" {
		row = r.Old
	}
	for _, c := range row {
		before, known := old[c.Name]
		same := c.Unchanged || known && before.Null == c.Null && before.Text == c.Text
		if isKey := slices.Contains(r.Key, c.Name); r.Op == "insert" || isKey || r.Op == "update" && !same {
			out = append(out, c)
		}
	}
	return out
}

// generatedKeys learns the keys the database made up, those that the INSERT
// into the table did not carry.
func generatedKeys(ids identities, p *pair) {
	statements, _, _ := match(p, p.a.writes, p.b.writes)
	pairs, _, _ := match(p, p.a.stored, p.b.stored)
	for _, m := range pairs {
		x, y := m[0].row, m[1].row
		if x.Op != "insert" || len(x.Key) != 1 {
			continue // several columns together usually refer to other tables
		}
		key := func(r *observe.RowChange) string {
			i := slices.IndexFunc(r.New, func(c observe.Column) bool { return c.Name == x.Key[0] })
			if i < 0 {
				return ""
			}
			return r.New[i].Text
		}
		a, b := key(x), key(y)
		fromService := slices.ContainsFunc(statements, func(s [2]*query) bool {
			return s[0].table == m[0].table && carries(s, a, b)
		})
		if a != "" && b != "" && !fromService {
			ids.add(a, b)
		}
	}
}

// compareRows compares what was really written. The statements then only matter
// for tables that the database does not report, such as unlogged ones.
func compareRows(base, again, head *step, learn, judge *pair, out *collector) {
	// What varies between two runs of base, by operation and column.
	random := map[[2]string]bool{}
	pairs, _, _ := match(learn, base.stored, again.stored)
	for _, m := range pairs {
		other := byName(m[1].values)
		for _, v := range m[0].values {
			if w, ok := other[v.name]; !ok || !learn.sameValue(v, w) {
				random[[2]string{m[0].text, v.name}] = true
			}
		}
	}

	pairs, lost, added := match(judge, base.stored, head.stored)
	for _, m := range pairs {
		b, h := byName(m[0].values), byName(m[1].values)
		all := maps.Clone(b)
		maps.Copy(all, h)
		for _, name := range slices.Sorted(maps.Keys(all)) {
			x, inBase := b[name]
			y, inHead := h[name]
			if random[[2]string{m[0].text, name}] || inBase && inHead && judge.sameValue(x, y) {
				continue
			}
			subject := m[0].table + "." + name
			switch {
			case !inBase && !hasColumn(m[0].row, name):
				out.add(finding.ColumnNew, subject, "", y.String(), true)
			case !inBase:
				out.add(finding.WriteValue, subject, "unchanged", y.String(), false)
			case !inHead && !hasColumn(m[1].row, name):
				out.add(finding.WriteValue, subject, x.String(), "no such column", false)
			case !inHead:
				out.add(finding.WriteValue, subject, x.String(), "unchanged", false)
			case !x.null && refersToRecord(name, x.text):
				out.add(finding.Identity, subject, x.String(), y.String(), true)
			default:
				out.add(finding.WriteValue, subject, x.String(), y.String(), false)
			}
		}
	}

	lost, added = settled(lost, added, base.stored, again.stored, head.stored)
	compareRowCounts(base, head, lost, added, out)

	// The statements. What they did to these tables is known by now.
	known := map[string]bool{}
	for _, q := range slices.Concat(base.stored, again.stored, head.stored) {
		known[q.table] = true
	}
	unknown := func(st *step) *step {
		c := *st
		c.writes = slices.DeleteFunc(slices.Clone(st.writes), func(q *query) bool {
			return known[q.table] || q.verb == "call" || q.verb == "do"
		})
		return &c
	}
	compareWrites(unknown(base), unknown(again), unknown(head), learn, judge, out)

	_, lost, added = match(judge, base.writes, head.writes)
	lost, added = settled(lost, added, base.writes, again.writes, head.writes)
	isKnown := func(q *query) bool { return known[q.table] }
	lost, added = slices.Collect(filter(lost, isKnown)), slices.Collect(filter(added, isKnown))
	repeated(base.writes, again.writes, slices.Clone(lost), slices.Clone(added), out)
	statements := map[string][2][]*query{}
	for i, list := range [][]*query{lost, added} {
		for _, q := range list {
			both := statements[q.table]
			both[i] = append(both[i], q)
			statements[q.table] = both
		}
	}
	for _, table := range slices.Sorted(maps.Keys(statements)) {
		out.add(finding.Queries, table, texts(statements[table][0]), texts(statements[table][1]), false)
	}
}

// hasColumn reports whether the table has the column in this version.
func hasColumn(r *observe.RowChange, name string) bool {
	is := func(c observe.Column) bool { return c.Name == name }
	return slices.ContainsFunc(r.New, is) || slices.ContainsFunc(r.Old, is)
}

func byName(values []value) map[string]value {
	out := make(map[string]value, len(values))
	for _, v := range values {
		out[v.name] = v
	}
	return out
}

func filter(all []*query, ok func(*query) bool) func(yield func(*query) bool) {
	return func(yield func(*query) bool) {
		for _, q := range all {
			if ok(q) && !yield(q) {
				return
			}
		}
	}
}

// compareRowCounts reports tables that get other or more or fewer changes.
func compareRowCounts(base, head *step, lost, added []*query, out *collector) {
	was, is := map[string][]*query{}, map[string][]*query{}
	tables := map[string]bool{}
	for _, q := range slices.Concat(lost, added) {
		tables[q.table] = true
	}
	for _, q := range base.stored {
		was[q.table] = append(was[q.table], q)
	}
	for _, q := range head.stored {
		is[q.table] = append(is[q.table], q)
	}
	for _, table := range slices.Sorted(maps.Keys(tables)) {
		b, h := counts(was[table]), counts(is[table])
		switch {
		case len(h) == 0:
			out.add(finding.WriteLost, table, texts(was[table]), "", false)
		case len(b) == 0:
			out.add(finding.WriteNew, table, "", texts(is[table]), false)
		case !maps.EqualFunc(b, h, func(int, int) bool { return true }):
			out.add(finding.WriteChanged, table, texts(was[table]), texts(is[table]), false)
		default:
			for _, op := range slices.Sorted(maps.Keys(b)) {
				if b[op] != h[op] {
					out.add(finding.WriteRows, op, strconv.Itoa(b[op]), strconv.Itoa(h[op]), false)
				}
			}
		}
	}
}

// storedRows shows the changes of rows that are in no statement of the step.
func storedRows(found []finding.Finding, shown []Row) (out []Row) {
	for _, f := range found {
		if slices.ContainsFunc(shown, func(r Row) bool { return slices.Contains(r.Findings, f.Fingerprint) }) {
			continue
		}
		r := Row{Stored: true, Base: f.Base, Head: f.Head, BaseCount: 1, HeadCount: 1, Findings: []string{f.Fingerprint}}
		switch f.Kind {
		case finding.WriteLost:
			r.Kind, r.HeadCount = RowBase, 0
		case finding.WriteNew:
			r.Kind, r.BaseCount = RowHead, 0
		case finding.WriteChanged:
			r.Kind = RowChanged
		case finding.WriteRows:
			r.Kind, r.Base, r.Head = RowCount, f.Subject, f.Subject
			r.BaseCount, _ = strconv.Atoi(f.Base)
			r.HeadCount, _ = strconv.Atoi(f.Head)
		case finding.WriteValue:
			r.Kind, r.Base, r.Head = RowValues, f.Subject, f.Subject
		case finding.Identity:
			if strings.HasPrefix(f.Subject, "$") || strings.Contains(f.Subject, " ") {
				continue // in the response or in a call
			}
			r.Kind, r.Base, r.Head = RowValues, f.Subject, f.Subject
		default:
			continue
		}
		out = append(out, r)
	}
	return out
}
