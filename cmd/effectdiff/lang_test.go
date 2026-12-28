package main

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

// The tests expect English whatever the locale of the machine is. A process
// that stands in for effectdiff keeps the environment its test gave it.
func init() {
	if os.Getenv("EFFECTDIFF_TEST_MAIN") == "" {
		_ = os.Setenv("EFFECTDIFF_LANG", "en")
	}
}

func TestTakeLang(t *testing.T) {
	tests := []struct {
		args, rest string
		value      string
		missing    bool
	}{
		{args: "run a.yaml", rest: "run a.yaml"},
		{args: "--lang tr run", rest: "run", value: "tr"},
		{args: "run --lang=pt-BR a.yaml", rest: "run a.yaml", value: "pt-BR"},
		{args: "run -- test --lang de", rest: "run -- test --lang de"},
		{args: "run --lang", rest: "run", missing: true},
	}
	for _, tt := range tests {
		rest, value, missing := takeLang(strings.Fields(tt.args))
		if !slices.Equal(rest, strings.Fields(tt.rest)) || value != tt.value || missing != tt.missing {
			t.Errorf("%q: %q, %q, %v", tt.args, rest, value, missing)
		}
	}
}

// unmarked returns the lines that are not from the catalog and not data either.
func unmarked(output string, data ...string) (out []string) {
	for line := range strings.SplitSeq(output, "\n") {
		text := strings.TrimSpace(line)
		if text == "" || strings.ContainsAny(line, "⟦⟧") {
			continue
		}
		if !slices.ContainsFunc(data, func(prefix string) bool { return strings.HasPrefix(text, prefix) }) {
			out = append(out, line)
		}
	}
	return out
}

func TestHelpInEveryLanguage(t *testing.T) {
	commands := []string{"help", "init", "doctor", "run", "record", "import", "show", "accept", "report", "trace", "up", "version"}
	for _, lang := range append(slices.Clone(i18n.Languages), i18n.Pseudo) {
		for _, command := range commands {
			args := []string{"--lang", string(lang), command}
			if command != "help" {
				args = append(args, "-h")
			}
			var stdout, stderr bytes.Buffer
			run(t.Context(), args, &stdout, &stderr)
			output := stdout.String() + stderr.String()
			if lang == i18n.Pseudo {
				// "-" starts the name of a flag.
				if lines := unmarked(output, "-"); len(lines) > 0 {
					t.Errorf("%s: not marked: %q", command, lines)
				}
			}
			if lang != i18n.EN && strings.Contains(output, "(default ") {
				t.Errorf("%s %s: %s", lang, command, output)
			}
		}
	}
	i18n.Use(i18n.EN, false)
}
