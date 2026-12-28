package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

// noLink fails if path is a symbolic link. A repository can carry one that leads
// anywhere, and what is written through it lands outside of the project.
func noLink(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return linkError(path)
	}
	return nil
}

func linkError(path string) error {
	return errors.New(i18n.F(i18n.T().Common.Symlink, "file", path))
}

// check refuses a state directory that is, or holds, a symbolic link.
func (s state) check() error {
	if err := noLink(string(s)); err != nil {
		return err
	}
	// WalkDir reports links and does not follow them.
	err := filepath.WalkDir(string(s), func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type()&fs.ModeSymlink != 0 {
			return linkError(path)
		}
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
