// Package finding describes differences in behaviour.
package finding

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/i18n"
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
	Stops         Kind = "stops"          // the scenario cannot go on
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
	ColumnNew     Kind = "column_new"     // a table has one more column
	CallLost      Kind = "call_lost"      // another service is not called any more
	CallNew       Kind = "call_new"       // another service is called that was not before
	CallCount     Kind = "call_count"     // it is called more or less often
	CallValue     Kind = "call_value"     // it is sent something else
)

var severities = map[Kind]Severity{
	Status: Breaking, NoAnswer: Breaking, Stops: Breaking, FieldMissing: Breaking, FieldNull: Breaking, FieldType: Breaking,
	Identity: Breaking, WriteLost: Breaking, Tests: Breaking,
	FieldNew: Info, ColumnNew: Info, ListOrder: Info, HeaderNew: Info, Queries: Info,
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

// Text explains the finding in one sentence of English, as accepted.yaml and
// the CI reports keep it.
func (f Finding) Text() string { return f.TextIn(i18n.For(i18n.EN)) }

// TextIn explains the finding in the language of m.
func (f Finding) TextIn(m *i18n.Messages) string {
	t := m.Finding
	text := i18n.F(map[Kind]string{
		Status: t.Status, Succeeds: t.Succeeds, NoAnswer: t.NoAnswer, Stops: t.Stops, FieldMissing: t.FieldMissing, FieldNull: t.FieldNull,
		FieldType: t.FieldType, FieldNew: t.FieldNew, Value: t.Value, ListLength: t.ListLength, ListOrder: t.ListOrder,
		Body: t.Body, HeaderMissing: t.HeaderMissing, HeaderNew: t.HeaderNew, Header: t.Header, Identity: t.Identity,
		WriteLost: t.WriteLost, WriteNew: t.WriteNew, WriteChanged: t.WriteChanged, WriteValue: t.WriteValue,
		WriteRows: t.WriteRows, Repeated: t.Repeated, QueryError: t.QueryError, Tests: t.Tests, Queries: t.Queries,
		ColumnNew: t.ColumnNew, CallLost: t.CallLost, CallNew: t.CallNew, CallCount: t.CallCount, CallValue: t.CallValue,
	}[f.Kind], "subject", f.Subject, "base", f.Base, "head", f.Head)
	if f.Count > 1 {
		text += " " + m.N(t.Times, f.Count)
	}
	return text
}
