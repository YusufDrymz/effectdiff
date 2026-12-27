package project

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/YusufDrymz/effectdiff/internal/config"
)

// Choice is one combination of the candidates.
type Choice struct {
	Start string
	Setup []config.Step
	Ready string
	Extra []Var // variables that turned out to be needed
}

// ScenarioDir is where scenarios go, next to the config.
const ScenarioDir = "effectdiff"

// Render writes the config file for a choice.
func (p *Project) Render(c Choice) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("service:")
	if p.Dockerfile != "" {
		line("  dockerfile: %s", scalar(p.Dockerfile))
		line("  port: %d", p.Port)
	} else {
		line("  build: %s", scalar(p.Build))
		line("  start: %s", scalar(c.Start))
	}
	if c.Ready != "" {
		line("  ready: %s", scalar(c.Ready))
	}
	if len(p.Env)+len(c.Extra) > 0 {
		line("  env:")
		for _, v := range append(append([]Var{}, p.Env...), c.Extra...) {
			comment := ""
			if v.Comment != "" {
				comment = " # " + v.Comment
			}
			line("    %s: %s%s", v.Name, scalar(v.Value), comment)
		}
	}
	if db := p.Postgres; db != nil {
		line("\ndependencies:\n  postgres.main:")
		switch {
		case db.Image != "":
			line("    image: %s", scalar(db.Image))
		case db.Guessed:
			line("    version: %s # use the version you run in production", scalar(db.Version))
		default:
			line("    version: %s", scalar(db.Version))
		}
		if len(c.Setup) > 0 {
			line("    setup:")
			for _, s := range c.Setup {
				if s.SQL != "" {
					line("      - sql: %s", scalar(s.SQL))
				} else {
					line("      - %s", scalar(s.Run))
				}
			}
		}
	}
	line("\nscenarios:\n  - %s/*.yaml", ScenarioDir)
	return b.String()
}

// RenderScenario writes a first scenario that reads routes.
func RenderScenario(routes []string) string {
	var b strings.Builder
	b.WriteString("name: smoke test\nsteps:\n")
	for _, r := range routes {
		fmt.Fprintf(&b, "  - request: %s\n", scalar("GET "+r))
	}
	return b.String()
}

func scalar(s string) string {
	if strings.HasPrefix(s, "{{") || strings.HasPrefix(s, ":") {
		return `"` + s + `"`
	}
	data, err := yaml.Marshal(s)
	if err != nil || strings.Contains(strings.TrimSpace(string(data)), "\n") {
		return fmt.Sprintf("%q", s)
	}
	return strings.TrimSpace(string(data))
}
