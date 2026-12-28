// Package finding describes differences in behaviour.
package finding

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// Severity says how likely a difference is a problem.
type Severity string

// Info never fails a run.
const (
	Breaking Severity = "breaking"
	Warning  Severity = "warning"
	Info     Severity = "info"
)

// Kind is what changed.
type Kind string

// The kinds of differences.
const (
	Status        Kind = "status"         // another status code
	Succeeds      Kind = "succeeds"       // a request that was refused works now
	NoAnswer      Kind = "no_answer"      // the request got no response any more
	FieldMissing  Kind = "field_missing"  // a field of the response is gone
	FieldNull     Kind = "field_null"     // a field is null now
	FieldType     Kind = "field_type"     // a field has another JSON type
	FieldNew      Kind = "field_new"      // the response has one more field
	Value         Kind = "value"          // a value in the response changed
	ListLength    Kind = "list_length"    // a list has more or fewer elements
	ListOrder     Kind = "list_order"     // same elements, another order
	Body          Kind = "body"           // a body that is not JSON changed
	HeaderMissing Kind = "header_missing" // a response header is gone
	HeaderNew     Kind = "header_new"     // one more response header
	Header        Kind = "header"         // a response header changed
	Identity      Kind = "identity"       // refers to another record than before
	WriteLost     Kind = "write_lost"     // data is not written any more
	WriteNew      Kind = "write_new"      // data is written that was not before
	WriteChanged  Kind = "write_changed"  // the same table is written differently
	WriteValue    Kind = "write_value"    // another value is written
	WriteRows     Kind = "write_rows"     // a write hits more or fewer rows
	Repeated      Kind = "repeated_query" // one query per row, also called N+1
	QueryError    Kind = "query_error"    // a statement fails now
	Tests         Kind = "tests"          // the tests of the project fail now
	Queries       Kind = "queries"        // other statements, no visible effect
	CallLost      Kind = "call_lost"      // another service is not called any more
	CallNew       Kind = "call_new"       // another service is called that was not before
	CallCount     Kind = "call_count"     // it is called more or less often
	CallValue     Kind = "call_value"     // it is sent something else
)

var severities = map[Kind]Severity{
	Status: Breaking, NoAnswer: Breaking, FieldMissing: Breaking, FieldNull: Breaking, FieldType: Breaking,
	Identity: Breaking, WriteLost: Breaking, Tests: Breaking,
	FieldNew: Info, ListOrder: Info, HeaderNew: Info, Queries: Info,
}

// Severity returns the severity of a kind, Warning unless listed otherwise.
func (k Kind) Severity() Severity {
	if s, ok := severities[k]; ok {
		return s
	}
	return Warning
}

// Finding is one difference between base and head.
type Finding struct {
	ID       string   `json:"id"` // "F1", only valid within one result
	Kind     Kind     `json:"kind"`
	Severity Severity `json:"severity"`
	Scenario string   `json:"scenario"`
	Step     int      `json:"step"` // counts from 1
	Request  string   `json:"request"`
	// Subject is where: a path in the response, a header, a table or a statement.
	Subject string `json:"subject,omitempty"`
	Base    string `json:"base,omitempty"`
	Head    string `json:"head,omitempty"`
	// Count is how often it occurs in this step, for example once per element.
	Count int `json:"count"`
	// Fingerprint stays the same as long as the difference does.
	Fingerprint string `json:"fingerprint"`
	// Doubtful differences come from a scenario that involves chance. They need
	// more runs before they mean anything.
	Doubtful bool `json:"-"`
}

// Key identifies the place of a difference, whatever the values are.
func (f Finding) Key() string {
	return strings.Join([]string{f.Scenario, fmt.Sprint(f.Step), string(f.Kind), f.Subject}, "\x00")
}

// Sign sets the fingerprint. volatile values differ from run to run, so they
// must not be part of it.
func (f *Finding) Sign(volatile bool) {
	parts := []string{f.Scenario, f.Request, string(f.Kind), f.Subject}
	if !volatile {
		parts = append(parts, f.Base, f.Head)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	f.Fingerprint = hex.EncodeToString(sum[:8])
}

// Sort puts the most severe first and keeps the order of the requests.
func Sort(all []Finding) {
	rank := map[Severity]int{Breaking: 0, Warning: 1, Info: 2}
	slices.SortStableFunc(all, func(a, b Finding) int {
		return cmp.Compare(rank[a.Severity], rank[b.Severity])
	})
}

// Text explains the finding in one sentence.
func (f Finding) Text() string {
	change := f.Base + " → " + f.Head
	text := map[Kind]string{
		Status:        "status " + change,
		Succeeds:      "succeeds now: status " + change,
		NoAnswer:      "no answer: " + f.Head,
		FieldMissing:  f.Subject + " is gone, was " + f.Base,
		FieldNull:     f.Subject + " is null, was " + f.Base,
		FieldType:     f.Subject + " has another type: " + change,
		FieldNew:      f.Subject + " is new: " + f.Head,
		Value:         f.Subject + ": " + change,
		ListLength:    f.Subject + " has " + f.Head + " elements, had " + f.Base,
		ListOrder:     f.Subject + " has the same elements in another order",
		Body:          "body changed: " + change,
		HeaderMissing: "header " + f.Subject + " is gone, was " + f.Base,
		HeaderNew:     "header " + f.Subject + " is new: " + f.Head,
		Header:        "header " + f.Subject + ": " + change,
		Identity:      f.Subject + " points to another record: " + change,
		WriteLost:     f.Subject + " is not written any more: " + f.Base,
		WriteNew:      f.Subject + " is written now: " + f.Head,
		WriteChanged:  f.Subject + " is written differently: " + change,
		WriteValue:    f.Subject + " gets another value: " + change,
		WriteRows:     f.Subject + " affects " + f.Head + " rows, was " + f.Base,
		Repeated:      "runs " + f.Head + " times, was " + f.Base + ": " + f.Subject,
		QueryError:    "statement fails: " + f.Head + ": " + f.Subject,
		Tests:         "the tests pass with base and fail with head: " + f.Head,
		Queries:       "statements changed: " + change,
		CallLost:      f.Subject + " is not called any more",
		CallNew:       f.Subject + " is called now",
		CallCount:     f.Subject + " is called " + f.Head + " times, was " + f.Base,
		CallValue:     f.Subject + ": " + change,
	}[f.Kind]
	if f.Count > 1 {
		text += fmt.Sprintf(" (%d times)", f.Count)
	}
	return text
}
