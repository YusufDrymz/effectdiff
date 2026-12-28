package respwire

import (
	"regexp"
	"strings"
)

const placeholder = "{id}"

var (
	uuid   = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	part   = regexp.MustCompile(`[^:/|.{}]+`)
	inner  = regexp.MustCompile(`[^-_]+`)
	number = regexp.MustCompile(`^[0-9]+$`)
	hexed  = regexp.MustCompile(`^[0-9a-fA-F]{8,}$`)
	base64 = regexp.MustCompile(`^[A-Za-z0-9+=_-]{16,}$`)
)

// Pattern replaces what differs from run to run in a key, so that
// "user:42:cart" and "user:7:cart" are both "user:{id}:cart".
func Pattern(key string) string {
	key = uuid.ReplaceAllLiteralString(key, placeholder)
	return part.ReplaceAllStringFunc(key, func(s string) string {
		if variable(s) {
			return placeholder
		}
		return inner.ReplaceAllStringFunc(s, func(w string) string {
			if variable(w) {
				return placeholder
			}
			return w
		})
	})
}

func variable(s string) bool {
	if number.MatchString(s) {
		return true
	}
	digits := 0
	for _, c := range s {
		if c >= '0' && c <= '9' {
			digits++
		}
	}
	if hexed.MatchString(s) {
		// "deadbeef" is a word, a long run of hex is not.
		return digits > 0 || len(s) >= 16
	}
	if !base64.MatchString(s) || digits == 0 {
		return false
	}
	// Tokens mix cases, or have many digits and no words in them.
	mixed := strings.ToLower(s) != s && strings.ToUpper(s) != s
	return mixed && len(s) >= 20 || digits >= 4 && !strings.ContainsAny(s, "-_")
}
