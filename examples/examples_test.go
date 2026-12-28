//go:build unix

// The tests compare every service in a container with itself and with three
// known mistakes.
package examples_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// These tests build images and take minutes, so they have a switch of their own.
const (
	dockerEnv   = "EFFECTDIFF_TEST_DOCKER"
	examplesEnv = "EFFECTDIFF_TEST_EXAMPLES"
)

type change struct{ old, new string }

type service struct {
	dir, file string
	// The mistakes, each is made in file.
	lost, wrong, twice change
	// unseen says why the wrong record is not found yet. The test then expects
	// nothing, so that it tells when that changes.
	unseen string
}

var services = []service{
	{
		"node-express", "server.js",
		change{"  await audit(id, 'created');\n", ""},
		change{"await audit(id, 'created')", "await audit(id - 1, 'created')"},
		change{"  const { status } = await charge(id, quantity * 500);\n", "  await charge(id, quantity * 500);\n  const { status } = await charge(id, quantity * 500);\n"},
		"",
	},
	{
		"node-prisma", "server.js",
		change{"  await audit(id, 'created');\n", ""},
		change{"await audit(id, 'created')", "await audit(id - 1, 'created')"},
		change{"  const { status } = await charge(id, quantity * 500);\n", "  await charge(id, quantity * 500);\n  const { status } = await charge(id, quantity * 500);\n"},
		"Prisma reads the whole row back, order_id then counts as a new id",
	},
	{
		"python-fastapi", "main.py",
		change{"        audit(db, order.id, \"created\")\n", ""},
		change{`audit(db, order.id, "created")`, `audit(db, order.id - 1, "created")`},
		change{"        order.status = charge(", "        charge(order.id, order.quantity * 500)\n        order.status = charge("},
		"",
	},
	{
		"java-spring", "src/main/java/test/example/Orders.java",
		change{"        audit(id, \"created\");\n", ""},
		change{`audit(id, "created")`, `audit(id - 1, "created")`},
		change{"        String status = outgoing.charge(", "        outgoing.charge(id, in.quantity() * 500);\n        String status = outgoing.charge("},
		"",
	},
	{
		"php-pdo", "index.php",
		change{"    audit($db, $id, 'created');\n", ""},
		change{"audit($db, $id, 'created')", "audit($db, $id - 1, 'created')"},
		change{"    $status = charge(", "    charge($id, $quantity * 500);\n    $status = charge("},
		"",
	},
}

type report struct {
	Findings []struct {
		Kind, Severity, Request, Subject, Base, Head string
		Step                                         int
	}
	Unstable []any
	Warnings []string
}

func TestExamples(t *testing.T) {
	if os.Getenv(dockerEnv) == "" || os.Getenv(examplesEnv) == "" {
		t.Skipf("set %s=1 and %s=1 to compare the example services", dockerEnv, examplesEnv)
	}
	binary := filepath.Join(t.TempDir(), "effectdiff")
	command(t, "..", "go", "build", "-o", binary, "./cmd/effectdiff")

	for _, s := range services {
		t.Run(s.dir, func(t *testing.T) {
			wrong := []string{"identity"}
			if s.unseen != "" {
				wrong = nil
			}
			tests := []struct {
				name   string
				change change
				want   []string // kinds of the findings that matter
			}{
				{"no change 1", change{}, nil},
				{"no change 2", change{}, nil},
				{"no change 3", change{}, nil},
				{"lost write", s.lost, []string{"write_lost"}},
				{"wrong record", s.wrong, wrong},
				{"payment called twice", s.twice, []string{"call_count"}},
			}
			// One after the other, a comparison runs several copies of the
			// service already.
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					r := compare(t, binary, s, tt.change)
					var got []string
					for _, f := range r.Findings {
						if f.Severity != "info" {
							got = append(got, f.Kind)
						}
					}
					slices.Sort(got)
					got = slices.Compact(got)
					if slices.Equal(got, tt.want) && len(r.Unstable) == 0 && len(r.Warnings) == 0 {
						return
					}
					for _, f := range r.Findings {
						t.Logf("%s %s at %d %s, %s: %q -> %q", f.Severity, f.Kind, f.Step, f.Request, f.Subject, f.Base, f.Head)
					}
					t.Errorf("found %v, want %v, unstable %v, warnings %q", got, tt.want, r.Unstable, r.Warnings)
				})
			}
		})
	}
}

// compare puts a copy of the example into a repository, changes it and runs
// effectdiff there.
func compare(t *testing.T, binary string, s service, c change) (r report) {
	t.Helper()
	dir := t.TempDir()
	if err := copyDir(dir, s.dir); err != nil {
		t.Fatal(err)
	}
	command(t, dir, "git", "init", "-q", "-b", "main")
	command(t, dir, "git", "add", "-A")
	command(t, dir, "git", "-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "--no-gpg-sign", "-m", "base")

	if c.old != "" {
		file := filepath.Join(dir, filepath.FromSlash(s.file))
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(source), c.old) != 1 {
			t.Fatalf("%q is not exactly once in %s", c.old, s.file)
		}
		if err := os.WriteFile(file, []byte(strings.Replace(string(source), c.old, c.new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cmd := exec.Command(binary, "run", "--json")
	cmd.Dir = dir
	var out, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &stderr
	_ = cmd.Run() // the exit code says whether there are findings
	if err := json.Unmarshal([]byte(out.String()), &r); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	return r
}

// copyDir leaves out what a run of the example has left behind.
func copyDir(to, from string) error {
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == "target" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		}
		if filepath.Base(filepath.Dir(path)) == ".effectdiff" && d.Name() != ".gitignore" && d.Name() != "accepted.yaml" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), data, 0o644)
	})
}

func command(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", name, err, out)
	}
}
