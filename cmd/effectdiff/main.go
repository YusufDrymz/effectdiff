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
)

// Exit code 1 is reserved for "differences found", so CI can tell a behaviour
// change from a run that never finished.
const (
	exitOK        = 0
	exitDifferent = 1
	exitError     = 2
)

const usage = `effectdiff compares the behaviour of two versions of a service.

Usage:
  effectdiff <command> [flags]

Commands:
  init      look at the project and write a config that works
  doctor    check the config and explain what is wrong
  run       compare the behaviour of base and head
  record    write a scenario while you use the service
  import    write a scenario from a HAR or OpenAPI file
  show      explain a finding of the last run
  accept    mark a finding as intended
  report    write the last result for CI
  trace     run the scenarios and show what every request does
  up        start the base and the head version side by side
  version   print the version
  help      show this help
`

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
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return exitError
	}

	var err error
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
		err = fmt.Errorf("unknown command %q, run \"effectdiff help\"", args[0])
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
		_, _ = fmt.Fprintln(w, "hint:", advice)
	}
}

func runVersion(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("effectdiff version", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("version: unexpected argument %q", fs.Arg(0))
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
