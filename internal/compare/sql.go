package compare

import (
	"slices"
	"strconv"
	"strings"
)

// shape is a statement without its values. Statements that only differ in
// values, white space, comments or the length of a list have the same text.
type shape struct {
	text  string
	class class
	verb  string // of a write: "insert", "update", ...
	table string // of a write
	slots []slot // where the values were, in order
}

// slot is a value in the statement: a parameter or a literal.
type slot struct {
	param   int // number of the parameter, 0 for a literal
	literal string
	name    string // column, as far as it can be told
}

type class int

const (
	read class = iota
	write
	ignored // transaction control, settings, catalog lookups of drivers
	remote  // not SQL, a call to another service
)

type tokenKind int

const (
	word tokenKind = iota
	quoted
	symbol
	number
	text
	param
)

type token struct {
	kind tokenKind
	text string
}

func isWordStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// tokenize splits SQL. Whatever it cannot read ends up as symbols, the result
// is then less precise but never wrong for equal input.
func tokenize(d dialect, s string) []token {
	out, _ := scan(d, s)
	return out
}

// dialect is the kind of SQL, where that matters for reading it.
type dialect int

const (
	postgres dialect = iota
	mysql            // and MariaDB
)

// dialectOf looks at the name of a dependency, "mysql.main".
func dialectOf(source string) dialect {
	if strings.HasPrefix(source, "mysql.") || strings.HasPrefix(source, "mariadb.") {
		return mysql
	}
	return postgres
}

// span is where a token is in the statement.
type span struct{ from, to int }

func scan(d dialect, s string) (out []token, spans []span) {
	params := 0
	for i := 0; i < len(s); {
		from := i
		c := s[i]
		rest := s[i:]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++
		case strings.HasPrefix(rest, "--") || d == mysql && c == '#':
			if n := strings.IndexByte(rest, '\n'); n >= 0 {
				i += n
			} else {
				i = len(s)
			}
		case strings.HasPrefix(rest, "/*"):
			i += comment(rest)
		case d == mysql && c == '?':
			params++
			out = append(out, token{param, strconv.Itoa(params)})
			i++
		case d == mysql && c == '`':
			value, n := quotedText(rest, false)
			out = append(out, token{quoted, strings.ToLower(value)})
			i += n
		case c == '\'' || d == mysql && c == '"':
			value, n := quotedText(rest, d == mysql)
			out = append(out, token{text, value})
			i += n
		case (c == 'E' || c == 'e') && len(rest) > 1 && rest[1] == '\'':
			value, n := quotedText(rest[1:], true)
			out = append(out, token{text, value})
			i += n + 1
		case c == '"':
			n := strings.IndexByte(rest[1:], '"') + 2
			if n < 2 {
				n = len(rest)
			}
			out = append(out, token{quoted, strings.Trim(rest[:n], `"`)})
			i += n
		case c == '$' && len(rest) > 1 && isDigit(rest[1]):
			n := 1
			for n < len(rest) && isDigit(rest[n]) {
				n++
			}
			out = append(out, token{param, rest[1:n]})
			i += n
		case c == '$':
			if value, n := dollarText(rest); n > 0 {
				out = append(out, token{text, value})
				i += n
			} else {
				out = append(out, token{symbol, "$"})
				i++
			}
		case isDigit(c) || c == '.' && len(rest) > 1 && isDigit(rest[1]):
			n := 1
			for n < len(rest) && (isDigit(rest[n]) || isWordStart(rest[n]) || rest[n] == '.' ||
				(rest[n] == '-' || rest[n] == '+') && (rest[n-1] == 'e' || rest[n-1] == 'E')) {
				n++
			}
			out = append(out, token{number, rest[:n]})
			i += n
		case isWordStart(c):
			n := 1
			for n < len(rest) && (isWordStart(rest[n]) || isDigit(rest[n]) || rest[n] == '$') {
				n++
			}
			out = append(out, token{word, strings.ToLower(rest[:n])})
			i += n
		default:
			n := 1
			for _, op := range []string{"::", "<=", ">=", "<>", "!=", "||", "->>", "->"} {
				if strings.HasPrefix(rest, op) {
					n = len(op)
					break
				}
			}
			out = append(out, token{symbol, rest[:n]})
			i += n
		}
		if len(out) > len(spans) {
			spans = append(spans, span{from, i})
		}
	}
	return out, spans
}

