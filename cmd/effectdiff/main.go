// Command effectdiff compares the behaviour of two versions of a service.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/YusufDrymz/effectdiff/internal/buildinfo"
)

// Exit code 1 is reserved for "differences found", so CI can tell a behaviour
// change from a run that never finished.
const (
	exitOK    = 0
	exitError = 2
)

const usage = `effectdiff compares the behaviour of two versions of a service.

Usage:
  effectdiff <command> [flags]

Commands:
  version   print the version
  help      show this help
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return exitError
	}

	var err error
	switch args[0] {
	case "version", "--version":
		err = runVersion(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		_, err = fmt.Fprint(stdout, usage)
	default:
		err = fmt.Errorf("unknown command %q, run \"effectdiff help\"", args[0])
	}

	if err != nil && !errors.Is(err, flag.ErrHelp) {
		_, _ = fmt.Fprintln(stderr, "effectdiff:", err)
		return exitError
	}
	return exitOK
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
