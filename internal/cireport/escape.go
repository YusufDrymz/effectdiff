package cireport

import (
	"fmt"
	"strings"
	"unicode"
)

// split is an empty element. It cuts the text in two for GitHub, which would
// otherwise turn addresses into links even when their characters are escaped.
const split = "<span></span>"

// code shows an untrusted value as literal text, cut after limit characters.
//
// A backtick span cannot hold every value and still parses "|" in a table, so
// this is a <code> element with all punctuation as character references. That
// leaves Markdown nothing to parse, and GitHub and GitLab do not look for
// mentions or issue numbers inside code.
func code(value string, limit int) string {
	var b strings.Builder
	b.WriteString("<code>")
	n, before := 0, ""
	for _, r := range value {
		if n == limit {
			b.WriteString("…")
			break
		}
		n++
		switch {
		case r == '\n':
			b.WriteString("↵")
		case r == '\t':
			b.WriteByte(' ')
		// Control characters and those that reorder text are spelled out.
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029':
			fmt.Fprintf(&b, "\\u%04x", r)
		case r < unicode.MaxASCII && (unicode.IsPunct(r) || unicode.IsSymbol(r)):
			if r == '.' && strings.HasSuffix(before, "www") {
				b.WriteString(split)
			}
			fmt.Fprintf(&b, "&#%d;", r)
			if r == ':' || r == '@' {
				b.WriteString(split)
			}
		default:
			b.WriteRune(r)
		}
		if len(before) >= 3 {
			before = before[len(before)-3:]
		}
		before += strings.ToLower(string(r))
	}
	b.WriteString("</code>")
	return b.String()
}
