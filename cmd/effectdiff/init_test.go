//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (p testProject) run(args ...string) (stdout, stderr string, code int) {
	p.t.Helper()
	cmd, errOut := p.command()
	cmd.Args = append([]string{cmd.Args[0]}, args...)
	var out strings.Builder
	cmd.Stdout = &out
	_ = cmd.Run()
	p.nothingLeft()
	return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
}

func (p testProject) replace(file, before, after string) {
	p.t.Helper()
	data, err := os.ReadFile(filepath.Join(p.dir, file))
	if err != nil {
		p.t.Fatal(err)
	}
	if strings.Count(string(data), before) != 1 {
		p.t.Fatalf("%q is not in %s exactly once", before, file)
	}
	p.write(file, strings.Replace(string(data), before, after, 1))
}

func TestInitThenRun(t *testing.T) {
	t.Parallel()
	p := newPostgresProject(t)
	p.git("rm", "-q", "--cached", "effectdiff.yaml")
	if err := os.Remove(filepath.Join(p.dir, "effectdiff.yaml")); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := p.run("init")
	if code != exitOK {
		t.Fatalf("init failed\n%s\n%s", stdout, stderr)
	}
	config, err := os.ReadFile(filepath.Join(p.dir, "effectdiff.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ready: /healthz", `DATABASE_URL: "{{ postgres.main.url }}"`, "- sql: schema.sql"} {
		if !strings.Contains(string(config), want) {
			t.Errorf("config is missing %q:\n%s", want, config)
		}
	}
	if _, stderr, code := p.run("init"); code != exitError || !strings.Contains(stderr, "exists already") {
		t.Errorf("a second init: exit code %d\n%s", code, stderr)
	}
	// The working tree runs one query per order.
	stdout, stderr, code = p.run("run")
	if code != exitDifferent || !strings.Contains(stdout, "GET /orders") || !strings.Contains(stdout, "runs 3 times, was 0") {
		t.Errorf("exit code = %d\n%s\n%s", code, stdout, stderr)
	}
}

func TestInitExplainsWhatDoesNotWork(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.git("rm", "-q", "--cached", "-f", "effectdiff.yaml")
	p.replace("main.go", "func main() {", "func main() {\n\tlog.Fatal(\"the moon is not full\")")
	stdout, stderr, code := p.run("init", "--force")
	if code != exitError || !strings.Contains(stderr, "the moon is not full") || !strings.Contains(stderr, "effectdiff.yaml.draft") {
		t.Errorf("exit code = %d\n%s\n%s", code, stdout, stderr)
	}
}

func TestDoctor(t *testing.T) {
	tests := []struct {
		name   string
		damage func(p testProject)
		want   []string // empty: healthy
	}{
		{"healthy", func(testProject) {}, nil},
		{"typo in the config", func(p testProject) { p.replace("effectdiff.yaml", "ready:", "redy:") }, []string{`did you mean "ready"?`}},
		{"missing variable", func(p testProject) {
			p.replace("main.go", "func main() {", "func main() {\n\tif os.Getenv(\"SHOP_REGION\") == \"\" {\n\t\tlog.Fatal(\"SHOP_REGION is required\")\n\t}")
		}, []string{"start: ", `needs the environment variable SHOP_REGION`}},
		{"fixed port", func(p testProject) {
			p.replace("main.go", `":"+os.Getenv("PORT")`, `":18097"`)
			p.replace("effectdiff.yaml", "  ready: /healthz", "  port: 18097\n  ready: /healthz\n  ready_timeout: 3s")
		}, []string{"not ready after 3s", `Pass the port in "start" or "env"`}},
		{"broken migration", func(p testProject) { p.replace("schema.sql", "REFERENCES orders, sku", "REFERENCES order_heads, sku") }, []string{"setup: ", "The table order_heads is missing"}},
		{"fixed database", func(p testProject) {
			p.replace("main.go", `os.Getenv("DATABASE_URL")`, `"postgres://nobody@127.0.0.1:9/x"`)
			p.replace("main.go", "if err := db.Ping(r.Context()); err != nil {", "if false {\n\t\t\tvar err error")
		}, []string{"never used the database", "{{ postgres.main.url }}"}},
		{"file that is not in git", func(p testProject) {
			p.replace("main.go", "type order struct", "//go:embed web/*\nvar web embed.FS\n\ntype order struct")
			p.replace("main.go", `"crypto/rand"`, "\"crypto/rand\"\n\t\"embed\"")
		}, []string{"build: ", `"go:embed web/*" needs files`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := newPostgresProject(t)
			if err := os.Mkdir(filepath.Join(p.dir, "scenarios"), 0o755); err != nil {
				t.Fatal(err)
			}
			p.write("scenarios/s.yaml", "steps: [{request: GET /orders}]")
			p.git("checkout", "-q", "main.go")
			tt.damage(p)
			stdout, stderr, code := p.run("doctor")
			if len(tt.want) == 0 {
				if code != exitOK || strings.Contains(stdout, "FAIL") || strings.Contains(stdout, "warn") {
					t.Errorf("exit code = %d\n%s\n%s", code, stdout, stderr)
				}
				return
			}
			if code != exitError {
				t.Errorf("exit code = %d", code)
			}
			for _, want := range tt.want {
				if !strings.Contains(stdout, want) {
					t.Errorf("output is missing %q:\n%s\n%s", want, stdout, stderr)
				}
			}
		})
	}
}

func TestDoctorWithoutDocker(t *testing.T) {
	p := newPostgresProject(t)
	p.replace("effectdiff.yaml", "\nscenarios:\n  - scenarios/*.yaml\n", "")
	t.Setenv("DOCKER_HOST", "unix:///nowhere/docker.sock")
	stdout, _, code := p.run("doctor")
	if code != exitError || !strings.Contains(stdout, "Docker is not running") {
		t.Errorf("exit code = %d\n%s", code, stdout)
	}
}

func TestAcceptUntilItChangesAgain(t *testing.T) {
	t.Parallel()
	p := newProject(t, commandConfig+"\nscenarios: [s.yaml]\n")
	p.write("s.yaml", "steps: [{request: GET /greeting}]")

	if _, stderr, code := p.run("accept", "F1", "--reason", "x"); code != exitError || !strings.Contains(stderr, "no result yet") {
		t.Errorf("exit code = %d\n%s", code, stderr)
	}
	if stdout, _, code := p.run("run"); code != exitDifferent || !strings.Contains(stdout, `$.text: "hello" → "goodbye"`) {
		t.Fatalf("exit code = %d\n%s", code, stdout)
	}
	if stdout, _, code := p.run("show", "f1"); code != exitOK || !strings.Contains(stdout, "status 200") || !strings.Contains(stdout, "effectdiff accept F1") {
		t.Errorf("exit code = %d\n%s", code, stdout)
	}
	if _, stderr, code := p.run("accept", "F1"); code != exitError || !strings.Contains(stderr, "--reason") {
		t.Errorf("accepted without a reason: %d\n%s", code, stderr)
	}
	if _, stderr, code := p.run("accept", "F1", "--reason", "new wording"); code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, stderr)
	}
	if got := p.git("status", "--porcelain", "-uall", ".effectdiff"); strings.Contains(got, "last.json") || !strings.Contains(got, "accepted.yaml") {
		t.Errorf("git sees\n%s", got)
	}
	if stdout, _, code := p.run("run"); code != exitOK || !strings.Contains(stdout, "1 accepted") {
		t.Errorf("exit code = %d\n%s", code, stdout)
	}

	p.replace("main.go", `"goodbye"`, `"farewell"`)
	if stdout, _, code := p.run("run"); code != exitDifferent || !strings.Contains(stdout, "farewell") || !strings.Contains(stdout, "no longer needed") {
		t.Errorf("exit code = %d\n%s", code, stdout)
	}
}
