package cireport

import (
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

type testSuites struct {
	XMLName  xml.Name  `xml:"testsuites"`
	Tests    int       `xml:"tests,attr"`
	Failures int       `xml:"failures,attr"`
	Suite    testSuite `xml:"testsuite"`
}

type testSuite struct {
	Name     string     `xml:"name,attr"`
	Tests    int        `xml:"tests,attr"`
	Failures int        `xml:"failures,attr"`
	Cases    []testCase `xml:"testcase"`
}

type testCase struct {
	Class   string   `xml:"classname,attr"`
	Name    string   `xml:"name,attr"`
	Failure *failure `xml:"failure,omitempty"`
}

type failure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Text    string `xml:",chardata"`
}

// JUnit writes one test case per request. Breaking and warning differences make
// it fail. encoding/xml replaces the characters XML cannot hold.
func JUnit(r Result) ([]byte, error) {
	found := map[place][]finding.Finding{}
	var order []finding.Finding
	for _, f := range r.Findings {
		if severity(f.Severity) == finding.Info {
			continue
		}
		found[place{f.Scenario, f.Step}] = append(found[place{f.Scenario, f.Step}], f)
		order = append(order, f)
	}

	suite := testSuite{Name: "effectdiff"}
	add := func(class, name string, all []finding.Finding) {
		c := testCase{Class: class, Name: name}
		if len(all) > 0 {
			worst := finding.Warning
			lines := make([]string, len(all))
			for i, f := range all {
				if f.Severity == finding.Breaking {
					worst = finding.Breaking
				}
				lines[i] = fmt.Sprintf("%s %s: %s", f.ID, severity(f.Severity), f.Text())
			}
			message := all[0].Text()
			if len(all) > 1 {
				message += fmt.Sprintf(" (and %d more)", len(all)-1)
			}
			c.Failure = &failure{Message: message, Type: string(worst), Text: strings.Join(lines, "\n")}
			suite.Failures++
		}
		suite.Cases = append(suite.Cases, c)
	}
	for _, s := range r.Steps {
		at := place{s.Scenario, s.Step}
		add(s.Scenario, fmt.Sprintf("%d. %s", s.Step, s.Request), found[at])
		delete(found, at)
	}
	// Failing tests of the project belong to no request, and nothing may get lost.
	for _, f := range order {
		at := place{f.Scenario, f.Step}
		if all, ok := found[at]; ok {
			add(f.Scenario, f.Request, all)
			delete(found, at)
		}
	}
	suite.Tests = len(suite.Cases)

	out, err := xml.MarshalIndent(testSuites{Tests: suite.Tests, Failures: suite.Failures, Suite: suite}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(append([]byte(xml.Header), out...), '\n'), nil
}
