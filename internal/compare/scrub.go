package compare

import "strings"

// scrub hides the secrets inside a value. The subject of a finding only tells
// about the value itself, not about what an object or a list carries with it.
func scrub(s string) string {
	body, prefix := s, ""
	for _, t := range []string{"object ", "list ", "string "} { // as in "has another type"
		if rest, ok := strings.CutPrefix(s, t); ok {
			body, prefix = rest, t
		}
	}
	if body == "" || !strings.ContainsRune(`{["`, rune(body[0])) {
		return s
	}
	v, ok := parseJSON([]byte(body))
	if !ok {
		return s
	}
	if clean, changed := scrubValue(v); changed {
		return prefix + show(clean)
	}
	return s
}

func scrubValue(v any) (any, bool) {
	changed := false
	switch v := v.(type) {
	case map[string]any:
		for key, e := range v {
			if sensitive.MatchString(key) && e != nil && e != "" {
				v[key], changed = "(hidden)", true
			} else if clean, ok := scrubValue(e); ok {
				v[key], changed = clean, true
			}
		}
	case []any:
		for i, e := range v {
			if clean, ok := scrubValue(e); ok {
				v[i], changed = clean, true
			}
		}
	case string:
		// JSON that travels as a string.
		if clean := scrub(v); clean != v {
			return clean, true
		}
	}
	return v, changed
}
