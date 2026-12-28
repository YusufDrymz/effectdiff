package compare

import (
	"fmt"
	"slices"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/finding"
)

// Step is a request with what both versions did for it, side by side.
type Step struct {
	Scenario string `json:"scenario"`
	Step     int    `json:"step"` // counts from 1
	Request  string `json:"request"`
	// The status code or "no answer". Head is empty if it did not get this far.
	Base string `json:"base"`
	Head string `json:"head"`
	Rows []Row  `json:"rows"`
}

// RowKind says how the two sides of a row relate.
type RowKind string

// The kinds of rows.
const (
	RowSame    RowKind = "same"
	RowValues  RowKind = "values"  // same statement, other values or another number of rows
	RowCount   RowKind = "count"   // same statement, more or fewer times
	RowChanged RowKind = "changed" // one statement took the place of another
	RowBase    RowKind = "base"    // only in base
	RowHead    RowKind = "head"    // only in head
	RowVaries  RowKind = "varies"  // differs, but no finding came of it
)

// Row is a statement or a call of base next to its counterpart in head. A side that did
// not run it has a count of 0.
type Row struct {
	Kind RowKind `json:"kind"`
	Call bool    `json:"call,omitempty"` // to another service, not a statement
	// Stored is a change of rows that no statement shows, as in "insert audit". A
	// trigger or a cascade can be behind it.
	Stored    bool   `json:"stored,omitempty"`
	Base      string `json:"base,omitempty"`
	Head      string `json:"head,omitempty"`
	BaseCount int    `json:"base_count"`
	HeadCount int    `json:"head_count"`
	BaseNote  string `json:"base_note,omitempty"` // "rolled back" or an error
	HeadNote  string `json:"head_note,omitempty"`
	Late      bool   `json:"late,omitempty"` // ran after the response
	// Findings are the fingerprints of the differences that show here.
	Findings []string `json:"findings,omitempty"`
}

// Steps lines up what base and head did for every request. found are the
// differences that count, they decide which rows stand out.
func Steps(base, head []Run, found []finding.Finding) []Step {
	runs := settleStrays(append(slices.Clone(base), head...)...)
	first, now := runs[0], runs[len(base)]
	b, h := load(first), load(now)
	ids := findIdentities(b, h)

	type place struct {
		scenario string
		step     int
	}
	findings := map[place][]finding.Finding{}
	for _, f := range found {
		at := place{f.Scenario, f.Step}
		findings[at] = append(findings[at], f)
	}

	out := []Step{}
	texts := map[statement]string{}
	for i, s := range b {
		for j, st := range s.steps {
			step := Step{Scenario: s.name, Step: j + 1, Request: s.requests[j], Base: answered(st.response)}
			other := &step0
			if i < len(h) && j < len(h[i].steps) {
				other = h[i].steps[j]
				step.Head = answered(other.response)
			}
			here := findings[place{s.name, j + 1}]
			step.Rows = rows(&pair{a: st, b: other, ids: ids}, here, texts)
			step.Rows = append(step.Rows, storedRows(here, step.Rows)...)
			out = append(out, step)
		}
	}
	return out
}

// step0 stands for a request that head did not get to.
var step0 step

func answered(r driver.Response) string {
	if r.Err != nil {
		return "no answer"
	}
	return fmt.Sprint(r.Status)
}

// row is a Row in the making.
type row struct {
	kind       RowKind
	base, head []*query
	differs    []string // subjects of the values that are not the same
}

func (r *row) either() *query {
	if len(r.head) > 0 {
		return r.head[0]
	}
	return r.base[0]
}

func (q *query) outcome() string {
	switch {
	case q.call != nil && q.call.Unrecorded:
		return "not recorded"
	case q.call != nil && q.call.Err != "":
		return "no answer"
	case q.code != "":
		return "error " + q.code
	case q.undone:
		return "rolled back"
	}
	return ""
}

func rows(p *pair, found []finding.Finding, texts map[statement]string) []Row {
	out := []Row{}
	for _, r := range arrange(p) {
		item := Row{Kind: r.kind, BaseCount: len(r.base), HeadCount: len(r.head), Late: r.either().late, Call: r.either().call != nil}
		text := func(all []*query) (sql, note string) {
			if len(all) == 0 {
				return "", ""
			}
			q := all[0]
			if q.sql.sql == "" { // a call or a command
				return q.text, q.outcome()
			}
			if texts[q.sql] == "" {
				texts[q.sql] = display(q.sql.dialect, q.sql.sql)
			}
			return texts[q.sql], q.outcome()
		}
		item.Base, item.BaseNote = text(r.base)
		item.Head, item.HeadNote = text(r.head)
		for _, f := range found {
			if r.shows(f) && !slices.Contains(item.Findings, f.Fingerprint) {
				item.Findings = append(item.Findings, f.Fingerprint)
			}
		}
		switch {
		case item.Kind == RowSame && len(item.Findings) > 0:
			item.Kind = RowValues
		case item.Kind != RowSame && len(item.Findings) == 0:
			item.Kind = RowVaries
		}
		if n := len(out); n > 0 && item.Kind == RowSame {
			last := &out[n-1]
			if last.Kind == RowSame && last.Base == item.Base && last.Head == item.Head && last.BaseNote == item.BaseNote && last.Late == item.Late {
				last.BaseCount += item.BaseCount
				last.HeadCount += item.HeadCount
				continue
			}
		}
		out = append(out, item)
	}
	return out
}

