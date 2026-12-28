package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/hint"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/uiserver"
)

func runUI(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	o := runOptions{}
	fs := flag.NewFlagSet("effectdiff ui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.file, "config", config.DefaultFile, i18n.T().Flags.Config)
	fs.StringVar(&o.base, "base", "", i18n.T().Flags.Base)
	port := fs.Int("port", 0, i18n.T().Flags.UIPort)
	noOpen := fs.Bool("no-open", false, i18n.T().Flags.NoOpen)
	watch := fs.Bool("watch", false, i18n.T().Flags.Watch)
	fs.Usage = usageOf(fs, i18n.T().Usage.UI)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(i18n.F(i18n.T().Common.UnexpectedArgument, "command", "ui", "arg", fmt.Sprintf("%q", fs.Arg(0))))
	}
	// A wrong --config should show now, not after the first click.
	if _, err := config.Load(o.file); err != nil {
		return err
	}
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return fmt.Errorf("ui: %w", err)
	}
	server := uiserver.New(uiBackend(o, stderr), l.Addr().(*net.TCPAddr).Port)
	if _, err := fmt.Fprintf(stdout, "%s\n", server.URL()); err != nil {
		return err
	}
	if *watch {
		seen, err := snapshot(ctx, o)
		if err != nil {
			return fmt.Errorf("ui: watch: %w", err)
		}
		server.Trigger()
		go func() {
			for {
				if seen, err = waitForChange(ctx, o, seen); err != nil {
					if ctx.Err() == nil {
						printError(stderr, fmt.Errorf("watch: %w", err))
					}
					return
				}
				server.Trigger()
			}
		}()
	}
	if !*noOpen {
		if err := openBrowser(server.URL()); err != nil {
			_, _ = fmt.Fprintln(stderr, i18n.T().Run.OpenLink, err)
		}
	}
	return server.Serve(ctx, l)
}

func openBrowser(url string) error {
	name, args := "xdg-open", []string{url}
	switch runtime.GOOS {
	case "darwin":
		name = "open"
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", url}
	}
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// uiBackend does for the page what the commands do in the terminal.
func uiBackend(o runOptions, stderr io.Writer) uiserver.Backend {
	st := stateOf(o.file)
	cache := &baseCache{}
	var accepting sync.Mutex
	return uiserver.Backend{
		Result: func() (any, error) {
			r, err := st.view()
			if r == nil {
				return nil, err // not a nil *report in an interface
			}
			return r, err
		},
		Run: func(ctx context.Context, progress io.Writer) error {
			out := &syncWriter{w: io.MultiWriter(stderr, progress)}
			_, _, err := o.compare(ctx, cache, out)
			if err == nil || ctx.Err() != nil {
				return nil
			}
			if advice := hint.For(err.Error()); advice != "" {
				err = fmt.Errorf("%w\n%s", err, i18n.F(i18n.T().Common.Hint, "text", advice))
			}
			_, _ = fmt.Fprintln(stderr, "effectdiff:", err)
			return err
		},
		Accept: func(fingerprints []string, reason string) error {
			accepting.Lock()
			defer accepting.Unlock()
			return st.acceptFingerprints(fingerprints, reason)
		},
	}
}

// view is the last result as it counts now: what was accepted since the run is
// moved over. The findings keep their numbers, "accept F2" in the terminal
// means the same one as before. It is nil when there is no result.
func (s state) view() (*report, error) {
	r, err := s.load()
	if errors.Is(err, errNoResult) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	accepted, err := finding.LoadAccepted(s.accepted())
	if err != nil {
		return nil, err
	}
	open, intended, _ := finding.Accept(r.Findings, accepted)
	r.Findings, r.Accepted = append([]finding.Finding{}, open...), append(r.Accepted, intended...)
	r.Groups = finding.GroupAll(r.Findings)
	return r, nil
}

// acceptFingerprints names findings by what they are, not by number: the page
// may show an older result than the one on disk.
func (s state) acceptFingerprints(fingerprints []string, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New(i18n.T().Show.NeedReason)
	}
	r, err := s.load()
	if err != nil {
		return err
	}
	var found []finding.Finding
	for _, fp := range fingerprints {
		i := slices.IndexFunc(r.Findings, func(f finding.Finding) bool { return f.Fingerprint == fp })
		if i < 0 {
			return errors.New(i18n.T().Show.ResultChanged)
		}
		found = append(found, r.Findings[i])
	}
	if len(found) == 0 {
		return errors.New(i18n.T().Show.NothingToAccept)
	}
	return s.accept(found, strings.TrimSpace(reason))
}

// syncWriter is for the versions, which write their warnings at any time.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(b)
}
