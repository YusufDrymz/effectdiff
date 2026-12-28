package compare

import (
	"regexp"
	"strings"
)

var (
	// An IN list or a bulk INSERT can have hundreds of values.
	manyValues = regexp.MustCompile(`((?:\$\d+|\?), ?)(?:(?:\$\d+|\?), ?){6,}(\$\d+|\?)`)
	manyGroups = regexp.MustCompile(`(\([^()]*\), ?)(?:\((?:(?:\$\d+|\?|…)(?:, ?)?)+\), ?)+\((?:(?:\$\d+|\?|…)(?:, ?)?)+\)`)
)

// display returns a statement as its author wrote it, on one line. Literals
// become "?", they can be somebody's data and results are written to disk.
func display(d dialect, sql string) string {
	tokens, spans := scan(d, sql)
	var b strings.Builder
	for i, t := range tokens {
		if t == (token{symbol, ";"}) && i == len(tokens)-1 {
			break
		}
		if i > 0 && spans[i].from > spans[i-1].to {
			b.WriteByte(' ')
		}
		if t.kind == number || t.kind == text {
			b.WriteByte('?')
		} else {
			b.WriteString(sql[spans[i].from:spans[i].to])
		}
	}
	out := strings.NewReplacer("( ", "(", " )", ")").Replace(b.String())
	out = manyValues.ReplaceAllString(out, "${1}…, ${2}")
	out = manyGroups.ReplaceAllString(out, "${1}…")
	const limit = 2000
	if r := []rune(out); len(r) > limit {
		out = string(r[:limit]) + "…"
	}
	return out
}
