package compare

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

// match pairs statements of the same shape. Those with equal values go first,
// so a missing one does not shift all that follow.
func match(p *pair, a, b []*query) (pairs [][2]*query, restA, restB []*query) {
	open := map[string][]*query{}
	for _, q := range b {
		open[q.text] = append(open[q.text], q)
	}
	take := func(q *query, ok func(*query) bool) *query {
		i := slices.IndexFunc(open[q.text], ok)
		if i < 0 {
			return nil
		}
		found := open[q.text][i]
		open[q.text] = slices.Delete(slices.Clone(open[q.text]), i, i+1)
		return found
	}
	partner := map[*query]*query{}
	for _, q := range a {
		if other := take(q, func(o *query) bool { return slices.EqualFunc(q.values, o.values, p.sameValue) }); other != nil {
			partner[q] = other
		}
	}
	for _, q := range a {
		if partner[q] == nil {
			if other := take(q, func(*query) bool { return true }); other != nil {
				partner[q] = other
			}
		}
		if partner[q] == nil {
			restA = append(restA, q)
		} else {
			pairs = append(pairs, [2]*query{q, partner[q]})
		}
	}
	for _, q := range b {
		if slices.Contains(open[q.text], q) {
			restB = append(restB, q)
		}
	}
	return pairs, restA, restB
}

// place names the value at i of a write.
func (q *query) place(i int) string {
	if name := q.values[i].name; name != "" {
		return q.table + "." + name
	}
	return fmt.Sprintf("%s value %d", q.table, i+1)
}

func counts(all []*query) map[string]int {
	out := map[string]int{}
	for _, q := range all {
		out[q.text]++
	}
	return out
}

func compareQueries(base, again, head *step, learn, judge *pair, out *collector) {
	if base.rows && again.rows && head.rows {
		compareRows(base, again, head, learn, judge, out)
	} else {
		compareWrites(base, again, head, learn, judge, out)
	}

	pairs, lost, added := match(judge, base.reads, head.reads)
	lost, added = settled(lost, added, base.reads, again.reads, head.reads)
	changed := slices.ContainsFunc(pairs, func(m [2]*query) bool { return !slices.EqualFunc(m[0].values, m[1].values, judge.sameValue) }) &&
		!valuesVary(learn, base.reads, again.reads)
	added = repeated(base.reads, again.reads, lost, added, out)
	if len(lost) > 0 || len(added) > 0 {
		out.add(finding.Queries, "", texts(lost), texts(added), false)
	} else if changed {
		out.add(finding.Queries, "", "", "other parameters", true)
	}

	failures := func(all []*query) map[string]*query {
		m := map[string]*query{}
		for _, q := range all {
			m[q.code+" "+q.text] = q
		}
		return m
	}
	before, second, now := failures(base.failed), failures(again.failed), failures(head.failed)
	for _, key := range slices.Sorted(maps.Keys(now)) {
		if before[key] == nil && second[key] == nil {
			q := now[key]
			out.add(finding.QueryError, q.text, "", q.code+" "+q.message, true)
		}
	}
}

func valuesVary(p *pair, a, b []*query) bool {
	pairs, _, _ := match(p, a, b)
	return slices.ContainsFunc(pairs, func(m [2]*query) bool { return !slices.EqualFunc(m[0].values, m[1].values, p.sameValue) })
}

// settled drops statements whose number varies between two runs of base anyway.
func settled(lost, added, base, again, head []*query) (l, a []*query) {
	b, s, h := counts(base), counts(again), counts(head)
	varies := func(q *query) bool {
		low, high := min(b[q.text], s[q.text]), max(b[q.text], s[q.text])
		return low != high && h[q.text] >= low && h[q.text] <= high
	}
	return slices.DeleteFunc(lost, varies), slices.DeleteFunc(added, varies)
}

// repeated reports statements that now run once per row and returns the others.
func repeated(base, again, lost, added []*query, out *collector) []*query {
	const enough, more = 3, 2
	before, second, gone, extra := counts(base), counts(again), counts(lost), counts(added)
	reported, done := map[string]bool{}, map[string]bool{}
	for _, q := range added {
		if done[q.text] {
			continue
		}
		done[q.text] = true
		was := max(before[q.text], second[q.text])
		now := was + extra[q.text]
		if now < enough || extra[q.text] < more {
			continue
		}
		if was == 0 && replaces(gone, now) {
			continue // it ran as often before, only with another text
		}
		reported[q.text] = true
		out.add(finding.Repeated, q.text, strconv.Itoa(was), strconv.Itoa(now), false)
	}
	return slices.DeleteFunc(added, func(q *query) bool { return reported[q.text] })
}

func replaces(gone map[string]int, n int) bool {
	for text, count := range gone {
		if count >= n-1 {
			delete(gone, text)
			return true
		}
	}
	return false
}

