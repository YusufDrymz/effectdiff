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
)

// report is the result of a comparison.
type report struct {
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
	return os.WriteFile(s.secretsFile(), data, 0o600)
}

func (s state) prepare() error {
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
	if err := os.WriteFile(filepath.Join(string(s), "last.json"), data, 0o600); err != nil {
		return err
	}
	page, err := htmlreport.Render(r)
	if err != nil {
		return err
	}
	return os.WriteFile(s.page(), page, 0o600)
}

func (s state) page() string { return filepath.Join(string(s), "report.html") }

func (s state) load() (*report, error) {
	data, err := os.ReadFile(filepath.Join(string(s), "last.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New(`there is no result yet, run "effectdiff run" first`)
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
		return finding.Finding{}, fmt.Errorf("the last result has no finding %q", id)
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

func (s style) severity(v finding.Severity) string {
	code := map[finding.Severity]string{finding.Breaking: "1;31", finding.Warning: "33", finding.Info: "2"}[v]
	return s.paint(code, fmt.Sprintf("%-8s", strings.ToUpper(string(v))))
}

// print shows the differences that matter. Info is only counted.
func (r *report) print(w io.Writer, page string) error {
	st := styleFor(w)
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
		line("%s", st.bold(fmt.Sprintf("No difference that matters in %d requests", r.Requests)))
	} else {
		line("%s", st.bold(fmt.Sprintf("%d of %d requests behave differently", len(places), r.Requests)))
		line("")
		for _, f := range r.Findings {
			if f.Severity != finding.Info {
				line("  %-4s %s  %s", f.ID, st.severity(f.Severity), f.Request)
				line("       %s", f.Text())
			}
		}
	}
	line("")
	if len(r.Accepted) > 0 {
		line("%d accepted", len(r.Accepted))
	}
	for _, a := range r.Unused {
		line("no longer needed in accepted.yaml: %s %s", a.Request, a.Change)
	}
	if n := len(r.Unstable); n > 0 {
		line("%d unstable, not seen in every run", n)
	}
	for _, warning := range r.Warnings {
		line("warning: %s", warning)
	}
	if info > 0 {
		line("%d harmless changes, see \"effectdiff show\"", info)
	}
	if matters {
		line("Details: effectdiff show %s", r.Findings[0].ID)
	}
	line("Report:  %s", page)
	_, err := io.WriteString(w, strings.TrimRight(b.String(), "\n")+"\n")
	return err
}

// printAll lists everything, printOne explains one finding.
func (r *report) printAll(w io.Writer) error {
	st := styleFor(w)
	for _, group := range []struct {
		title string
		list  []finding.Finding
	}{{"", r.Findings}, {"accepted", r.Accepted}, {"unstable, not seen in every run", r.Unstable}} {
		if group.title != "" && len(group.list) > 0 {
			_, _ = fmt.Fprintf(w, "\n%s\n", group.title)
		}
		for _, f := range group.list {
			if _, err := fmt.Fprintf(w, "  %-4s %s  %s\n       %s\n", cmp.Or(f.ID, "-"), st.severity(f.Severity), f.Request, f.Text()); err != nil {
				return err
			}
		}
	}
	if len(r.Findings)+len(r.Accepted)+len(r.Unstable) == 0 {
		_, err := fmt.Fprintln(w, "The last run found no difference")
		return err
	}
	return nil
}

func (r *report) printOne(w io.Writer, f finding.Finding) error {
	st := styleFor(w)
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s  %s\n", f.ID, st.severity(f.Severity), st.bold(f.Request))
	if f.Step > 0 {
		fmt.Fprintf(&b, "%s, request %d\n", f.Scenario, f.Step)
	}
	fmt.Fprintf(&b, "\n  %s\n", f.Text())
	for _, step := range r.Steps {
		if step.Scenario != f.Scenario || step.Step != f.Step {
			continue
		}
		b.WriteString("\nbase\n")
		for _, row := range step.Rows {
			writeSide(&b, st, row, row.Base, row.BaseNote, row.BaseCount)
		}
		fmt.Fprintf(&b, "    status %s\n\nhead\n", step.Base)
		for _, row := range step.Rows {
			writeSide(&b, st, row, row.Head, row.HeadNote, row.HeadCount)
		}
		fmt.Fprintf(&b, "    status %s\n", cmp.Or(step.Head, "not reached"))
	}
	fmt.Fprintf(&b, "\nIntended? effectdiff accept %s --reason \"...\"\n", f.ID)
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
