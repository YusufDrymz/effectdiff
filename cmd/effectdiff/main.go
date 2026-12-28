// Command effectdiff compares the behaviour of two versions of a service.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/YusufDrymz/effectdiff/internal/buildinfo"
	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/hint"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

// Exit code 1 is reserved for "differences found", so CI can tell a behaviour
// change from a run that never finished.
const (
	exitOK        = 0
	exitDifferent = 1
	exitError     = 2
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == cleanup.WatchdogArg {
		if err := cleanup.Watch(os.Stdin); err != nil {
			os.Exit(exitError)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	// The first signal starts an orderly shutdown, a second one ends the process
	// right away and leaves the rest to the watchdog.
	context.AfterFunc(ctx, stop)
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	args, err := useLanguage(args)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	usage := i18n.T().Usage.Main
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return exitError
	}

	switch args[0] {
	case "run":
		return runCompare(ctx, args[1:], stdout, stderr)
	case "init":
		err = runInit(ctx, args[1:], stdout, stderr)
	case "doctor":
		err = runDoctor(ctx, args[1:], stdout, stderr)
	case "record":
		err = runRecord(ctx, args[1:], stdout, stderr)
	case "import":
		err = runImport(args[1:], stdout, stderr)
	case "ui":
		err = runUI(ctx, args[1:], stdout, stderr)
	case "show":
		err = runShow(args[1:], stdout, stderr)
	case "accept":
		err = runAccept(args[1:], stdout, stderr)
	case "report":
		err = runReport(args[1:], stdout, stderr)
	case "trace":
		err = runTrace(ctx, args[1:], stdout, stderr)
	case "up":
		err = runUp(ctx, args[1:], stdout, stderr)
	case "version", "--version":
		err = runVersion(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		_, err = fmt.Fprint(stdout, usage)
	default:
		err = errors.New(i18n.F(i18n.T().Common.UnknownCommand, "name", fmt.Sprintf("%q", args[0])))
	}

	if err != nil && !errors.Is(err, flag.ErrHelp) {
		printError(stderr, err)
		return exitError
	}
	return exitOK
}

// printError adds advice for failures that are common.
func printError(w io.Writer, err error) {
	_, _ = fmt.Fprintln(w, "effectdiff:", err)
	if advice := hint.For(err.Error()); advice != "" {
		_, _ = fmt.Fprintln(w, i18n.F(i18n.T().Common.Hint, "text", advice))
	}
}

func runVersion(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff version", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, i18n.T().Flags.JSON)
	fs.Usage = usageOf(fs, i18n.F(i18n.T().Usage.Flags, "command", "version"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return unexpected("version", fs.Arg(0))
	}

	info := buildinfo.Read()
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(info)
	}
	_, err := fmt.Fprintf(stdout, "effectdiff %s (%s, %s)\n", info.Version, info.Go, info.Platform)
	return err
}
