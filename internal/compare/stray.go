package compare

import (
	"slices"

	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/observe"
)

// settleStrays returns the runs with late work moved to the request it belongs
// to. On a slow machine a statement that a request starts in the background can
// begin after the next request was sent. If another run shows the same statement
// as late work of a request, that is where it belongs here as well. A statement
// that did not run at all is not made up.
func settleStrays(runs ...Run) []Run {
	shapes := map[statement]string{}
	textOf := func(e observe.Event) string {
		if e.Call != nil {
			return callShape(e.Source, e.Call).text
		}
		if e.Row != nil {
			return rowText(e.Row)
		}
		if e.Command != nil {
			return commandShape(e.Command).text
		}
		d := dialectOf(e.Source)
		text, ok := shapes[statement{d, e.Query.SQL}]
		if !ok {
			text = parseSQL(d, e.Query.SQL).text
			shapes[statement{d, e.Query.SQL}] = text
		}
		return text
	}
	// The same statement to another database is another piece of work.
	shapeOf := func(e observe.Event) string { return e.Source + " " + textOf(e) }
	count := func(events []observe.Event, shape string) (n int) {
		for _, e := range events {
			if shapeOf(e) == shape {
				n++
			}
		}
		return n
	}

	// All steps of a run in the order they were sent. The events are copied, the
	// caller compares the same runs again.
	out := make([]Run, len(runs))
	steps := make([][]*driver.Step, len(runs))
	shortest := -1
	for i, r := range runs {
		out[i] = Run{Started: r.Started, Stray: slices.Clone(r.Stray), Rows: r.Rows, Dependencies: r.Dependencies}
		for _, result := range r.Results {
			result.Steps = slices.Clone(result.Steps)
			for j := range result.Steps {
				result.Steps[j].Events = slices.Clone(result.Steps[j].Events)
				steps[i] = append(steps[i], &result.Steps[j])
			}
			out[i].Results = append(out[i].Results, result)
		}
		if shortest < 0 || len(steps[i]) < shortest {
			shortest = len(steps[i])
		}
	}
	for i := range steps {
		if len(steps[i]) != len(steps[0]) {
			return out // a scenario stopped early, positions do not correspond
		}
	}

	for j := range max(shortest, 0) {
		late := map[string]int{} // shape: how often it belongs here
		for i := range runs {
			for _, e := range steps[i][j].Events {
				if e.Late {
					shape := shapeOf(e)
					late[shape] = max(late[shape], count(steps[i][j].Events, shape))
				}
			}
		}
		for shape, want := range late {
			for i := range runs {
				here := steps[i][j]
				for missing := want - count(here.Events, shape); missing > 0; missing-- {
					// First what belongs to no request, then what the next one has more
					// of than in the other runs.
					k := slices.IndexFunc(out[i].Stray, func(e observe.Event) bool {
						return shapeOf(e) == shape && e.Start().After(here.Start) &&
							(j+2 >= len(steps[i]) || e.Start().Before(steps[i][j+2].Start))
					})
					if k >= 0 {
						here.Events = append(here.Events, out[i].Stray[k])
						out[i].Stray = slices.Delete(out[i].Stray, k, k+1)
						continue
					}
					if j+1 >= len(steps[i]) {
						break
					}
					next := steps[i][j+1]
					usual := count(next.Events, shape)
					for o := range runs {
						usual = min(usual, count(steps[o][j+1].Events, shape))
					}
					k = slices.IndexFunc(next.Events, func(e observe.Event) bool { return shapeOf(e) == shape })
					if k < 0 || count(next.Events, shape) <= usual {
						break
					}
					here.Events = append(here.Events, next.Events[k])
					next.Events = slices.Delete(next.Events, k, k+1)
				}
			}
		}
	}
	return out
}
