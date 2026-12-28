package finding

import (
	"fmt"
	"slices"
	"testing"
)

func TestGroupAll(t *testing.T) {
	all := []Finding{
		{Kind: FieldNull, Severity: Breaking, Subject: "$[].description", Base: `"a"`, Head: "null"},
		{Kind: FieldNull, Severity: Breaking, Subject: "$.description", Base: `"b"`, Head: "null"},
		{Kind: Value, Severity: Warning, Subject: "$.total", Base: "35", Head: "10"},
		{Kind: WriteValue, Severity: Warning, Subject: "orders.total", Base: "35.00", Head: "10.00"},
		{Kind: Value, Severity: Warning, Subject: "$.total", Base: "35", Head: "11"},
		{Kind: Value, Severity: Warning, Subject: "$.count", Base: "35", Head: "10"},
		{Kind: ListLength, Severity: Warning, Subject: "$", Request: "GET /a", Base: "3", Head: "2"},
		{Kind: ListLength, Severity: Warning, Subject: "$", Request: "GET /b", Base: "3", Head: "2"},
		{Kind: Queries, Severity: Info},
	}
	for i := range all {
		all[i].ID = fmt.Sprintf("F%d", i+1)
	}
	var got []string
	for _, g := range GroupAll(all) {
		got = append(got, fmt.Sprint(g.Severity, g.Findings))
	}
	want := []string{"breaking[F1 F2]", "warning[F3 F4]", "warning[F5]", "warning[F6]", "warning[F7]", "warning[F8]"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
