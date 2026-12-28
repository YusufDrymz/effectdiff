package compare

import (
	"slices"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

// dropMoved removes writes that seem to be lost or new only because they happened
// during another request. A service that collects data and writes it every few
// seconds does that at other moments in every run. It has to be work after a
// response, and the run as a whole has to contain it as often.
func dropMoved(all []finding.Finding, base, head Run, b, h []loaded) []finding.Finding {
	if !slices.ContainsFunc(all, isWriteCount) {
		return all
	}
	was, is := totals(base, b), totals(head, h)
	at := func(run []loaded, f finding.Finding) *step {
		for _, s := range run {
			if s.name == f.Scenario && f.Step <= len(s.steps) {
				return s.steps[f.Step-1]
			}
		}
		return &step0
	}
	moved := func(st *step, f finding.Finding, here, there map[string]int) bool {
		n := 0
		for _, q := range st.changes() {
			if q.table != f.Subject && q.text != f.Subject {
				continue
			}
			if !q.late || there[q.text] < here[q.text] {
				return false
			}
			n++
		}
		return n > 0
	}
	return slices.DeleteFunc(all, func(f finding.Finding) bool {
		if !isWriteCount(f) {
			return false
		}
		// On the side that has more of it here, the other one has it elsewhere.
		if f.Kind == finding.WriteLost || f.Kind == finding.WriteRows && more(f.Base, f.Head) {
			return moved(at(b, f), f, was, is)
		}
		return moved(at(h, f), f, is, was)
	})
}

func isWriteCount(f finding.Finding) bool {
	return f.Kind == finding.WriteLost || f.Kind == finding.WriteNew || f.Kind == finding.WriteRows
}

func more(a, b string) bool { return len(a) > len(b) || len(a) == len(b) && a > b }

// changes are the rows, or the statements where the rows are not known.
func (st *step) changes() []*query {
	if st.rows {
		return append(slices.Clone(st.stored), st.writes...)
	}
	return st.writes
}

// totals counts the changes of a run, also those outside of any request.
func totals(r Run, l []loaded) map[string]int {
	out := map[string]int{}
	for _, s := range l {
		for _, st := range s.steps {
			for _, q := range st.changes() {
				out[q.text]++
			}
		}
	}
	for _, e := range r.Stray {
		switch {
		case e.Row != nil:
			out[rowText(e.Row)]++
		case e.Query != nil:
			out[parseSQL(dialectOf(e.Source), e.Query.SQL).text]++
		}
	}
	return out
}
