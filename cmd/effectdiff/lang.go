package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

// useLanguage sets the language of the output and returns the arguments without
// --lang, which every command takes, before or after its name.
func useLanguage(args []string) ([]string, error) {
	rest, value, missing := takeLang(args)
	lang, explicit, err := i18n.Choose(value, os.Getenv)
	i18n.Use(lang, explicit)
	if missing {
		return nil, errors.New("flag needs an argument: -lang")
	}
	return rest, err
}

// takeLang looks up to "--", what follows belongs to the test command.
func takeLang(args []string) (rest []string, value string, missing bool) {
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			return append(rest, args[i:]...), value, missing
		}
		name, v, ok := strings.Cut(args[i], "=")
		if name != "--lang" && name != "-lang" {
			rest = append(rest, args[i])
			continue
		}
		if !ok && i+1 < len(args) {
			i++
			v, ok = args[i], true
		}
		value, missing = v, !ok || v == ""
	}
	return rest, value, missing
}

// usageOf prints the help of a command and its flags.
func usageOf(fs *flag.FlagSet, text string) func() {
	return func() {
		_, _ = fmt.Fprintln(fs.Output(), text)
		printDefaults(fs.Output(), fs)
	}
}

// printDefaults is flag.PrintDefaults with "default" in the language in use.
func printDefaults(w io.Writer, fs *flag.FlagSet) {
	fs.VisitAll(func(f *flag.Flag) {
		name, usage := flag.UnquoteUsage(f)
		line := "  -" + f.Name
		if name != "" {
			line += " " + name
		}
		line += "\n    \t" + strings.ReplaceAll(usage, "\n", "\n    \t")
		// Every flag here is a string, a bool or a number.
		if v := f.DefValue; v != "" && v != "false" && v != "0" {
			if g, ok := f.Value.(flag.Getter); ok {
				if s, ok := g.Get().(string); ok && s != "" {
					v = strconv.Quote(v)
				}
			}
			line += " " + i18n.F(i18n.T().Flags.Default, "value", v)
		}
		_, _ = fmt.Fprintln(w, line)
	})
}

func unexpected(command, arg string) error {
	return errors.New(i18n.F(i18n.T().Common.UnexpectedArgument, "command", command, "arg", strconv.Quote(arg)))
}
