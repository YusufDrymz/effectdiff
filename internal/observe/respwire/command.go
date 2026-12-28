package respwire

import (
	"bytes"
	"strconv"
	"strings"
	"time"
)

const (
	maxArg  = 4 << 10
	maxName = 64 // of an unknown command, whatever the client sent
	hidden  = "(hidden)"
)

// Command is one command a client sent and what came of it.
type Command struct {
	Conn, DB  int
	Name      string   // upper case, with the subcommand: "CLIENT SETNAME"
	Args      [][]byte // without the name, each at most 4 KiB
	Keys      []string // the arguments that are keys
	Write     bool
	Reply     string // short: "OK", "(nil)", "3", "[5 elements]"
	Err       string
	Tx        int  // counts MULTI/EXEC on the connection, 0 outside
	Discarded bool // part of a transaction, and it did not happen
	Truncated bool // Args or Keys are incomplete
	Aborted   bool // the connection ended before the answer
	Dropped   bool // values were left out, too much was waiting for an answer
	Start     time.Time
	Duration  time.Duration
}

// newCommand describes the command in a request and hides its secrets.
func newCommand(v value) (c Command, blocking bool) {
	argv := make([][]byte, len(v.items))
	c.Truncated = v.cut
	for i, item := range v.items {
		argv[i] = item.text
		c.Truncated = c.Truncated || item.cut
	}
	words := 1
	c.Name = upper(argv[0])
	spec, known := commands[c.Name]
	if len(argv) > 1 {
		if sub, ok := commands[c.Name+" "+upper(argv[1])]; ok {
			c.Name, spec, known, words = c.Name+" "+upper(argv[1]), sub, true, 2
		} else if containers[c.Name] {
			known = false
		}
	}
	redact(c.Name, argv)
	c.Args = argv[words:]
	if !known {
		// A module or a newer server. Saying it writes keeps a change in what it
		// does from being passed over as a read.
		c.Write = true
		return c, false
	}
	keys, write, blocking := analyze(c.Name, spec, argv)
	for _, i := range keys {
		c.Keys = append(c.Keys, string(argv[i]))
	}
	c.Write = write
	return c, blocking
}

func upper(b []byte) string {
	return strings.ToUpper(string(b[:min(len(b), maxName)]))
}

// redact overwrites passwords, they must not leave the package.
func redact(name string, argv [][]byte) {
	hide := func(from, n int) {
		for i := from; i < min(from+n, len(argv)); i++ {
			argv[i] = []byte(hidden)
		}
	}
	switch name {
	case "AUTH":
		hide(1, len(argv))
	case "HELLO", "MIGRATE":
		for i := 1; i < len(argv); i++ {
			switch {
			case bytes.EqualFold(argv[i], []byte("AUTH")) && name == "MIGRATE":
				hide(i+1, 1)
				i++
			case bytes.EqualFold(argv[i], []byte("AUTH")), bytes.EqualFold(argv[i], []byte("AUTH2")):
				hide(i+1, 2)
				i += 2
			}
		}
	case "CONFIG SET":
		for i := 2; i+1 < len(argv); i += 2 {
			switch p := upper(argv[i]); {
			case strings.Contains(p, "PASS"), strings.Contains(p, "AUTH"):
				hide(i+1, 1)
			}
		}
	case "ACL SETUSER":
		for i := 3; i < len(argv); i++ {
			if len(argv[i]) > 0 && strings.IndexByte("<>#!", argv[i][0]) >= 0 {
				hide(i, 1)
			}
		}
	}
}

// reply is the short text of an answer, or the error in it.
func reply(v value) (text, err string) {
	if v.null {
		return "(nil)", ""
	}
	switch v.typ {
	case '-', '!':
		return "", string(v.text)
	case '*', '~', '>':
		return "[" + strconv.Itoa(v.count) + " elements]", ""
	case '%':
		return "{" + strconv.Itoa(v.count/2) + " entries}", ""
	case '#':
		return strconv.FormatBool(string(v.text) == "t"), ""
	case '=': // verbatim string, after its format: "txt:"
		text = string(v.text[min(4, len(v.text)):])
	default:
		text = string(v.text)
	}
	if v.cut {
		text += "..."
		if v.size > 0 {
			text += " (" + strconv.Itoa(v.size) + " bytes)"
		}
	}
	return text, ""
}
