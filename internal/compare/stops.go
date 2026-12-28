package compare

import (
	"slices"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

// Differences that already say why the next request could not be built.
var explainsStop = []finding.Kind{finding.Status, finding.NoAnswer, finding.FieldMissing, finding.FieldNull, finding.FieldType}

// stops reports that head could not go on with a scenario that base finished.
// The requests after that were not compared at all, so nothing else would show.
func stops(base, head loaded, found []finding.Finding, chance bool) []finding.Finding {
	last := len(head.steps)
	if head.stopped == "" || last == 0 || last > len(base.steps) {
		return nil
	}
	explained := slices.ContainsFunc(found, func(f finding.Finding) bool {
		return f.Scenario == base.name && f.Step == last && slices.Contains(explainsStop, f.Kind)
	})
	if explained {
		return nil
	}
	out := &collector{scenario: base.name, step: last, request: base.requests[last-1]}
	out.add(finding.Stops, "", "", head.stopped, true) // the reason can name values
	out.findings[0].Doubtful = chance
	return out.findings
}
