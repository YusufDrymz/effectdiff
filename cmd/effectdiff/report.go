package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/YusufDrymz/effectdiff/internal/compare"
	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/htmlreport"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

// report is the result of a comparison.
type report struct {
	// Lang is the language a person asked for, the page reads it.
	Lang      string            `json:"lang,omitempty"`
	Base      string            `json:"base"`
	Head      string            `json:"head"`
	Scenarios int               `json:"scenarios"`
	Requests  int               `json:"requests"`
	Findings  []finding.Finding `json:"findings"`
	// Accepted differences are intended and do not count.
	Accepted []finding.Finding  `json:"accepted"`
	Unused   []finding.Accepted `json:"unused_accepted"`
	// Unstable differences did not show up in every run.
	Unstable []finding.Finding `json:"unstable"`
	Warnings []string          `json:"warnings"`
	// Incomplete is set when a scenario stops in base already. What follows was not
	// compared, so finding nothing says little.
	Incomplete bool `json:"incomplete,omitempty"`
	// Groups are the findings that count, those for the same change together.
	Groups []finding.Group `json:"groups"`
	Steps  []compare.Step  `json:"steps"`
}

// state is the directory next to the config with the last result and the
// accepted differences.
type state string

func stateOf(configFile string) state {
	return state(filepath.Join(filepath.Dir(configFile), ".effectdiff"))
}

func (s state) accepted() string { return filepath.Join(string(s), "accepted.yaml") }

// secrets are values of {{ env.NAME }} that a recording left out of the scenario.
// The file is not committed.
func (s state) secrets() (map[string]string, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(s.secretsFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out map[string]string
	if err := yaml.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", s.secretsFile(), err)
	}
	return out, nil
}

// recordings of other services are committed, both versions get the same answers.
func (s state) recordings() string { return filepath.Join(string(s), "recordings") }

func (s state) secretsFile() string { return filepath.Join(string(s), "secrets.yaml") }

func (s state) addSecrets(more map[string]string) error {
	if len(more) == 0 {
		return nil
	}
	all, err := s.secrets()
	if err != nil {
		return err
	}
	if all == nil {
		all = map[string]string{}
	}
	maps.Copy(all, more)
	data, err := yaml.Marshal(all)
	if err != nil {
		return err
	}
	if err := s.prepare(); err != nil {
		return err
	}
	return finding.WriteFile(s.secretsFile(), data, 0o600)
}

func (s state) prepare() error {
	if err := s.check(); err != nil {
		return err
	}
	if err := os.MkdirAll(string(s), 0o755); err != nil {
		return err
	}
	ignore := filepath.Join(string(s), ".gitignore")
	const before = "*\n!.gitignore\n!accepted.yaml\n"
	// One that was edited stays as it is.
	if data, err := os.ReadFile(ignore); err == nil && string(data) != before {
		return nil
	}
	return os.WriteFile(ignore, []byte(before+"!recordings/\n!recordings/*.json\n"), 0o644)
}

