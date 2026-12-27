package config

import (
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/YusufDrymz/effectdiff/internal/strictyaml"
)

// PortVar is replaced with the port the service has to listen on.
const PortVar = "service.port"

var placeholder = regexp.MustCompile(`\{\{\s*(.*?)\s*\}\}`)

// Expand replaces every {{ name }} in s.
func Expand(s string, vars map[string]string) (string, error) {
	var err error
	out := placeholder.ReplaceAllStringFunc(s, func(m string) string {
		name := placeholder.FindStringSubmatch(m)[1]
		value, ok := vars[name]
		if !ok && err == nil {
			err = fmt.Errorf("unknown variable %q%s", name, strictyaml.Suggest(name, slices.Collect(maps.Keys(vars))))
		}
		return value
	})
	return out, err
}
