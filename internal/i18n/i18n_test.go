package i18n

import (
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// texts lists every string of a catalog by its path.
func texts(m *Messages) map[string]string {
	out := map[string]string{}
	var walk func(path string, v reflect.Value)
	walk = func(path string, v reflect.Value) {
		if v.Kind() == reflect.Struct {
			for i := range v.NumField() {
				walk(path+"."+v.Type().Field(i).Name, v.Field(i))
			}
		} else if v.Type() == reflect.TypeFor[string]() {
			out[path] = v.String()
		}
	}
	walk("", reflect.ValueOf(*m))
	return out
}

var (
	named  = regexp.MustCompile(`\{\{[^}]*\}\}|\{[a-z]+\}|\$[A-Z_]+|--[a-z]+`)
	quoted = regexp.MustCompile("`[a-z]+`")
)

func found(p *regexp.Regexp, s string) []string {
	out := p.FindAllString(s, -1)
	slices.Sort(out)
	return slices.Compact(out)
}

func TestEveryLanguageHasEveryText(t *testing.T) {
	want := texts(&en)
	for _, l := range Languages {
		m := For(l)
		if m.Lang != l {
			t.Errorf("%s: catalog says %s", l, m.Lang)
		}
		for key, got := range texts(m) {
			switch {
			case got == "":
				t.Errorf("%s%s is missing", l, key)
			case !slices.Equal(found(named, got), found(named, want[key])):
				t.Errorf("%s%s: %v, want %v", l, key, found(named, got), found(named, want[key]))
			case !slices.Equal(found(quoted, got), found(quoted, want[key])):
				t.Errorf("%s%s: argument name %v, want %v", l, key, found(quoted, got), found(quoted, want[key]))
			case strings.Contains(got, "—"):
				t.Errorf("%s%s has an em dash", l, key)
			}
		}
	}
}

var command = regexp.MustCompile(`(?m)^  [a-z]+ `)

func TestUsageNamesTheSameCommands(t *testing.T) {
	for _, l := range Languages {
		if got, want := command.FindAllString(For(l).Usage.Main, -1), command.FindAllString(en.Usage.Main, -1); !slices.Equal(got, want) {
			t.Errorf("%s: commands %q, want %q", l, got, want)
		}
	}
}

// Fixed texts have to fit a terminal of 80 columns. Flag descriptions and
// advice are long sentences in English too and may wrap.
func TestSummaryAndHelpFit80Columns(t *testing.T) {
	for _, l := range Languages {
		m := For(l)
		u := m.Usage
		blocks := []string{u.Main, u.Run, u.Show, u.Accept, u.Record, u.Import, u.Report, u.Trace}
		for _, p := range []Plural{m.Run.NoDifference, m.Run.Differ, m.Run.Accepted, m.Run.Unstable, m.Run.HarmlessCount} {
			blocks = append(blocks, m.N(p, 1, "different", 1), m.N(p, 999, "different", 999))
		}
		blocks = append(blocks, F(m.Show.Intended, "id", "F12"), m.Show.NoResult)
		for _, b := range blocks {
			for line := range strings.SplitSeq(b, "\n") {
				// English help is kept as it was, some lines are two longer.
				if Width(line) > 80 && (l != EN || Width(line) > 82) {
					t.Errorf("%s: %d columns: %s", l, Width(line), line)
				}
			}
		}
	}
}

func TestChoose(t *testing.T) {
	tests := []struct {
		flag     string
		env      map[string]string
		want     Lang
		explicit bool
		fails    bool
	}{
		{want: EN},
		{flag: "tr", env: map[string]string{"EFFECTDIFF_LANG": "de"}, want: TR, explicit: true},
		{flag: "PT_br", want: PTBR, explicit: true},
		{flag: "zh", want: ZHCN, explicit: true},
		{flag: "en-XA", want: Pseudo, explicit: true},
		{flag: "xx", want: EN, fails: true},
		{env: map[string]string{"EFFECTDIFF_LANG": "de", "LANG": "tr_TR.UTF-8"}, want: DE, explicit: true},
		{env: map[string]string{"EFFECTDIFF_LANG": "xx", "LANG": "tr_TR.UTF-8"}, want: TR},
		{env: map[string]string{"LANG": "pt_PT.UTF-8"}, want: PTBR},
		{env: map[string]string{"LC_ALL": "C", "LANG": "tr_TR.UTF-8"}, want: EN},
		{env: map[string]string{"LC_MESSAGES": "ja_JP.UTF-8", "LANG": "es_ES"}, want: JA},
		{env: map[string]string{"LANG": "fr_FR.UTF-8"}, want: EN},
		{env: map[string]string{"CI": "true", "LANG": "tr_TR.UTF-8"}, want: EN},
		{env: map[string]string{"CI": "true", "EFFECTDIFF_LANG": "tr"}, want: TR, explicit: true},
		{flag: "es", env: map[string]string{"CI": "true"}, want: ES, explicit: true},
	}
	for _, tt := range tests {
		l, explicit, err := Choose(tt.flag, func(k string) string { return tt.env[k] })
		if l != tt.want || explicit != tt.explicit || (err != nil) != tt.fails {
			t.Errorf("Choose(%q, %v) = %s, %v, %v", tt.flag, tt.env, l, explicit, err)
		}
	}
}

func TestPlural(t *testing.T) {
	p := Plural{"one {n}", "other {n}"}
	tests := []struct {
		lang Lang
		n    int
		want string
	}{
		{EN, 0, "other 0"}, {EN, 1, "one 1"}, {EN, 2, "other 2"}, {TR, 1, "one 1"}, {DE, 21, "other 21"},
		{ES, 0, "other 0"}, {PTBR, 0, "one 0"}, {PTBR, 2, "other 2"}, {ZHCN, 1, "other 1"}, {JA, 1, "other 1"},
	}
	for _, tt := range tests {
		if got := For(tt.lang).N(p, tt.n); got != tt.want {
			t.Errorf("%s %d: %q, want %q", tt.lang, tt.n, got, tt.want)
		}
	}
}

func TestFormat(t *testing.T) {
	if got := F("{a} {{ service.port }} {b}", "a", "{b}", "b", 2); got != "{b} {{ service.port }} 2" {
		t.Error(got)
	}
	if got := Pad("警告", 6) + "|"; got != "警告  |" || Width("DİKKAT") != 6 {
		t.Errorf("%q", got)
	}
}

func TestPseudoMarksEveryLine(t *testing.T) {
	for key, text := range texts(For(Pseudo)) {
		if key == ".Lang" {
			continue
		}
		for line := range strings.SplitSeq(text, "\n") {
			if strings.TrimSpace(line) != "" && !strings.ContainsAny(line, "⟦⟧") {
				t.Errorf("%s: %q", key, line)
			}
		}
	}
}
