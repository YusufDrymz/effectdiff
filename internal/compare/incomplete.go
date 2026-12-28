package compare

import (
	"slices"
	"strconv"

	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

// Incomplete names what looks equal but was compared only in part, or not at
// all. In silence it would pass for "no difference".
func Incomplete(base, head []Run) (out []string) {
	runs := settleStrays(append(slices.Clone(base), head...)...)
	all := make([][]loaded, len(runs))
	for i, r := range runs {
		all[i] = load(r)
	}
	warn := func(template, scenario string, step int, request, what string) {
		text := i18n.F(template, "scenario", scenario, "step", strconv.Itoa(step), "request", request, "what", what)
		if !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	first := all[0]
	for i, run := range all {
		ids := findIdentities(first, run)
		for k, s := range run {
			for j, st := range s.steps {
				if st.response.TooLarge {
					warn(i18n.For(i18n.EN).Run.AnswerTooLarge, s.name, j+1, s.requests[j], "")
				}
				if i < len(base) || k >= len(first) || j >= len(first[k].steps) {
					continue
				}
				was := first[k].steps[j]
				p := &pair{a: was, b: st, ids: ids}
				pairs, _, _ := match(p, was.all, st.all)
				for _, m := range pairs {
					// A difference in the part that was seen is reported as such.
					if (m[0].truncated || m[1].truncated) && !st.byRows(m[1]) && len(differing(p, m)) == 0 {
						warn(i18n.For(i18n.EN).Run.CutOff, s.name, j+1, s.requests[j], m[0].text)
					}
				}
			}
		}
	}
	return out
}

// byRows reports whether q is judged by the rows it changed, which are complete.
func (st *step) byRows(q *query) bool {
	return st.rows && q.class == write && slices.ContainsFunc(st.stored, func(r *query) bool { return r.table == q.table })
}
