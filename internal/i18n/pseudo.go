package i18n

import (
	"reflect"
	"regexp"
	"strings"
)

var (
	places   = regexp.MustCompile(`\{\{[^}]*\}\}|\{[a-z]+\}`)
	accented = strings.NewReplacer("a", "á", "e", "é", "i", "í", "o", "ó", "u", "ú", "A", "Á", "E", "É", "I", "Í", "O", "Ó", "U", "Ú")
)

// mark accents the text outside the places and puts brackets around every line.
func mark(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var b strings.Builder
		last := 0
		for _, p := range places.FindAllStringIndex(line, -1) {
			b.WriteString(accented.Replace(line[last:p[0]]) + line[p[0]:p[1]])
			last = p[1]
		}
		b.WriteString(accented.Replace(line[last:]))
		lines[i] = "⟦" + b.String() + "⟧"
	}
	return strings.Join(lines, "\n")
}

// pseudo derives the marked language from English. Flag usages keep the word in
// backquotes, it names the argument.
func pseudo(m Messages) *Messages {
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Struct:
			for i := range v.NumField() {
				walk(v.Field(i))
			}
		case reflect.String:
			if v.Type() == reflect.TypeFor[string]() && v.String() != "" {
				parts := strings.Split(v.String(), "`")
				for i := 0; i < len(parts); i += 2 {
					parts[i] = accented.Replace(parts[i])
				}
				if len(parts) == 1 {
					v.SetString(mark(v.String()))
				} else {
					v.SetString("⟦" + strings.Join(parts, "`") + "⟧")
				}
			}
		}
	}
	walk(reflect.ValueOf(&m).Elem())
	m.Lang = Pseudo
	return &m
}
