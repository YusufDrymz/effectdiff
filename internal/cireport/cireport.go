// Package cireport writes the result of a comparison for CI: Markdown for a
// pull request comment and JUnit XML for test reports.
//
// Requests, values and statements come from the service under test, so both
// formats treat every string of a result as hostile.
package cireport

import (
	"fmt"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

// Result is what the reports are made from.
type Result struct {
	Requests int
	// Steps are all requests that were compared, in order.
	Steps    []Step
	Findings []finding.Finding
	Accepted []finding.Finding
	Unused   []finding.Accepted
	Unstable []finding.Finding
	Warnings []string
	// Groups are the findings that count, those for the same change together.
	Groups []finding.Group
}

// Step is one request of a scenario.
type Step struct {
	Scenario string
	Step     int // counts from 1
	Request  string
}

type place struct {
	scenario string
	step     int
}

// severity returns one of the known words, a result file can hold anything.
func severity(s finding.Severity) finding.Severity {
	switch s {
	case finding.Breaking, finding.Info:
		return s
	}
	return finding.Warning
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
