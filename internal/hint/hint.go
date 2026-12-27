// Package hint turns common failures into advice.
package hint

import (
	"fmt"
	"regexp"
	"strings"
)

type rule struct {
	pattern *regexp.Regexp
	advice  string // $1 is the first group of the pattern
}

var rules = []rule{
	{regexp.MustCompile(`(?i)cannot connect to the docker daemon|docker daemon is not running|failed to connect to the docker API|docker_engine`), "Docker is not running. Start it and try again."},
	{regexp.MustCompile(`exec: "docker": executable file not found`), "The docker command is missing. Dependencies such as PostgreSQL run in Docker."},
	{regexp.MustCompile(`(?i)server (does not support SSL|refused TLS connection)|SSL is not enabled on the server|The server does not support SSL`), `The service insists on an encrypted database connection. Turn that off for the test, for example with "sslmode=disable" or DB_SSL=false in "env".`},
	{regexp.MustCompile(`pattern (\S+): no matching files found`), `"go:embed $1" needs files that are not in git. Create them in "build", an empty placeholder is often enough.`},
	{regexp.MustCompile(`(?i)relation "([^"]+)" does not exist`), `The table $1 is missing. Create the schema in "setup" of the database.`},
	{regexp.MustCompile(`(?i)(?:relation|type|table) "([^"]+)" already exists`), `$1 is created twice. If the service migrates by itself when it starts, remove the migration from "setup".`},
	{regexp.MustCompile(`(?i)extension "([^"]+)" is not available`), `The PostgreSQL image has no extension $1. Set "image" to one that has it, for example postgis/postgis or pgvector/pgvector.`},
	{regexp.MustCompile(`(?i)Cannot find module '([^']+)'`), `The package $1 is not installed. Checkouts have no node_modules, so install it in "build", for example with "npm ci".`},
	{regexp.MustCompile(`ModuleNotFoundError: No module named '([^']+)'`), `The package $1 is not installed. Checkouts have no virtual environment, so create it in "build".`},
	{regexp.MustCompile(`(?m)^sh: (?:line \d+: |\d+: )?([^\s:]+): (?:command )?not found`), "The command $1 is not installed on this machine."},
	{regexp.MustCompile(`(?i)address already in use`), "The service opens a fixed port. It has to listen on $$PORT or {{ service.port }}, both versions run at the same time."},
	{regexp.MustCompile(`has to listen on \$PORT`), `Pass the port in "start" or "env", for example HTTP_ADDR: ":{{ service.port }}".`},
	{regexp.MustCompile(`(?i)redis[^\n]*connection refused|:6379[^\n]*refused|ECONNREFUSED[^\n]*:6379`), "The service needs Redis, which effectdiff does not provide yet. Point it to one that is running."},
	{regexp.MustCompile(`too shallow`), "In GitHub Actions, set fetch-depth: 0 for actions/checkout."},
	{regexp.MustCompile(`cannot tell the default branch`), "Pass the branch to compare with, for example --base develop."},
	{regexp.MustCompile(`not a git repository`), "effectdiff compares two commits. Run it inside a git repository."},
}

// For returns advice for the text of an error, empty if there is none.
func For(text string) string {
	if name := MissingVariable(text); name != "" {
		return fmt.Sprintf(`The service needs the environment variable %s. Set it in "env".`, name)
	}
	for _, r := range rules {
		if m := r.pattern.FindStringSubmatchIndex(text); m != nil {
			return string(r.pattern.ExpandString(nil, r.advice, text, m))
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
