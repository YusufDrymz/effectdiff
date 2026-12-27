package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/finding"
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
	Evidence []evidence        `json:"evidence"`
}

// evidence is what both versions did for a request with findings.
type evidence struct {
	Scenario string   `json:"scenario"`
	Step     int      `json:"step"`
	Base     []string `json:"base"`
	Head     []string `json:"head"`
}

// state is the directory next to the config with the last result and the
// accepted differences.
type state string

func stateOf(configFile string) state {
	return state(filepath.Join(filepath.Dir(configFile), ".effectdiff"))
}

func (s state) accepted() string { return filepath.Join(string(s), "accepted.yaml") }

func (s state) prepare() error {
	if err := os.MkdirAll(string(s), 0o755); err != nil {
		return err
	}
	ignore := filepath.Join(string(s), ".gitignore")
	if _, err := os.Stat(ignore); err == nil {
		return nil
	}
	return os.WriteFile(ignore, []byte("*\n!.gitignore\n!accepted.yaml\n"), 0o644)
}

func (s state) save(r *report) error {
	if err := s.prepare(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(string(s), "last.json"), data, 0o600)
}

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
func (r *report) print(w io.Writer) error {
	st := styleFor(w)
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	type place struct {
		scenario string
		step     int
	}
	places := map[place]bool{}
	info := 0
	for _, f := range r.Findings {
		if f.Severity == finding.Info {
			info++
			continue
		}
		places[place{f.Scenario, f.Step}] = true
	}
	if len(places) == 0 {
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
	if len(places) > 0 {
		line("Details: effectdiff show %s", r.Findings[0].ID)
	}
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
	fmt.Fprintf(&b, "%s %s  %s\n%s, request %d\n\n  %s\n", f.ID, st.severity(f.Severity), st.bold(f.Request), f.Scenario, f.Step, f.Text())
	for _, e := range r.Evidence {
		if e.Scenario != f.Scenario || e.Step != f.Step {
			continue
		}
		for _, side := range []struct {
			name         string
			lines, other []string
		}{{"base", e.Base, e.Head}, {"head", e.Head, e.Base}} {
			fmt.Fprintf(&b, "\n%s\n", side.name)
			left := slices.Clone(side.other)
			for _, l := range side.lines {
				mark, text := "  ", st.dim(l)
				if i := slices.Index(left, l); i >= 0 {
					left = slices.Delete(left, i, i+1)
				} else {
					mark, text = "> ", l // only on this side
				}
				b.WriteString("  " + mark + text + "\n")
			}
		}
	}
	fmt.Fprintf(&b, "\nIntended? effectdiff accept %s --reason \"...\"\n", f.ID)
	_, err := io.WriteString(w, b.String())
	return err
}