// shows reports whether the difference is visible in this row.
func (r *row) shows(f finding.Finding) bool {
	q := r.either()
	if q.call != nil {
		return (r.kind != RowSame || len(r.differs) > 0) && isAbout(f, q)
	}
	switch f.Kind {
	case finding.QueryError:
		return len(r.head) > 0 && r.head[0].code != "" && r.head[0].text == f.Subject
	case finding.Repeated:
		return len(r.head) > len(r.base) && q.text == f.Subject
	case finding.Identity, finding.WriteValue, finding.WriteRows:
		return slices.Contains(r.differs, f.Subject)
	case finding.WriteLost, finding.WriteNew, finding.WriteChanged:
		return r.kind != RowSame && q.class == write && q.table == f.Subject
	case finding.Queries:
		if f.Subject == "" {
			return q.class == read && (r.kind != RowSame || len(r.differs) > 0)
		}
		return r.kind != RowSame && q.class == write && q.table == f.Subject
	}
	return false
}

// arrange puts the statements of both sides into rows, in the order of head.
// What only base ran follows the statement it came after. The order of the
// statements alone is not a difference.
func arrange(p *pair) []*row {
	groups := map[string]*row{}
	var order []*row
	group := func(q *query) *row {
		key := q.text + "\x00" + q.outcome()
		if groups[key] == nil {
			groups[key] = &row{}
			order = append(order, groups[key])
		}
		return groups[key]
	}
	for _, q := range p.a.all {
		g := group(q)
		g.base = append(g.base, q)
	}
	for _, q := range p.b.all {
		g := group(q)
		g.head = append(g.head, q)
	}

	at := map[*query]*row{}
	place := func(r *row) {
		for _, q := range append(slices.Clone(r.base), r.head...) {
			at[q] = r
		}
	}
	var gone, added []*row
	for _, g := range order {
		pairs, _, _ := match(p, g.base, g.head)
		switch {
		case len(g.base) == len(g.head):
			for _, m := range pairs {
				place(&row{kind: RowSame, base: m[:1], head: m[1:], differs: differing(p, m)})
			}
			continue
		case len(g.head) == 0:
			g.kind = RowBase
			gone = append(gone, g)
		case len(g.base) == 0:
			g.kind = RowHead
			added = append(added, g)
		default:
			g.kind = RowCount
			for _, m := range pairs {
				g.differs = append(g.differs, differing(p, m)...)
			}
		}
		place(g)
	}
	for _, g := range gone {
		if other := successor(g, added); other != nil {
			other.kind, other.base = RowChanged, g.base
			place(other)
		}
	}

	// after lists what only base has, by the row it comes after.
	after := map[*row][]*row{}
	seen := map[*row]bool{}
	var last *row
	for _, q := range p.a.all {
		r := at[q]
		if len(r.head) == 0 && !seen[r] {
			after[last] = append(after[last], r)
		}
		seen[r] = true
		last = r
	}
	var out []*row
	var emit func(r *row)
	emit = func(r *row) {
		if r != nil {
			out = append(out, r)
		}
		for _, next := range after[r] {
			emit(next)
		}
	}
	emit(nil)
	done := map[*row]bool{}
	for _, q := range p.b.all {
		if r := at[q]; !done[r] {
			done[r] = true
			emit(r)
		}
	}
	return out
}

// differing names what is not the same in two executions of a statement.
func differing(p *pair, m [2]*query) (out []string) {
	b, h := m[0], m[1]
	if b.call != nil && h.call != nil && outcomeDiffers(b.call, h.call) {
		return []string{""}
	}
	if b.class != write {
		if !slices.EqualFunc(b.values, h.values, p.sameValue) {
			out = append(out, "")
		}
		return out
	}
	if len(b.values) != len(h.values) {
		return []string{b.table}
	}
	for i := range b.values {
		if !p.sameValue(b.values[i], h.values[i]) {
			out = append(out, b.place(i))
		}
	}
	if b.rows != h.rows {
		out = append(out, b.verb+" "+b.table)
	}
	return out
}

// successor finds the statement that took the place of the one in gone.
func successor(gone *row, added []*row) (best *row) {
	const alike = 0.5
	score := alike
	b := gone.base[0]
	for _, r := range added {
		h := r.head[0]
		if r.kind != RowHead || len(r.head) != len(gone.base) || b.class != h.class || b.class == write && b.table != h.table {
			continue
		}
		s := similarity(b.text, h.text)
		if b.class == write {
			s += alike // the table is evidence enough
		}
		if s >= score && (best == nil || s > score) {
			best, score = r, s
		}
	}
	return best
}

// similarity is the share of words two statements have in common.
func similarity(a, b string) float64 {
	x, y := strings.Fields(a), strings.Fields(b)
	left := map[string]int{}
	for _, w := range x {
		left[w]++
	}
	common := 0
	for _, w := range y {
		if left[w] > 0 {
			left[w]--
			common++
		}
	}
	return 2 * float64(common) / float64(len(x)+len(y))
}
