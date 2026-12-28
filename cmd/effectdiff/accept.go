package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

func runShow(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, i18n.T().Flags.Config)
	fs.Usage = usageOf(fs, i18n.T().Usage.Show)
	if err := fs.Parse(args); err != nil {
		return err
	}
	r, err := stateOf(*file).load()
	if err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return r.printAll(stdout)
	}
	f, err := r.find(fs.Arg(0))
	if err != nil {
		return err
	}
	return r.printOne(stdout, f)
}

func runAccept(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff accept", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, i18n.T().Flags.Config)
	reason := fs.String("reason", "", i18n.T().Flags.Reason)
	fs.Usage = usageOf(fs, i18n.T().Usage.Accept)
	ids, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return errors.New(i18n.T().Show.NeedFinding)
	}
	if strings.TrimSpace(*reason) == "" {
		return errors.New(i18n.T().Show.NeedReason)
	}
	st := stateOf(*file)
	r, err := st.load()
	if err != nil {
		return err
	}
	var found []finding.Finding
	for _, id := range ids {
		f, err := r.find(id)
		if err != nil {
			return err
		}
		found = append(found, f)
	}
	if err := st.accept(found, *reason); err != nil {
		return err
	}
	for _, f := range found {
		_, _ = fmt.Fprintln(stdout, i18n.F(i18n.T().Show.Accepted, "id", f.ID, "change", f.TextIn(i18n.T())))
	}
	_, err = fmt.Fprintln(stdout, i18n.F(i18n.T().Show.Commit, "file", st.accepted()))
	return err
}

// accept marks the findings as intended in accepted.yaml.
func (s state) accept(found []finding.Finding, reason string) error {
	all, err := finding.LoadAccepted(s.accepted())
	if err != nil {
		return err
	}
	for _, f := range found {
		entry := finding.Accepted{Fingerprint: f.Fingerprint, Request: f.Request, Change: f.Text(), Reason: reason}
		if i := slices.IndexFunc(all, func(a finding.Accepted) bool { return a.Fingerprint == f.Fingerprint }); i >= 0 {
			all[i] = entry
		} else {
			all = append(all, entry)
		}
	}
	if err := s.prepare(); err != nil {
		return err
	}
	return finding.SaveAccepted(s.accepted(), all)
}
