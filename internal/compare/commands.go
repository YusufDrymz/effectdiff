package compare

import (
	"slices"
	"strconv"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/respwire"
)

// Commands about the connection, and about how to send other commands.
var quietCommands = []string{
	"PING", "ECHO", "HELLO", "AUTH", "SELECT", "QUIT", "RESET", "CLIENT", "COMMAND", "INFO", "CONFIG", "ROLE", "READONLY",
	"MULTI", "EXEC", "DISCARD", "WATCH", "UNWATCH", "SCRIPT", "SUBSCRIBE", "UNSUBSCRIBE", "PSUBSCRIBE", "PUNSUBSCRIBE",
	"SSUBSCRIBE", "SUNSUBSCRIBE", "MONITOR", "TIME", "WAIT", "CLUSTER",
}

func isQuiet(c *observe.Command) bool {
	first, _, _ := strings.Cut(c.Name, " ")
	return slices.Contains(quietCommands, first)
}

// commandShape is the command with the pattern of its keys, "SET cart:{id}". The
// pattern takes the place of the table.
func commandShape(c *observe.Command) *shape {
	s := &shape{verb: strings.ToLower(c.Name)}
	switch {
	case isQuiet(c):
		s.class = ignored
	case c.Write || c.Name == "PUBLISH":
		s.class = write
	}
	var patterns []string
	for _, key := range c.Keys {
		if p := respwire.Pattern(key); !slices.Contains(patterns, p) {
			patterns = append(patterns, p)
		}
	}
	if c.Name == "PUBLISH" && len(c.Args) > 0 {
		patterns = []string{respwire.Pattern(c.Args[0])}
	}
	s.table = strings.Join(patterns, " ")
	s.text = strings.TrimSpace(c.Name + " " + s.table)
	if s.table == "" {
		s.table = c.Name
	}
	return s
}

func loadCommand(c *observe.Command) *query {
	q := &query{shape: commandShape(c), rows: 1, message: c.Err, undone: c.Lost}
	if c.Err != "" {
		q.code, _, _ = strings.Cut(c.Err, " ")
	}
	// DEL and the like answer with the number of keys.
	if n, err := strconv.Atoi(c.Reply); err == nil && slices.Contains([]string{"DEL", "UNLINK", "HDEL", "SREM", "ZREM"}, c.Name) {
		q.rows = n
	}
	if c.Name == "INCR" && c.Err == "" {
		q.returned = []value{{text: c.Reply}} // the usual way to make ids
	}
	for _, arg := range c.Args {
		// What gets cached is mostly JSON, with ids and times in it.
		if v, ok := parseJSON([]byte(arg)); ok && strings.ContainsAny(arg, "{[") {
			q.values = append(q.values, leaves("", v)...)
			continue
		}
		q.values = append(q.values, keyParts(arg)...)
	}
	return q
}

// keyParts splits "cart:42", so that the id in it can be recognized.
func keyParts(arg string) (out []value) {
	for part := range strings.SplitSeq(arg, ":") {
		out = append(out, value{text: part})
	}
	return out
}
