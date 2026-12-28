package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/compare"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/observe/httpegress"
)

// baseMaxAge limits how long runs of base are reused. What a service answers
// can depend on the clock or on things outside of the checkout.
const baseMaxAge = 10 * time.Minute

// baseCache keeps the runs of base from one comparison to the next. They count
// only for the same base commit, config, scenarios and recordings.
type baseCache struct {
	key  string
	made time.Time
	runs map[string]compare.Run // by the name of the version
}

func (b *baseCache) open(key string, now time.Time) {
	if b.key != key || b.runs == nil || now.Sub(b.made) > baseMaxAge {
		b.key, b.made, b.runs = key, now, map[string]compare.Run{}
	}
}

// keep adds the runs of a comparison that ended well. When base had trouble
// nothing is kept, a hiccup must not become the reference.
func (b *baseCache) keep(fresh map[string]compare.Run) {
	for name, run := range fresh {
		b.runs[name] = run
	}
	first, second := b.runs["base"], b.runs["base-2"]
	for _, run := range b.runs {
		if troubled(run) {
			b.runs = nil
			return
		}
	}
	if len(compare.Unreliable(first, second)) > 0 {
		b.runs = nil
	}
}

func troubled(run compare.Run) bool {
	for _, result := range run.Results {
		if result.Stopped != "" {
			return true
		}
		for _, s := range result.Steps {
			if s.Unsettled || s.Response.Err != nil || s.Response.Status >= http.StatusInternalServerError {
				return true
			}
		}
	}
	return false
}

// live reports whether a service outside is really called. It may answer
// differently at any time, so base runs every time.
func live(cfg *config.Config) bool {
	for key, dep := range cfg.Dependencies {
		if config.KindOf(key) == config.HTTP && httpegress.Mode(dep.Mode) == httpegress.Mode("live") {
			return true
		}
	}
	return false
}

// reusable reports whether runs of base may count again. Compose files can read
// from outside the checkout, which the key of the cache does not see.
func reusable(cfg *config.Config) bool { return !live(cfg) && len(cfg.Compose.File) == 0 }

// openCache turns the cache off when an input cannot be read, comparing with
// runs that may be out of date could hide a difference.
func (c *comparison) openCache(commit string) {
	if c.cache == nil {
		return
	}
	key, err := c.cacheKey(commit, time.Now())
	if err != nil {
		c.cache = nil
		return
	}
	c.cache.open(key, time.Now())
	c.fresh = map[string]compare.Run{}
	if len(c.cache.runs) > 0 {
		_, _ = fmt.Fprintln(c.stderr, i18n.F(i18n.T().Run.Reusing, "time", c.cache.made.Format(time.TimeOnly)))
	}
}

// cacheKey hashes everything a run of base depends on. The day is part of it,
// dates in answers change with it.
func (c *comparison) cacheKey(commit string, now time.Time) (string, error) {
	sum := sha256.New()
	_, _ = fmt.Fprintln(sum, commit, now.Format(time.DateOnly), now.UTC().Format(time.DateOnly))
	files := []string{c.configFile}
	for _, s := range c.scenarios {
		files = append(files, s.File)
		env, err := json.Marshal(s.Env) // sorted by name
		if err != nil {
			return "", err
		}
		_, _ = sum.Write(env)
		for _, step := range s.Steps {
			for _, path := range step.Files {
				if !filepath.IsAbs(path) {
					path = filepath.Join(filepath.Dir(s.File), path)
				}
				files = append(files, path)
			}
		}
	}
	err := filepath.WalkDir(stateOf(c.configFile).recordings(), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	slices.Sort(files)
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintln(sum, path, len(data))
		_, _ = sum.Write(data)
	}
	return fmt.Sprintf("%x", sum.Sum(nil)), nil
}

// execute gives the runs of the versions. Those of base that are in the cache
// are not started again.
func (c *comparison) execute(ctx context.Context, versions ...*version) ([]compare.Run, error) {
	if c.cache == nil {
		return c.drive(ctx, versions...)
	}
	runs := make([]compare.Run, len(versions))
	var start []*version
	var at []int
	for i, v := range versions {
		if run, ok := c.cache.runs[v.spec.Name]; ok {
			runs[i] = run
			continue
		}
		start, at = append(start, v), append(at, i)
	}
	c.buildWith(start)
	fresh, err := c.drive(ctx, start...)
	if err != nil {
		return nil, err
	}
	for k, run := range fresh {
		runs[at[k]] = run
		if isBase(start[k].spec.Name) {
			c.fresh[start[k].spec.Name] = run
		}
	}
	return runs, nil
}

func isBase(name string) bool { return name == "base" || strings.HasPrefix(name, "base-") }

// buildWith repairs who builds for whom: a version whose run came from the
// cache was never started and builds nothing.
func (c *comparison) buildWith(start []*version) {
	stands := map[*version]*version{}
	for _, v := range start {
		built := v.like == nil || v.like.stage != "" || slices.Contains(start, v.like)
		if built {
			continue
		}
		if other, ok := stands[v.like]; ok {
			v.like, v.spec.Image = other, other.spec.Name
			continue
		}
		stands[v.like] = v
		v.like, v.spec.Image = nil, ""
	}
}
