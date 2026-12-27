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
)

func runShow(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("config", config.DefaultFile, "config `file`")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: effectdiff show [flags] [finding]\n\nExplains a finding of the last run. Without one it lists all, also the harmless.")
		fs.PrintDefaults()
	}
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
	file := fs.String("config", config.DefaultFile, "config `file`")
	reason := fs.String("reason", "", "why the difference is intended")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: effectdiff accept <finding...> --reason \"...\"")
		fs.PrintDefaults()
	}
	// Flags may come after the findings, that is how people type it.
	var ids []string
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		ids = append(ids, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(ids) == 0 {
		return errors.New("accept: name a finding, for example F1")
	}
	if strings.TrimSpace(*reason) == "" {
		return errors.New("accept: say why with --reason, it is reviewed together with the change")
	}
	st := stateOf(*file)
	r, err := st.load()
	if err != nil {
		return err
	}
	all, err := finding.LoadAccepted(st.accepted())
	if err != nil {
		return err
	}
	for _, id := range ids {
		f, err := r.find(id)
		if err != nil {
			return err
		}
		entry := finding.Accepted{Fingerprint: f.Fingerprint, Request: f.Request, Change: f.Text(), Reason: *reason}
		if i := slices.IndexFunc(all, func(a finding.Accepted) bool { return a.Fingerprint == f.Fingerprint }); i >= 0 {
			all[i] = entry
		} else {
			all = append(all, entry)
		}
		_, _ = fmt.Fprintf(stdout, "accepted %s: %s\n", f.ID, f.Text())
	}
	if err := st.prepare(); err != nil {
		return err
	}
	if err := finding.SaveAccepted(st.accepted(), all); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "commit %s with your change\n", st.accepted())
	return err
}
