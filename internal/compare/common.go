package compare

import (
	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
)

// Common keeps the requests that every run has, in the same order. The tests of
// a project decide what to send while they run, so the runs can differ. dropped
// counts the requests that could not be compared.
func Common(runs []Run) (out []Run, dropped int) {
	labels := func(r Run) (l []string) {
		for _, s := range r.Results[0].Scenario.Steps {
			l = append(l, s.Request)
		}
		return l
	}
	shared := labels(runs[0])
	for _, r := range runs[1:] {
		shared = subsequence(shared, labels(r))
	}
	for _, r := range runs {
		in := r.Results[0]
		kept := driver.Result{Scenario: &scenario.Scenario{Name: in.Scenario.Name}, Stopped: in.Stopped}
		next := 0
		for i, s := range in.Scenario.Steps {
			if next < len(shared) && s.Request == shared[next] {
				kept.Scenario.Steps = append(kept.Scenario.Steps, s)
				kept.Steps = append(kept.Steps, in.Steps[i])
				next++
			}
		}
		dropped = max(dropped, len(in.Steps)-len(kept.Steps))
		out = append(out, Run{Started: r.Started, Results: []driver.Result{kept}, Stray: r.Stray, Rows: r.Rows, Dependencies: r.Dependencies})
	}
	return out, dropped
}

// subsequence returns the longest one a and b have in common.
func subsequence(a, b []string) (out []string) {
	length := make([][]int, len(a)+1)
	for i := range length {
		length[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				length[i][j] = length[i+1][j+1] + 1
			} else {
				length[i][j] = max(length[i+1][j], length[i][j+1])
			}
		}
	}
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] == b[j]:
			out = append(out, a[i])
			i++
			j++
		case length[i+1][j] >= length[i][j+1]:
			i++
		default:
			j++
		}
	}
	return out
}
