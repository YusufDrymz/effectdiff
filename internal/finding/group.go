package finding

import (
	"regexp"
	"slices"
	"strings"
)

// Group is a set of findings that show the same change. One wrong total can
// turn up in the database, in two responses and in a list.
type Group struct {
	Severity Severity `json:"severity"`
	Findings []string `json:"findings"` // IDs, the first one stands for all
}

var word = regexp.MustCompile(`\w+`)

// name is the subject without the place, "$.items[].total" and "orders.total" are both "total".
func (f Finding) name() string {
	words := word.FindAllString(f.Subject, -1)
	if len(words) == 0 {
		return ""
	}
	return words[len(words)-1]
}

func (f Finding) groupKey() string {
	switch f.Kind {
	case Value, WriteValue, CallValue:
		return strings.Join([]string{"value", f.name(), strings.Trim(f.Base, `"`), strings.Trim(f.Head, `"`)}, "\x00")
	case FieldNull, FieldMissing, FieldType, FieldNew:
		return string(f.Kind) + "\x00" + f.name() // every record has another value
	case ListLength, ListOrder:
		return string(f.Kind) + "\x00" + f.Subject + "\x00" + f.Request
	case Identity, Repeated, QueryError, CallLost, CallNew:
		return string(f.Kind) + "\x00" + f.Subject
	}
	return strings.Join([]string{string(f.Kind), f.Subject, f.Base, f.Head}, "\x00")
}

// GroupAll puts findings together, in the order they come. Harmless ones are
// left out.
func GroupAll(all []Finding) []Group {
	out := []Group{}
	index := map[string]int{}
	rank := []Severity{Breaking, Warning}
	for _, f := range all {
		if f.Severity == Info {
			continue
		}
		key := f.groupKey()
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			out = append(out, Group{Severity: f.Severity})
		}
		if slices.Index(rank, f.Severity) < slices.Index(rank, out[i].Severity) {
			out[i].Severity = f.Severity
		}
		out[i].Findings = append(out[i].Findings, f.ID)
	}
	return out
}