// comment returns the length of a block comment, which can be nested.
func comment(s string) int {
	depth := 0
	for i := 0; i+1 < len(s); i++ {
		switch s[i : i+2] {
		case "/*":
			depth++
			i++
		case "*/":
			depth--
			i++
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(s)
}

func quotedText(s string, escapes bool) (value string, n int) {
	var b strings.Builder
	quote := s[0]
	for i := 1; i < len(s); i++ {
		switch {
		case s[i] == quote && i+1 < len(s) && s[i+1] == quote:
			b.WriteByte(quote)
			i++
		case s[i] == quote:
			return b.String(), i + 1
		case escapes && s[i] == '\\' && i+1 < len(s):
			b.WriteString(s[i : i+2])
			i++
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String(), len(s)
}

func dollarText(s string) (value string, n int) {
	end := strings.IndexByte(s[1:], '$')
	if end < 0 {
		return "", 0
	}
	tag := s[:end+2]
	for _, c := range []byte(tag[1 : len(tag)-1]) {
		if !isWordStart(c) && !isDigit(c) {
			return "", 0
		}
	}
	body := s[len(tag):]
	stop := strings.Index(body, tag)
	if stop < 0 {
		return "", 0
	}
	return body[:stop], len(tag)*2 + stop
}

func isValue(t token) bool { return t.kind == number || t.kind == text || t.kind == param }

// parseSQL finds the shape of a statement.
func parseSQL(d dialect, sql string) *shape {
	tokens := tokenize(d, sql)
	for len(tokens) > 0 && tokens[len(tokens)-1] == (token{symbol, ";"}) {
		tokens = tokens[:len(tokens)-1]
	}
	s := &shape{}
	names := insertColumns(tokens)
	var out []string
	for i, t := range tokens {
		if !isValue(t) {
			if t.kind == quoted && t.text != strings.ToLower(t.text) {
				t.text = `"` + t.text + `"`
			}
			out = append(out, t.text)
			continue
		}
		// A minus belongs to the number unless it is a subtraction.
		if n := len(out); t.kind == number && n > 0 && out[n-1] == "-" && (n < 2 || slices.Contains([]string{"(", ",", "=", "<", ">", "<=", ">=", "<>", "!="}, out[n-2])) {
			out = out[:n-1]
			t.text = "-" + t.text
		}
		sl := slot{literal: t.text, name: names[i]}
		if t.kind == param {
			sl.param, _ = strconv.Atoi(t.text)
			sl.literal = ""
		}
		if sl.name == "" {
			sl.name = comparedWith(tokens, i)
		}
		s.slots = append(s.slots, sl)
		out = append(out, "?")
	}
	s.text = strings.Join(collapse(out), " ")
	s.classify(tokens)
	return s
}

// collapse shortens "( ? , ? , ? )" to "( ? )" and repeated groups to one, so
// that the number of values does not matter.
func collapse(in []string) []string {
	var out []string
	for _, t := range in {
		out = append(out, t)
		for {
			n := len(out)
			if n >= 3 && out[n-1] == "?" && out[n-2] == "," && out[n-3] == "?" {
				out = out[:n-2]
				continue
			}
			if t == ")" && n >= 7 && slices.Equal(out[n-7:], []string{"(", "?", ")", ",", "(", "?", ")"}) {
				out = out[:n-4]
				continue
			}
			break
		}
	}
	return out
}

// insertColumns names the values of INSERT INTO t (a, b) VALUES (?, ?), (?, ?).
func insertColumns(tokens []token) map[int]string {
	names := map[int]string{}
	into := slices.Index(tokens, token{word, "into"})
	values := slices.Index(tokens, token{word, "values"})
	if into < 0 || values < into {
		return names
	}
	var columns []string
	open := false
	for _, t := range tokens[into:values] {
		switch {
		case t == token{symbol, "("}:
			open = true
		case t == token{symbol, ")"}:
			open = false
		case open && (t.kind == word || t.kind == quoted):
			columns = append(columns, t.text)
		}
	}
	depth, column := 0, 0
	for i := values + 1; i < len(tokens); i++ {
		switch t := tokens[i]; {
		case t == token{symbol, "("}:
			if depth++; depth == 1 {
				column = 0
			}
		case t == token{symbol, ")"}:
			depth--
		case t == token{symbol, ","} && depth == 1:
			column++
		case depth == 0 && t.kind == word:
			return names // ON CONFLICT, RETURNING
		case isValue(t) && depth > 0 && column < len(columns):
			names[i] = columns[column]
		}
	}
	return names
}

// comparedWith names the value in "column = ?", "column IN (?, ?)" and the like.
func comparedWith(tokens []token, i int) string {
	for i--; i >= 0; i-- {
		switch t := tokens[i]; {
		case t.kind == symbol && slices.Contains([]string{"(", "-", "=", "<", ">", "<=", ">=", "<>", "!="}, t.text):
		case t.kind == word && slices.Contains([]string{"in", "any", "all", "not", "like", "ilike"}, t.text):
		case t.kind == word && slices.Contains([]string{"values", "select", "and", "or", "where", "limit", "offset", "coalesce"}, t.text):
			return ""
		case t.kind == word || t.kind == quoted:
			return t.text
		default:
			return ""
		}
	}
	return ""
}

var control = []string{
	"begin", "start", "commit", "end", "rollback", "abort", "savepoint", "release", "set", "reset", "show", "use",
	"discard", "deallocate", "prepare", "listen", "unlisten", "lock", "explain", "fetch", "move", "close", "declare",
}

func (s *shape) classify(tokens []token) {
	first := ""
	for _, t := range tokens {
		if t.kind == word {
			first = t.text
			break
		}
	}
	switch {
	case first == "" || slices.Contains(control, first):
		s.class = ignored
		return
	case slices.ContainsFunc(tokens, func(t token) bool {
		return t.kind == word && (t.text == "pg_catalog" || t.text == "information_schema" || t.text == "pg_type")
	}):
		s.class = ignored
		return
	}
	// The table follows the verb, also inside a WITH query.
	for i, t := range tokens {
		if t.kind != word {
			continue
		}
		skip := 0
		switch t.text {
		case "insert", "merge", "replace", "delete": // into, from
			// "replace" is also a function of MySQL and PostgreSQL.
			if t.text == "replace" && t.text != first {
				continue
			}
			skip = 1
			for i+skip < len(tokens) && tokens[i+skip].kind == word && slices.Contains([]string{"into", "from", "ignore", "low_priority", "quick", "delayed", "high_priority"}, tokens[i+skip].text) {
				skip++
			}
		case "update":
			if i > 0 && tokens[i-1].kind == word && (tokens[i-1].text == "for" || tokens[i-1].text == "do" || tokens[i-1].text == "key") {
				continue // SELECT ... FOR UPDATE, ON CONFLICT DO UPDATE
			}
			skip = 1
		case "copy", "truncate":
			if t.text == "copy" && !slices.Contains(tokens, token{word, "from"}) {
				continue
			}
			skip = 1
		case "call", "do", "create", "alter", "drop", "notify", "refresh", "grant", "revoke", "comment":
			if t.text != first {
				continue
			}
			skip = 1
		default:
			continue
		}
		if i > 0 && first != t.text && first != "with" {
			continue
		}
		s.class, s.verb, s.table = write, t.text, tableAt(tokens, i+skip)
		return
	}
}

func tableAt(tokens []token, i int) string {
	for i < len(tokens) && tokens[i].kind == word && (tokens[i].text == "only" || tokens[i].text == "table") {
		i++
	}
	name := ""
	for ; i < len(tokens) && (tokens[i].kind == word || tokens[i].kind == quoted); i += 2 {
		name = tokens[i].text // the last part of schema.table
		if i+1 >= len(tokens) || tokens[i+1] != (token{symbol, "."}) {
			break
		}
	}
	return name
}
