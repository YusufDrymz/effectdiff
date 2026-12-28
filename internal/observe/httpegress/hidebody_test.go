package httpegress

import (
	"regexp"
	"strings"
	"testing"
)

func TestMentionsSecret(t *testing.T) {
	// What the expressions find has to pass the check in front of them.
	for _, name := range []string{"password", "PASSWD", "client_secret", "apikey", "Api-Key", "api_key", "csrfToken",
		"credentials", "sessionid", "pa\u017f\u017fword", "to\u212aen"} {
		for re, text := range map[*regexp.Regexp]string{pairs: "a=1 " + name + "=PLANTED", elements: "<" + name + ">PLANTED</" + name + ">"} {
			if !re.MatchString(text) {
				t.Errorf("%q is not found by %s", text, re)
			}
			if !mentionsSecret(text) {
				t.Errorf("%q is not looked at", text)
			}
			if out := (&hider{}).lines("first\n" + text); strings.Contains(out, "PLANTED") {
				t.Errorf("%q is not hidden", out)
			}
		}
	}
	if mentionsSecret("a key, a pass and an api") {
		t.Error("ordinary text is searched")
	}
}

func BenchmarkLargeText(b *testing.B) {
	s := strings.Repeat("hello there, some text ", 2<<20/23)
	b.SetBytes(int64(len(s)))
	for b.Loop() {
		(&hider{}).lines(s)
	}
}
