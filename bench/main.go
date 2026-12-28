// Command bench measures what effectdiff finds. It changes a small shop in known
// ways and checks that every regression is found and every refactoring is not.
package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

type outcome struct {
	ok     bool
	detail string
}

func main() {
	parallel := flag.Int("parallel", 4, "comparisons at the same time")
	only := flag.String("run", "", "only changes whose name contains this")
	part := flag.String("part", "1/1", "which part of the changes, to spread them over several machines")
	flag.Parse()
	var n, of int
	if _, err := fmt.Sscanf(*part, "%d/%d", &n, &of); err != nil || n < 1 || n > of {
		fmt.Fprintf(os.Stderr, "bench: -part %s is not like 1/3\n", *part)
		os.Exit(2)
	}

	bin, err := filepath.Abs("bin/effectdiff")
	if err == nil {
		_, err = os.Stat(bin)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "bench: run it from the repository with \"make bench\":", err)
		os.Exit(2)
	}
	failed := false
	for _, group := range []struct {
		title   string
		changes []change
	}{{"Regressions", regressions}, {"Refactorings", refactorings}} {
		var changes []change
		for i, c := range group.changes {
			if strings.Contains(c.name, *only) && i%of == n-1 {
				changes = append(changes, c)
			}
		}
		outcomes := measure(bin, changes, *parallel)
		good := 0
		fmt.Printf("%s\n", group.title)
		for i, o := range outcomes {
			mark := "FAIL"
			if o.ok {
				mark = "ok"
				good++
			}
			fmt.Printf("  %-4s  %-38s %s\n", mark, changes[i].name, o.detail)
		}
		fmt.Printf("  %d of %d as expected\n\n", good, len(changes))
		failed = failed || good < len(changes)
	}
	if failed {
		os.Exit(1)
	}
}

func measure(bin string, changes []change, parallel int) []outcome {
	outcomes := make([]outcome, len(changes))
	slots := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for i, c := range changes {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			o, err := try(bin, c)
			if err != nil {
				o = outcome{detail: err.Error()}
			}
			outcomes[i] = o
		})
	}
	wg.Wait()
	return outcomes
}

func try(bin string, c change) (outcome, error) {
	dir, err := os.MkdirTemp("", "effectdiff-bench-")
	if err != nil {
		return outcome{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	for from, to := range map[string]string{
		"bench/shop/main.go": "main.go", "bench/shop/schema.sql": "schema.sql", "bench/shop/effectdiff.yaml": "effectdiff.yaml",
		"bench/shop/scenario.yaml": "scenario.yaml", "go.mod": "go.mod", "go.sum": "go.sum",
	} {
		data, err := os.ReadFile(from)
		if err != nil {
			return outcome{}, err
		}
		if err := os.WriteFile(filepath.Join(dir, to), data, 0o600); err != nil {
			return outcome{}, err
		}
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"}, {"add", "-A"},
		{"-c", "user.name=bench", "-c", "user.email=bench@localhost", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "base"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return outcome{}, fmt.Errorf("git: %w: %s", err, out)
		}
	}
	path := filepath.Join(dir, cmp.Or(c.file, "main.go"))
	source, err := os.ReadFile(path)
	if err != nil {
		return outcome{}, err
	}
	if n := strings.Count(string(source), c.old); n != 1 {
		return outcome{}, fmt.Errorf("the text to replace occurs %d times", n)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(source), c.old, c.new, 1)), 0o600); err != nil {
		return outcome{}, err
	}

	cmd := exec.Command(bin, "run", "--json")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	_ = cmd.Run() // 1 is a result as well
	var result struct {
		Findings, Unstable []finding.Finding
		Warnings           []string
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		return outcome{}, fmt.Errorf("effectdiff failed: %s", strings.Join(strings.Fields(stderr.String()), " "))
	}
	o := judge(c, result.Findings)
	if !o.ok {
		for _, f := range result.Unstable {
			if f.Severity != finding.Info {
				o.detail += fmt.Sprintf(" (unstable: %s@%d)", f.Kind, f.Step)
			}
		}
		o.detail += strings.Join(result.Warnings, "; ")
	}
	return o, nil
}

func judge(c change, found []finding.Finding) outcome {
	var seen []string
	hit := false
	for _, f := range found {
		hit = hit || f.Kind == c.kind && f.Step == c.step
		if f.Severity != finding.Info {
			seen = append(seen, fmt.Sprintf("%s@%d", f.Kind, f.Step))
		}
	}
	o := outcome{ok: hit, detail: strings.Join(seen, " ")}
	if c.kind == "" {
		o.ok = len(seen) == 0
	} else if !hit {
		o.detail = fmt.Sprintf("expected %s@%d, found: %s", c.kind, c.step, o.detail)
	}
	return o
}
