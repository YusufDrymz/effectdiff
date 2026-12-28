// Package compare finds differences in behaviour between two versions.
//
// It looks at three runs: base, base again, and head. What differs between the
// two runs of base is noise. Everything here is a pure function of the runs.
package compare

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/driver"
	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/observe"
)

// Run is what one version did.
type Run struct {
	Started time.Time // when the test data was created
	Results []driver.Result
	Stray   []observe.Event // outside of any request
}

// Decide compares all runs there are so far, at least two of base and one of
// head. Only what every comparison shows is sure.
func Decide(base, head []Run) (sure, unstable []finding.Finding) {
	runs := settleStrays(append(slices.Clone(base), head...)...)
	base, head = runs[:len(base)], runs[len(base):]

	sure = Compare(base[0], base[1], head[0])
	for _, c := range [][3]int{{0, 2, 1}, {2, 1, 0}, {0, 3, 2}, {4, 3, 3}} {
		if c[0] >= len(base) || c[1] >= len(base) || c[2] >= len(head) {
			continue
		}
		var dropped []finding.Finding
		sure, dropped = split(sure, Compare(base[c[0]], base[c[1]], head[c[2]]))
		unstable = append(unstable, dropped...)
	}
	return sure, unstable
}

// Compare returns the differences between base and head.
func Compare(base, again, head Run) []finding.Finding {
	runs := settleStrays(base, again, head)
	base, again, head = runs[0], runs[1], runs[2]
	// Swapping the base runs removes what is only due to a hiccup in one of them.
	sure, _ := split(diff(base, again, head), diff(again, base, head))
	return sure
}

// Unreliable names requests that base itself answers differently. They cannot be
// compared, and passing over them in silence would look like "no difference".
func Unreliable(base, again Run) (out []string) {
	answer := func(r driver.Response) string {
		if r.Err != nil {
			return "no answer (" + r.Err.Error() + ")"
		}
		return fmt.Sprintf("status %d", r.Status)
	}
	for i, r := range base.Results {
		if i >= len(again.Results) {
			break
		}
		for j := range min(len(r.Steps), len(again.Results[i].Steps)) {
			b, a := r.Steps[j].Response, again.Results[i].Steps[j].Response
			if b.Err != nil || a.Err != nil || b.Status != a.Status {
				out = append(out, fmt.Sprintf("%s, request %d (%s) was not compared, base gives %s and %s",
					r.Scenario.Name, j+1, r.Scenario.Steps[j].Request, answer(b), answer(a)))
			}
		}
	}
	return out
}

// split separates the findings that other has as well.
func split(all, other []finding.Finding) (common, rest []finding.Finding) {
	seen := keys(other)
	for _, f := range all {
		if seen[f.Key()] {
			common = append(common, f)
		} else {
			rest = append(rest, f)
		}
	}
	return common, rest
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
	if sensitive.MatchString(subject) {
		f.Base, f.Head = hide(f.Base), hide(f.Head)
	}
	c.findings = append(c.findings, f)
}

// Results are written to disk and end up in reports.
var sensitive = regexp.MustCompile(`(?i)password|passwd|secret|token|authorization|api_?key|credential|session|set-cookie [^ ]+$`)

func hide(s string) string {
	if s == "" || s == "null" || s == "NULL" {
		return s
	}
	return "(hidden)"
}

// Timeline lists the statements of a request, without their values.
func Timeline(r Run, scenario string, step int) []string {
	for _, result := range r.Results {
		if result.Scenario.Name != scenario || step < 1 || step > len(result.Steps) {
			continue
		}
		s := result.Steps[step-1]
		var out []string
		events := slices.Clone(s.Events)
		slices.SortStableFunc(events, func(a, b observe.Event) int { return a.Query.Start.Compare(b.Query.Start) })
		for _, e := range events {
			line := parseSQL(e.Query.SQL).text
			if line == "" {
				continue
			}
			switch {
			case e.Query.Code != "":
				line += "  -> error " + e.Query.Code
			case len(e.Query.Tags) > 0:
				line += "  -> " + strings.Join(e.Query.Tags, ", ")
			}
			out = append(out, line)
		}
		if s.Response.Err != nil {
			return append(out, "no answer")
		}
		return append(out, fmt.Sprintf("status %d", s.Response.Status))
	}
	return nil
}

func short(s string) string {
	const limit = 200
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}
