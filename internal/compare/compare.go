// Package compare finds differences in behaviour between two versions.
//
// It looks at three runs: base, base again, and head. What differs between the
// two runs of base is noise. Everything here is a pure function of the runs.
package compare

import (
	"slices"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/finding"
)

// Run is what one version did.
type Run struct {
	Started time.Time // when the test data was created
	Results []driver.Result
}

// Compare returns the differences between base and head.
func Compare(base, again, head Run) []finding.Finding {
	// Swapping the base runs removes what is only due to a hiccup in one of them.
	return both(diff(base, again, head), diff(again, base, head))
}

// Confirm splits findings by whether further comparisons show them too.
func Confirm(first []finding.Finding, further ...[]finding.Finding) (sure, unstable []finding.Finding) {
	sure = first
	for _, other := range further {
		sure = both(sure, other)
	}
	seen := keys(sure)
	for _, f := range first {
		if !seen[f.Key()] {
			unstable = append(unstable, f)
		}
	}
	return sure, unstable
}

func both(a, b []finding.Finding) (out []finding.Finding) {
	seen := keys(b)
	for _, f := range a {
		if seen[f.Key()] {
			out = append(out, f)
		}
	}
	return out
}

func keys(all []finding.Finding) map[string]bool {
	out := make(map[string]bool, len(all))
	for _, f := range all {
		out[f.Key()] = true
	}
	return out
}

func diff(base, again, head Run) []finding.Finding {
	b, a, h := load(base), load(again), load(head)
	noiseIDs, ids := findIdentities(b, a), findIdentities(b, h)

	var all []finding.Finding
	for i, scenario := range b {
		if i >= len(h) {
			break
		}
		chance := false // carries over, later requests build on earlier ones
		for j := range scenario.steps {
			if j >= len(h[i].steps) {
				break // head stopped here, the step before shows why
			}
			out := &collector{scenario: scenario.name, step: j + 1, request: scenario.requests[j]}
			// When the second run of base did not get this far there is nothing to
			// learn about noise.
			second := scenario.steps[j]
			if i < len(a) && j < len(a[i].steps) {
				second = a[i].steps[j]
			}
			chance = compareStep(scenario.steps[j], second, h[i].steps[j], noiseIDs, ids, out) || chance
			for k := range out.findings {
				out.findings[k].Doubtful = chance
			}
			all = append(all, out.findings...)
		}
	}
	finding.Sort(all)
	return all
}

// compareStep reports whether chance plays a role in what the step does.
func compareStep(base, again, head *step, noiseIDs, ids identities, out *collector) (chance bool) {
	learn := &pair{a: base, b: again, ids: noiseIDs}
	judge := &pair{a: base, b: head, ids: ids}
	chance = compareResponse(base.response, again.response, head.response, learn, judge, out)
	compareQueries(base, again, head, learn, judge, out)
	return chance || slices.ContainsFunc(base.reads, func(q *query) bool { return strings.Contains(q.text, "random ( )") })
}

// collector gathers the findings of one step. The same difference in several
// elements of a list is one finding with a count.
type collector struct {
	scenario string
	step     int
	request  string
	findings []finding.Finding
}

func (c *collector) add(kind finding.Kind, subject, base, head string, volatile bool) {
	f := finding.Finding{
		Kind: kind, Severity: kind.Severity(), Scenario: c.scenario, Step: c.step, Request: c.request,
		Subject: subject, Base: short(base), Head: short(head), Count: 1,
	}
	for i := range c.findings {
		if c.findings[i].Key() == f.Key() {
			c.findings[i].Count++
			return
		}
	}
	f.Sign(volatile)
	c.findings = append(c.findings, f)
}

func short(s string) string {
	const limit = 200
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}