func texts(all []*query) string {
	var out []string
	for _, q := range all {
		if !slices.Contains(out, q.text) {
			out = append(out, q.text)
		}
	}
	if len(out) == 0 {
		return "nothing"
	}
	return strings.Join(out, "; ")
}

func compareWrites(base, again, head *step, learn, judge *pair, out *collector) {
	// What varies between two runs of base, by statement and position.
	type place struct {
		text string
		i    int
	}
	random, rows := map[place]bool{}, map[string]bool{}
	pairs, _, _ := match(learn, base.writes, again.writes)
	for _, m := range pairs {
		for i := range min(len(m[0].values), len(m[1].values)) {
			if !learn.sameValue(m[0].values[i], m[1].values[i]) {
				random[place{m[0].text, i}] = true
			}
		}
		if len(m[0].values) != len(m[1].values) || m[0].rows != m[1].rows {
			rows[m[0].text] = true
		}
	}

	pairs, lost, added := match(judge, base.writes, head.writes)
	for _, m := range pairs {
		b, h := m[0], m[1]
		if !rows[b.text] && len(b.values) != len(h.values) {
			out.add(finding.WriteValue, b.table, fmt.Sprintf("%d values", len(b.values)), fmt.Sprintf("%d values", len(h.values)), false)
			continue
		}
		for i := range min(len(b.values), len(h.values)) {
			x, y := b.values[i], h.values[i]
			if judge.sameValue(x, y) || random[place{b.text, i}] {
				continue
			}
			subject := b.place(i)
			if !x.null && refersToRecord(x.name, x.text) && (judge.ids.knows(x.text) || x.name != "") {
				out.add(finding.Identity, subject, x.String(), y.String(), true)
			} else {
				out.add(finding.WriteValue, subject, x.String(), y.String(), false)
			}
		}
		if !rows[b.text] && b.rows != h.rows {
			out.add(finding.WriteRows, b.verb+" "+b.table, strconv.Itoa(b.rows), strconv.Itoa(h.rows), false)
		}
	}

	lost, added = settled(lost, added, base.writes, again.writes, head.writes)
	repeated(base.writes, again.writes, slices.Clone(lost), slices.Clone(added), out)
	compareTables(judge, lost, added, out)
}

// compareTables looks at writes that have no counterpart with the same shape.
func compareTables(p *pair, lost, added []*query, out *collector) {
	byTable := func(all []*query) map[string][]*query {
		m := map[string][]*query{}
		for _, q := range all {
			// Statements that hit no row, or no key, have no effect.
			if q.rows > 0 || !slices.Contains([]string{"insert", "update", "delete", "merge", "copy", "replace", "del", "unlink", "hdel", "srem", "zrem"}, q.verb) {
				m[q.table] = append(m[q.table], q)
			}
		}
		return m
	}
	was, is := byTable(lost), byTable(added)
	tables := maps.Clone(was)
	maps.Copy(tables, is)
	for _, table := range slices.Sorted(maps.Keys(tables)) {
		b, h := was[table], is[table]
		switch {
		case len(h) == 0:
			out.add(finding.WriteLost, table, texts(b), "", false)
		case len(b) == 0:
			out.add(finding.WriteNew, table, "", texts(h), false)
		case sameEffect(p, b, h):
			out.add(finding.Queries, table, texts(b), texts(h), false)
		default:
			out.add(finding.WriteChanged, table, texts(b), texts(h), false)
		}
	}
}

// sameEffect recognizes the same rows written with other statements, such as
// one INSERT with two rows instead of two INSERTs.
func sameEffect(p *pair, a, b []*query) bool {
	sum := func(all []*query) (rows int, verb string, values []value) {
		verb = "insert"
		for _, q := range all {
			rows += q.rows
			if q.verb != "copy" && q.verb != "insert" {
				verb = q.verb
			}
			values = append(values, q.values...)
		}
		return rows, verb, values
	}
	rowsA, verbA, valuesA := sum(a)
	rowsB, verbB, valuesB := sum(b)
	if rowsA != rowsB || verbA != verbB {
		return false
	}
	isCopy := func(q *query) bool { return q.verb == "copy" }
	if slices.ContainsFunc(a, isCopy) || slices.ContainsFunc(b, isCopy) {
		return true // the data of a COPY is not visible, the number of rows has to do
	}
	covers := func(all, in []value, same func(x, y value) bool) bool {
		return !slices.ContainsFunc(all, func(x value) bool {
			return !slices.ContainsFunc(in, func(y value) bool { return same(x, y) })
		})
	}
	return covers(valuesA, valuesB, p.sameValue) &&
		covers(valuesB, valuesA, func(x, y value) bool { return p.sameValue(y, x) })
}
