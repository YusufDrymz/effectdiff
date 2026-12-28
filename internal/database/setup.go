package database

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
)

func (s Spec) containerName() string {
	return "effectdiff-" + s.RunID + "-" + s.Version + "-" + strings.ReplaceAll(s.Key, ".", "-")
}

// setup runs the steps of the config. runFile executes a file with SQL.
func (s Spec) setup(ctx context.Context, reg *cleanup.Registry, env []string, vars map[string]string, runFile func(ctx context.Context, title string, f *os.File) error) error {
	for i, step := range s.Dependency.Setup {
		title := fmt.Sprintf("%s setup step %d", s.Key, i+1)
		if step.SQL == "" {
			line, err := config.Expand(step.Run, vars)
			if err != nil {
				return err
			}
			log := filepath.Join(s.LogDir, fmt.Sprintf("%s-%s-setup-%d.log", s.Version, s.Key, i+1))
			if err := (runtime.Command{Title: title + " (" + step.Run + ")", Line: line, Dir: s.Dir, Env: env, Log: log}).Run(ctx, reg); err != nil {
				return err
			}
			continue
		}
		files, err := s.files(step.SQL)
		if err != nil {
			return fmt.Errorf("%s: %w", title, err)
		}
		for _, path := range files {
			if err := openAndRun(ctx, title, path, runFile); err != nil {
				return err
			}
		}
	}
	return nil
}

// files returns what matches the pattern, sorted by name.
func (s Spec) files(pattern string) ([]string, error) {
	path := pattern
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.Dir, path)
	}
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{path}, nil
	}
	files, err := filepath.Glob(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", pattern, err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no file matches %s", pattern)
	}
	return files, nil
}

func openAndRun(ctx context.Context, title, path string, runFile func(ctx context.Context, title string, f *os.File) error) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%s: %w", title, err)
	}
	defer func() { _ = f.Close() }()
	return runFile(ctx, title+" ("+filepath.Base(path)+")", f)
}
