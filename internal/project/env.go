package project

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Variables ending like this carry credentials. They get a harmless value, so
// that a real one from the user's shell never reaches the test.
var (
	secret    = regexp.MustCompile(`(API_?KEY|TOKEN|SECRET|PASSWORD|PASSWD|PRIVATE_KEY|ACCESS_KEY(_ID)?|CREDENTIALS|WEBHOOK_URL|SMTP_HOST|SMTP_USER(NAME)?|SENTRY_DSN)$`)
	ownSecret = regexp.MustCompile(`(JWT|SESSION|COOKIE|CSRF|APP|AUTH|TOKEN|ENCRYPTION|SIGNING|HASH)[A-Z_]*(SECRET|KEY)$|^SECRET(_KEY)?$`)
	testOnly  = regexp.MustCompile(`(^|_)TEST(_|$)`)

	databaseURL = regexp.MustCompile(`(DATABASE|POSTGRES(QL)?|PG|DB)_?(URL|URI|DSN)$|_DATABASE_URL$|^DSN$`)
	databaseVar = regexp.MustCompile(`(?:^|_)(?:DB|DATABASE|POSTGRES|POSTGRESQL|PG)_?(HOST|HOSTNAME|SERVER|PORT|USER|USERNAME|PASSWORD|PASS|NAME|DATABASE|DB|SSL_?MODE)$`)
	listenAddr  = regexp.MustCompile(`(^|_)(HTTP|LISTEN|SERVER|BIND|API|APP|WEB)?_?(ADDR|ADDRESS|LISTEN)$`)
	listenPort  = regexp.MustCompile(`^(HTTP|LISTEN|SERVER|API|APP|WEB|SERVICE)_?PORT$`)
)

// Placeholder is a value for a variable whose meaning is unknown.
func Placeholder(name string) string {
	switch {
	case strings.HasSuffix(name, "URL") || strings.HasSuffix(name, "URI") || strings.HasSuffix(name, "ENDPOINT") || strings.HasSuffix(name, "ISSUER"):
		return "http://127.0.0.1:9" // nothing listens there
	case strings.HasSuffix(name, "EMAIL") || strings.HasSuffix(name, "FROM"):
		return "test@example.com"
	}
	return "effectdiff-test-value-0123456789abcdef"
}

// setEnv decides about the variables the service reads.
func (p *Project) setEnv(names []string, usesPostgres bool) {
	slices.Sort(names)
	add := func(name, value, comment string) { p.Env = append(p.Env, Var{name, value, comment}) }
	for _, name := range slices.Compact(names) {
		part := databaseVar.FindStringSubmatch(name)
		switch {
		case testOnly.MatchString(name) || name == "PORT":
		case usesPostgres && databaseURL.MatchString(name):
			add(name, "{{ postgres.main.url }}", "")
		case usesPostgres && part != nil:
			value := map[string]string{
				"HOST": "host", "HOSTNAME": "host", "SERVER": "host", "PORT": "port", "USER": "user", "USERNAME": "user",
				"PASSWORD": "password", "PASS": "password", "NAME": "database", "DATABASE": "database", "DB": "database",
			}[part[1]]
			if value == "" {
				add(name, "disable", "")
			} else {
				add(name, "{{ postgres.main."+value+" }}", "")
			}
		case listenPort.MatchString(name):
			add(name, "{{ service.port }}", "")
		case listenAddr.MatchString(name):
			add(name, ":{{ service.port }}", "")
		case ownSecret.MatchString(name):
			add(name, Placeholder(name), "")
		case secret.MatchString(name):
			add(name, "", "kept empty, so no real account is used")
		}
	}
}

// connect reads what surrounds the service: compose files name the database.
func (p *Project) connect(root string) {
	if p.Postgres == nil {
		return
	}
	var files []string
	for _, dir := range []string{p.Dir, root, filepath.Dir(p.Dir)} {
		for _, pattern := range []string{"*compose*.y*ml", "*/*compose*.y*ml", "*/*/*compose*.y*ml"} {
			found, _ := filepath.Glob(filepath.Join(dir, pattern))
			files = append(files, found...)
		}
	}
	for _, file := range files {
		if strings.Contains(file, "node_modules") {
			continue
		}
		if image := postgresImage(readFile(file)); image != "" {
			if version, ok := strings.CutPrefix(image, "postgres:"); ok {
				p.Postgres.Version = version
			} else {
				p.Postgres.Image = image
			}
			return
		}
	}
	p.Postgres.Version, p.Postgres.Guessed = "17", true
}

var interpolated = regexp.MustCompile(`\$\{[A-Za-z0-9_]+:?-([^}]*)\}`)

func postgresImage(compose string) string {
	var doc struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal([]byte(compose), &doc) != nil {
		return ""
	}
	for _, s := range doc.Services {
		image := interpolated.ReplaceAllString(s.Image, "$1")
		image, _, _ = strings.Cut(image, "@") // the digest pins the same version
		name := image[strings.LastIndexByte(image, '/')+1:]
		repository, _, _ := strings.Cut(name, ":")
		if strings.Contains(image, "$") || strings.Contains(repository, "exporter") {
			continue
		}
		switch repository {
		case "postgres", "postgis", "pgvector", "timescaledb":
			return strings.TrimPrefix(image, "docker.io/library/")
		}
	}
	return ""
}
