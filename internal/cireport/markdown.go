package cireport

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

const (
	// limit keeps a comment below the 65536 characters GitHub accepts.
	limit = 60000
	// shown is how many groups are visible without opening anything.
	shown = 10

	changeLength  = 300
	requestLength = 120
	requestsShown = 5
)

var keys = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Marker is the hidden comment that ends every Markdown report, so that a later
// run finds the comment again. key keeps several services apart.
func Marker(key string) (string, error) {
	if key == "" {
		return "<!-- effectdiff-report -->", nil
	}
	if !keys.MatchString(key) {
		return "", fmt.Errorf("key %q: use up to 64 letters, digits, dots, dashes and underscores", key)
	}
	return "<!-- effectdiff-report:" + key + " -->", nil
}

// Markdown writes the report as a pull request comment.
func Markdown(r Result, key string) ([]byte, error) {
	marker, err := Marker(key)
	if err != nil {
		return nil, err
	}
	d := &document{left: limit - utf8.RuneCountInString(marker) - 300} // room for the notes
	d.add(headline(r, key) + "\n")
	if summary := summary(r); summary != "" {
		d.add("\n" + summary + "\n")
	}

	rows := groupRows(r)
	first := min(shown, len(rows))
	written := d.table("", rows[:first])
	if written == first && len(rows) > first {
		rest := rows[first:]
		written += d.table(count(len(rest), "more change", "more changes"), rest)
	}
	if missing := len(rows) - written; missing > 0 {
		d.note(count(missing, "more change is", "more changes are") + " not shown here, the comment would be too long. The full report of the run has all of them.")
	}

	left := 0
	left += d.list("Accepted", findingLines(r.Accepted))
	var unused []string
	for _, a := range r.Unused {
		unused = append(unused, code(a.Request, requestLength)+" "+code(a.Change, changeLength))
	}
	left += d.list("No longer needed in accepted.yaml", unused)
	left += d.list("Unstable, not seen in every run", findingLines(r.Unstable))
	var warnings []string
	for _, w := range r.Warnings {
		warnings = append(warnings, code(w, changeLength))
	}
	left += d.list("Warnings", warnings)
	if left > 0 {
		d.note(count(left, "more entry is", "more entries are") + " not shown, the comment would be too long.")
	}

	d.b.WriteString("\n" + marker + "\n")
	return []byte(d.b.String()), nil
}

// document collects blocks while they fit.
type document struct {
	b    strings.Builder
	left int
}

func (d *document) add(text string) bool {
	n := utf8.RuneCountInString(text)
	if n > d.left {
		return false
	}
	d.left -= n
	d.b.WriteString(text)
	return true
}

// note uses the room that was kept back, so it always fits.
func (d *document) note(text string) { d.b.WriteString("\n_" + text + "_\n") }

// table writes rows until one does not fit and returns how many it wrote.
// With a title the table is folded.
func (d *document) table(title string, rows []string) int {
	if len(rows) == 0 {
		return 0
	}
	open, end := "\n", ""
	if title != "" {
		open, end = "\n<details>\n<summary>"+title+"</summary>\n\n", "\n</details>\n"
	}
	d.left -= len(end)
	open += "| Severity | Change | Requests |\n|---|---|---|\n"
	n := 0
	for _, row := range rows {
		if n == 0 {
			if !d.add(open + row) {
				break
			}
		} else if !d.add(row) {
			break
		}
		n++
	}
	if n > 0 {
		d.b.WriteString(end)
	}
	return n
}

// list writes a folded list and returns how many lines did not fit.
func (d *document) list(title string, lines []string) int {
	const end = "\n</details>\n"
	d.left -= len(end)
	n := 0
	for _, line := range lines {
		text := "- " + line + "\n"
		if n == 0 {
			text = fmt.Sprintf("\n<details>\n<summary>%s (%d)</summary>\n\n", title, len(lines)) + text
		}
		if !d.add(text) {
			break
		}
		n++
	}
	if n > 0 {
		d.b.WriteString(end)
	}
	return len(lines) - n
}

func headline(r Result, key string) string {
	prefix := ""
	if key != "" {
		prefix = code(key, 64) + ": "
	}
	places := map[place]bool{}
	matters := false
	for _, f := range r.Findings {
		if severity(f.Severity) == finding.Info {
			continue
		}
		matters = true
		if f.Step > 0 {
			places[place{f.Scenario, f.Step}] = true
		}
	}
	if !matters {
		return prefix + "**No difference that matters in " + count(r.Requests, "request", "requests") + "**"
	}
	ways := count(len(r.Groups), "way", "ways")
	if len(places) == 0 { // only the tests of the project fail
		return prefix + "**The behaviour differs, in " + ways + "**"
	}
	verb := "behave"
	if len(places) == 1 {
		verb = "behaves"
	}
	return fmt.Sprintf("%s**%d of %s %s differently, in %s**", prefix, len(places), count(r.Requests, "request", "requests"), verb, ways)
}

// summary counts what is not in the table. It is empty when there is nothing.
func summary(r Result) string {
	var parts []string
	add := func(n int, one, many string) {
		if n > 0 {
			parts = append(parts, count(n, one, many))
		}
	}
	add(len(r.Accepted), "accepted", "accepted")
	add(len(r.Unstable), "unstable", "unstable")
	add(len(r.Warnings), "warning", "warnings")
	add(len(r.Unused), "unused accepted entry", "unused accepted entries")
	return strings.Join(parts, " · ")
}

func groupRows(r Result) []string {
	byID := map[string]finding.Finding{}
	for _, f := range r.Findings {
		byID[f.ID] = f
	}
	var rows []string
	for _, g := range r.Groups {
		var change string
		var requests []string
		for _, id := range g.Findings {
			f, ok := byID[id]
			if !ok {
				continue
			}
			if change == "" {
				change = code(f.Text(), changeLength)
			}
			if !slices.Contains(requests, f.Request) {
				requests = append(requests, f.Request)
			}
		}
		if change == "" {
			continue
		}
		var cells []string
		for _, request := range requests[:min(requestsShown, len(requests))] {
			cells = append(cells, code(request, requestLength))
		}
		if more := len(requests) - len(cells); more > 0 {
			cells = append(cells, fmt.Sprintf("and %d more", more))
		}
		rows = append(rows, fmt.Sprintf("| %s | %s | %s |\n", severity(g.Severity), change, strings.Join(cells, "<br>")))
	}
	return rows
}

func findingLines(all []finding.Finding) []string {
	var out []string
	for _, f := range all {
		out = append(out, fmt.Sprintf("%s %s %s", severity(f.Severity), code(f.Request, requestLength), code(f.Text(), changeLength)))
	}
	return out
}
