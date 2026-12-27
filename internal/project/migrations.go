package project

import (
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/config"
)

var (
	createTable = regexp.MustCompile(`(?i)create\s+table`)
	numbered    = regexp.MustCompile(`^[vV]?\d+`)
)

// sqlSetups finds directories with migrations and says how to apply them.
func sqlSetups(dir string) (out [][]config.Step) {
	byDir := map[string][]string{}
	_ = filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // unreadable directories are skipped
		}
		if d.IsDir() && file != dir && skipDir(d.Name()) {
			return filepath.SkipDir
		}
		if filepath.Ext(file) == ".sql" && createTable.MatchString(readFile(file)) {
			byDir[filepath.Dir(file)] = append(byDir[filepath.Dir(file)], file)
		}
		return nil
	})
	dirs := slices.Collect(func(yield func(string) bool) {
		for d := range byDir {
			if !yield(d) {
				return
			}
		}
	})
	// "migrations" first, then the directory with more files.
	slices.SortFunc(dirs, func(a, b string) int {
		rank := func(d string) int {
			if strings.Contains(strings.ToLower(filepath.Base(d)), "migrat") {
				return -1000 - len(byDir[d])
			}
			return -len(byDir[d])
		}
		if n := rank(a) - rank(b); n != 0 {
			return n
		}
		return strings.Compare(a, b)
	})
	for _, d := range dirs {
		rel, err := filepath.Rel(dir, d)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		files := byDir[d]
		slices.Sort(files)
		first := readFile(files[0])
		switch {
		case strings.Contains(first, "+goose Up"):
			out = append(out, []config.Step{{Run: `go run github.com/pressly/goose/v3/cmd/goose@latest -dir ` + rel + ` postgres "{{ postgres.main.url }}" up`}})
		case strings.HasSuffix(files[0], ".up.sql"):
			out = append(out, []config.Step{{SQL: rel + "/*.up.sql"}})
		case strings.Contains(first, "migrate:up"): // dbmate
			out = append(out, []config.Step{{Run: `dbmate --no-dump-schema -d ` + rel + ` -u "{{ postgres.main.url }}" up`}})
		case len(files) > 1 && numbered.MatchString(filepath.Base(files[0])):
			out = append(out, []config.Step{{SQL: rel + "/*.sql"}})
		default:
			out = append(out, []config.Step{{SQL: path.Join(rel, filepath.Base(files[0]))}})
		}
	}
	return out[:min(len(out), 3)]
}
