// Package hint turns common failures into advice.
package hint

import (
	"regexp"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

type rule struct {
	pattern *regexp.Regexp
	advice  func(i18n.HintText) string // {name} is the first group of the pattern
}

var rules = []rule{
	{regexp.MustCompile(`(?i)cannot connect to the docker daemon|docker daemon is not running|failed to connect to the docker API|docker_engine`), func(t i18n.HintText) string { return t.DockerStopped }},
	{regexp.MustCompile(`exec: "docker": executable file not found`), func(t i18n.HintText) string { return t.DockerMissing }},
	{regexp.MustCompile(`(?i)server (does not support SSL|refused TLS connection)|SSL is not enabled on the server|The server does not support SSL`), func(t i18n.HintText) string { return t.TLS }},
	{regexp.MustCompile(`pattern (\S+): no matching files found`), func(t i18n.HintText) string { return t.Embed }},
	{regexp.MustCompile(`(?i)relation "([^"]+)" does not exist`), func(t i18n.HintText) string { return t.NoTable }},
	{regexp.MustCompile(`(?i)(?:relation|type|table) "([^"]+)" already exists`), func(t i18n.HintText) string { return t.TableExists }},
	{regexp.MustCompile(`(?i)extension "([^"]+)" is not available`), func(t i18n.HintText) string { return t.Extension }},
	{regexp.MustCompile(`(?i)Cannot find module '([^']+)'`), func(t i18n.HintText) string { return t.NodeModule }},
	{regexp.MustCompile(`ModuleNotFoundError: No module named '([^']+)'`), func(t i18n.HintText) string { return t.PythonModule }},
	{regexp.MustCompile(`(?m)^sh: (?:line \d+: |\d+: )?([^\s:]+): (?:command )?not found`), func(t i18n.HintText) string { return t.Command }},
	{regexp.MustCompile(`(?i)address already in use`), func(t i18n.HintText) string { return t.FixedPort }},
	{regexp.MustCompile(`has to listen on \$PORT`), func(t i18n.HintText) string { return t.PassPort }},
	{regexp.MustCompile(`(?i)redis[^\n]*connection refused|:6379[^\n]*refused|ECONNREFUSED[^\n]*:6379`), func(t i18n.HintText) string { return t.Redis }},
	{regexp.MustCompile(`too shallow`), func(t i18n.HintText) string { return t.Shallow }},
	{regexp.MustCompile(`cannot tell the default branch`), func(t i18n.HintText) string { return t.DefaultBranch }},
	{regexp.MustCompile(`not a git repository`), func(t i18n.HintText) string { return t.NotGit }},
}

// For returns advice for the text of an error, empty if there is none.
func For(text string) string {
	t := i18n.T().Hint
	if name := MissingVariable(text); name != "" {
		return i18n.F(t.Variable, "name", name)
	}
	for _, r := range rules {
		if m := r.pattern.FindStringSubmatch(text); m != nil {
			name := ""
			if len(m) > 1 {
				name = m[1]
			}
			return i18n.F(r.advice(t), "name", name)
		}
	}
	return ""
}

var missing = []*regexp.Regexp{
	regexp.MustCompile(`\b([A-Z][A-Z0-9]*_[A-Z0-9_]+)["'` + "`" + `]?(?: environment variable| env var)?(?: is| must be|:| not| cannot be|=)*[^\n]{0,20}?\b(?i:required|missing|not set|unset|empty|undefined|must be set|not defined)`),
	regexp.MustCompile(`(?i:missing|required|undefined|unset|set|must set|need)(?i: required| the)?(?i: environment| env)?(?i: variable| var)?s?:? ["'` + "`" + `]?([A-Z][A-Z0-9]*_[A-Z0-9_]+)`),
	regexp.MustCompile(`KeyError: '([A-Z][A-Z0-9_]+)'`),
}

// MissingVariable finds the environment variable a service complains about.
func MissingVariable(text string) string {
	for _, line := range strings.Split(text, "\n") {
		for _, p := range missing {
			if m := p.FindStringSubmatch(line); m != nil {
				return m[1]
			}
		}
	}
	return ""
}
