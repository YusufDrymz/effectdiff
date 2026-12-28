package i18n

import (
	"fmt"
	"strings"
)

// F fills the named places of a message, "{name}", from pairs of name and value.
func F(message string, pairs ...any) string {
	if len(pairs) == 0 {
		return message
	}
	old := make([]string, 0, len(pairs))
	for i := 0; i+1 < len(pairs); i += 2 {
		old = append(old, "{"+fmt.Sprint(pairs[i])+"}", fmt.Sprint(pairs[i+1]))
	}
	// One pass, so braces in a value stay as they are.
	return strings.NewReplacer(old...).Replace(message)
}

// Plural holds the forms of a message with a number, "{n}" in the text.
// Languages without a singular only use Other.
type Plural struct{ One, Other string }

// one follows the CLDR plural rules of the seven languages for whole numbers.
// The "many" form of es and pt-BR, for exact millions, falls back to Other as
// on the report page.
func (l Lang) one(n int) bool {
	switch l {
	case ZHCN, JA:
		return false
	case PTBR:
		return n == 0 || n == 1
	}
	return n == 1
}

// N fills the form that fits n.
func (m *Messages) N(p Plural, n int, pairs ...any) string {
	form := p.Other
	if m.Lang.one(n) && p.One != "" {
		form = p.One
	}
	return F(form, append([]any{"n", n}, pairs...)...)
}

// wide are the East Asian ranges that take two columns in a terminal.
var wide = [][2]rune{
	{0x1100, 0x115F}, {0x2E80, 0x303E}, {0x3041, 0x33FF}, {0x3400, 0x4DBF}, {0x4E00, 0x9FFF}, {0xA000, 0xA4CF},
	{0xAC00, 0xD7A3}, {0xF900, 0xFAFF}, {0xFE30, 0xFE4F}, {0xFF00, 0xFF60}, {0xFFE0, 0xFFE6}, {0x20000, 0x3FFFD},
}

// Width is the number of columns a terminal needs for s.
func Width(s string) int {
	n := 0
	for _, r := range s {
		n++
		for _, w := range wide {
			if r >= w[0] && r <= w[1] {
				n++
				break
			}
		}
	}
	return n
}

// Pad fills s with spaces up to a number of columns, "%-8s" counts characters.
func Pad(s string, columns int) string {
	return s + strings.Repeat(" ", max(0, columns-Width(s)))
}