func (s state) save(r *report) error {
	if err := s.prepare(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := finding.WriteFile(filepath.Join(string(s), "last.json"), data, 0o600); err != nil {
		return err
	}
	page, err := htmlreport.Render(r)
	if err != nil {
		return err
	}
	return finding.WriteFile(s.page(), page, 0o600)
}

func (s state) page() string { return filepath.Join(string(s), "report.html") }

var errNoResult error = noResult{}

type noResult struct{}

func (noResult) Error() string { return i18n.T().Show.NoResult }

func (s state) load() (*report, error) {
	data, err := os.ReadFile(filepath.Join(string(s), "last.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errNoResult
	}
	if err != nil {
		return nil, err
	}
	var r report
	return &r, json.Unmarshal(data, &r)
}

func (r *report) find(id string) (finding.Finding, error) {
	i := slices.IndexFunc(r.Findings, func(f finding.Finding) bool { return strings.EqualFold(f.ID, id) })
	if i < 0 {
		return finding.Finding{}, errors.New(i18n.F(i18n.T().Show.NoFinding, "id", fmt.Sprintf("%q", id)))
	}
	return r.Findings[i], nil
}

// style adds color, but only for a person at a terminal.
type style struct{ color bool }

func styleFor(w io.Writer) style {
	f, ok := w.(*os.File)
	if !ok || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return style{}
	}
	info, err := f.Stat()
	return style{err == nil && info.Mode()&os.ModeCharDevice != 0}
}

func (s style) paint(code, text string) string {
	if !s.color {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (s style) dim(text string) string  { return s.paint("2", text) }
func (s style) bold(text string) string { return s.paint("1", text) }

// severity pads the label to the widest of the three, English ones to 8 columns.
func (s style) severity(v finding.Severity) string {
	code := map[finding.Severity]string{finding.Breaking: "1;31", finding.Warning: "33", finding.Info: "2"}[v]
	t := i18n.T().Run
	labels := map[finding.Severity]string{finding.Breaking: t.Breaking, finding.Warning: t.Warning, finding.Info: t.Harmless}
	width := max(8, i18n.Width(t.Breaking), i18n.Width(t.Warning), i18n.Width(t.Harmless))
	return s.paint(code, i18n.Pad(labels[v], width))
}

// print shows the differences that matter. Info is only counted.
func (r *report) print(w io.Writer, page string) error {
	st, m := styleFor(w), i18n.T()
	t := m.Run
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	type place struct {
		scenario string
		step     int
	}
	places := map[place]bool{}
	info, matters := 0, false
	for _, f := range r.Findings {
		if f.Severity == finding.Info {
			info++
			continue
		}
		if f.Step > 0 {
			places[place{f.Scenario, f.Step}] = true
		}
		matters = true
	}
	if !matters {
		if line("%s", st.bold(m.N(t.NoDifference, r.Requests))); r.Incomplete {
			line("%s", t.Incomplete)
		}
	} else {
		line("%s", st.bold(m.N(t.Differ, r.Requests, "different", len(places))))
		line("")
		for _, f := range r.Findings {
			if f.Severity != finding.Info {
				line("  %-4s %s  %s", f.ID, st.severity(f.Severity), f.Request)
				line("       %s", f.TextIn(m))
			}
		}
	}
	line("")
	if len(r.Accepted) > 0 {
		line("%s", m.N(t.Accepted, len(r.Accepted)))
	}
	for _, a := range r.Unused {
		line("%s", i18n.F(t.Unused, "request", a.Request, "change", a.Change))
	}
	if n := len(r.Unstable); n > 0 {
		line("%s", m.N(t.Unstable, n))
	}
	for _, warning := range r.Warnings {
		line("%s", i18n.F(m.Common.Warning, "text", warning))
	}
	if info > 0 {
		line("%s", m.N(t.HarmlessCount, info))
	}
	width := max(i18n.Width(t.Details), i18n.Width(t.Report))
	if matters {
		line("%s %s", i18n.Pad(t.Details, width), i18n.F(t.DetailsCommand, "id", r.Findings[0].ID))
	}
	line("%s %s", i18n.Pad(t.Report, width), page)
	_, err := io.WriteString(w, strings.TrimRight(b.String(), "\n")+"\n")
	return err
}

// printAll lists everything, printOne explains one finding.
func (r *report) printAll(w io.Writer) error {
	st, m := styleFor(w), i18n.T()
	for _, group := range []struct {
		title string
		list  []finding.Finding
	}{{"", r.Findings}, {m.Show.AcceptedTitle, r.Accepted}, {m.Show.UnstableTitle, r.Unstable}} {
		if group.title != "" && len(group.list) > 0 {
			_, _ = fmt.Fprintf(w, "\n%s\n", group.title)
		}
		for _, f := range group.list {
			if _, err := fmt.Fprintf(w, "  %-4s %s  %s\n       %s\n", cmp.Or(f.ID, "-"), st.severity(f.Severity), f.Request, f.TextIn(m)); err != nil {
				return err
			}
		}
	}
	if len(r.Findings)+len(r.Accepted)+len(r.Unstable) == 0 {
		_, err := fmt.Fprintln(w, m.Show.NothingFound)
		return err
	}
	return nil
}

func (r *report) printOne(w io.Writer, f finding.Finding) error {
	st, m := styleFor(w), i18n.T()
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s  %s\n", f.ID, st.severity(f.Severity), st.bold(f.Request))
	if f.Step > 0 {
		fmt.Fprintln(&b, i18n.F(m.Show.Request, "scenario", f.Scenario, "step", f.Step))
	}
	fmt.Fprintf(&b, "\n  %s\n", f.TextIn(m))
	for _, step := range r.Steps {
		if step.Scenario != f.Scenario || step.Step != f.Step {
			continue
		}
		b.WriteString("\nbase\n")
		for _, row := range step.Rows {
			writeSide(&b, st, row, row.Base, row.BaseNote, row.BaseCount)
		}
		fmt.Fprintf(&b, "    %s\n\nhead\n", i18n.F(m.Show.Status, "code", step.Base))
		for _, row := range step.Rows {
			writeSide(&b, st, row, row.Head, row.HeadNote, row.HeadCount)
		}
		fmt.Fprintf(&b, "    %s\n", i18n.F(m.Show.Status, "code", cmp.Or(step.Head, m.Show.NotReached)))
	}
	fmt.Fprintf(&b, "\n%s\n", i18n.F(m.Show.Intended, "id", f.ID))
	_, err := io.WriteString(w, b.String())
	return err
}

// writeSide prints the statement one version ran, with a mark if the other one
// did something else.
func writeSide(b *strings.Builder, st style, row compare.Row, sql, note string, count int) {
	if count == 0 {
		return
	}
	if count > 1 {
		sql += fmt.Sprintf("  ×%d", count)
	}
	if note != "" {
		sql += "  -> " + note
	}
	if row.Kind == compare.RowSame || row.Kind == compare.RowVaries {
		fmt.Fprintf(b, "    %s\n", st.dim(sql))
	} else {
		fmt.Fprintf(b, "  > %s\n", sql)
	}
}
