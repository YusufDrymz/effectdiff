package cireport

import (
	"encoding/xml"
	"fmt"
	"html"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

const hostile = "a|b`c\n</code></details><img src=x onerror=alert(1)> @octocat #1 ![i](http://evil.test/x.png) [l](javascript:x) www.evil.test a@b.test <!-- effectdiff-report -->\x00\x1b\u202e\ufffe\xff]]>"

func result(n int, value string) Result {
	r := Result{Requests: n + 1}
	for i := range n {
		f := finding.Finding{
			ID: fmt.Sprintf("F%d", i+1), Kind: finding.Value, Severity: finding.Warning,
			Scenario: value, Step: i + 1, Request: "GET /" + value,
			Subject: fmt.Sprintf("$.f%d", i), Base: value, Head: value, Count: 1,
		}
		r.Findings = append(r.Findings, f)
		r.Steps = append(r.Steps, Step{Scenario: value, Step: i + 1, Request: f.Request})
	}
	r.Steps = append(r.Steps, Step{Scenario: "ok", Step: 1, Request: "GET /ok"})
	r.Groups = finding.GroupAll(r.Findings)
	return r
}

func markdown(t *testing.T, r Result, key string) string {
	t.Helper()
	out, err := Markdown(r, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestHeadline(t *testing.T) {
	info := finding.Finding{ID: "F1", Kind: finding.FieldNew, Severity: finding.Info, Step: 1}
	tests := finding.Finding{ID: "F1", Kind: finding.Tests, Severity: finding.Breaking, Head: "exit 1"}
	cases := []struct {
		name string
		r    Result
		key  string
		want string
	}{
		{"same", Result{Requests: 13}, "", "**No difference that matters in 13 requests**"},
		{"only info", Result{Requests: 1, Findings: []finding.Finding{info}}, "", "**No difference that matters in 1 request**"},
		{"one", result(1, "x"), "", "**1 of 2 requests behaves differently, in 1 way**"},
		{"several", result(3, "x"), "api", "<code>api</code>: **3 of 4 requests behave differently, in 3 ways**"},
		{"tests", Result{Findings: []finding.Finding{tests}, Groups: finding.GroupAll([]finding.Finding{tests})}, "", "**The behaviour differs, in 1 way**"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := markdown(t, c.r, c.key)
			if first, _, _ := strings.Cut(got, "\n"); first != c.want {
				t.Errorf("first line %q, want %q", first, c.want)
			}
			marker, _ := Marker(c.key)
			if !strings.HasSuffix(got, marker+"\n") {
				t.Errorf("does not end with the marker: %q", got)
			}
		})
	}
}

func TestNothingChangedIsOneLine(t *testing.T) {
	got := markdown(t, Result{Requests: 2}, "")
	want := "**No difference that matters in 2 requests**\n\n<!-- effectdiff-report -->\n"
	if got != want {
		t.Errorf("got %q", got)
	}
}

func TestKey(t *testing.T) {
	for _, key := range []string{"a b", "x-->", "é", strings.Repeat("a", 65), "a\n"} {
		if _, err := Markdown(Result{}, key); err == nil {
			t.Errorf("key %q was accepted", key)
		}
	}
}

func TestHostileValues(t *testing.T) {
	r := result(12, hostile)
	r.Accepted, r.Unstable = r.Findings[:1], r.Findings[1:2]
	r.Warnings = []string{hostile}
	r.Unused = []finding.Accepted{{Request: hostile, Change: hostile}}
	r.Groups[0].Severity = finding.Severity(hostile)
	got := markdown(t, r, "")

	// Without the tags the report writes itself, no value may hold markup.
	values := regexp.MustCompile(`<code>(.*?)</code>`).FindAllStringSubmatch(got, -1)
	if len(values) < 20 {
		t.Fatalf("only %d values", len(values))
	}
	allowed := regexp.MustCompile(`&#\d+;|<span></span>`)
	for _, v := range values {
		if left := allowed.ReplaceAllString(v[1], ""); strings.ContainsAny(left, "<>&|`@#![]()*_~:\\/") && !strings.Contains(left, `\u`) {
			t.Fatalf("markup left in %q", v[1])
		}
	}
	for _, bad := range []string{"<img", "@octocat", "](", "http://", "www.evil", "a@b", "\x00", "\x1b", "\u202e", "a|b"} {
		if strings.Contains(got, bad) {
			t.Errorf("report contains %q", bad)
		}
	}
	if n := strings.Count(got, "<!--"); n != 1 {
		t.Errorf("%d comments", n)
	}
	if strings.Count(got, "<details>") != strings.Count(got, "</details>") {
		t.Error("details do not match")
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "|") && strings.Count(line, "|") != 4 {
			t.Errorf("broken row %q", line)
		}
	}
	if !utf8.ValidString(got) {
		t.Error("not UTF-8")
	}
}

func TestCodeKeepsTheText(t *testing.T) {
	value := `SELECT "a" FROM t WHERE x<$1 AND y=':@www.'`
	got := strings.ReplaceAll(code(value, 100), split, "")
	if back := html.UnescapeString(strings.TrimSuffix(strings.TrimPrefix(got, "<code>"), "</code>")); back != value {
		t.Errorf("got %q", back)
	}
	if got := code("abcdef", 3); got != "<code>abc…</code>" {
		t.Errorf("got %q", got)
	}
}

func TestFolding(t *testing.T) {
	got := markdown(t, result(13, "x"), "")
	visible, folded, ok := strings.Cut(got, "<details>")
	if !ok || strings.Count(visible, "| warning |") != 10 || strings.Count(folded, "| warning |") != 3 {
		t.Errorf("got %s", got)
	}
}

func TestLimit(t *testing.T) {
	for _, n := range []int{8, 40, 3000} {
		r := result(n, strings.Repeat("|@", 500))
		r.Accepted, r.Unstable = r.Findings, r.Findings
		got := markdown(t, r, "api")
		if size := utf8.RuneCountInString(got); size > limit {
			t.Fatalf("%d: %d characters", n, size)
		}
		if !strings.Contains(got, "too long") {
			t.Errorf("%d: no note", n)
		}
		if strings.Count(got, "<details>") != strings.Count(got, "</details>") || !strings.HasSuffix(got, "<!-- effectdiff-report:api -->\n") {
			t.Errorf("%d: cut in the middle", n)
		}
		for _, line := range strings.Split(got, "\n") {
			if strings.HasPrefix(line, "| warning") && !strings.HasSuffix(line, " |") {
				t.Errorf("%d: cut row", n)
			}
		}
	}
}

func TestJUnit(t *testing.T) {
	r := result(2, hostile)
	r.Findings = append(r.Findings,
		finding.Finding{ID: "F3", Kind: finding.Status, Severity: finding.Breaking, Scenario: hostile, Step: 1, Request: "GET /" + hostile, Base: "200", Head: "500"},
		finding.Finding{ID: "F4", Kind: finding.FieldNew, Severity: finding.Info, Scenario: "ok", Step: 1},
		finding.Finding{ID: "F5", Kind: finding.Tests, Severity: finding.Breaking, Scenario: "tests", Request: "npm test", Head: "exit 1"},
	)
	out, err := JUnit(r)
	if err != nil {
		t.Fatal(err)
	}
	var got testSuites
	if err := xml.Unmarshal(out, &got); err != nil {
		t.Fatalf("invalid XML: %v\n%s", err, out)
	}
	if got.Tests != 4 || got.Failures != 3 || len(got.Suite.Cases) != 4 {
		t.Fatalf("tests %d failures %d", got.Tests, got.Failures)
	}
	first, ok, last := got.Suite.Cases[0], got.Suite.Cases[2], got.Suite.Cases[3]
	if first.Failure == nil || first.Failure.Type != "breaking" || !strings.Contains(first.Failure.Text, "F3 breaking") {
		t.Errorf("first: %+v", first.Failure)
	}
	if ok.Failure != nil {
		t.Error("an info finding failed a request")
	}
	if last.Name != "npm test" || last.Failure == nil {
		t.Errorf("tests of the project: %+v", last)
	}
}
