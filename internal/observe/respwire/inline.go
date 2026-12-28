package respwire

import (
	"strconv"
	"strings"
)

// inline handles a command typed as a plain line, as with telnet.
func (p *parser) inline(line []byte) error {
	words, ok := splitLine(line)
	if !ok {
		return errProtocol
	}
	if len(words) == 0 {
		return nil
	}
	v := value{typ: '*', count: len(words)}
	for _, w := range words {
		item := value{typ: '$', size: len(w), cut: len(w) > p.keep}
		item.text = w[:min(len(w), p.keep)]
		v.items = append(v.items, item)
	}
	return p.emit(v)
}

// splitLine splits like the server does: words may be in double quotes with
// escapes, or in single quotes.
func splitLine(line []byte) (words [][]byte, ok bool) {
	space := func(c byte) bool { return strings.IndexByte(" \t\r\n\v\f\x00", c) >= 0 }
	for i := 0; ; {
		for i < len(line) && space(line[i]) {
			i++
		}
		if i == len(line) {
			return words, true
		}
		word := []byte{}
		var quote byte
		for ; i < len(line); i++ {
			c := line[i]
			switch {
			case quote == 0 && space(c):
			case quote == 0 && (c == '"' || c == '\''):
				quote = c
				continue
			case quote != 0 && c == quote:
				if i+1 < len(line) && !space(line[i+1]) {
					return nil, false
				}
				quote = 0
				i++
			case quote == '"' && c == '\\' && i+1 < len(line):
				i++
				if line[i] == 'x' && i+2 < len(line) {
					if n, err := strconv.ParseUint(string(line[i+1:i+3]), 16, 8); err == nil {
						word = append(word, byte(n))
						i += 2
						continue
					}
				}
				word = append(word, unescape(line[i]))
				continue
			case quote == '\'' && c == '\\' && i+1 < len(line) && line[i+1] == '\'':
				i++
				word = append(word, '\'')
				continue
			default:
				word = append(word, c)
				continue
			}
			break
		}
		if quote != 0 {
			return nil, false
		}
		words = append(words, word)
	}
}

func unescape(c byte) byte {
	switch c {
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	case 'b':
		return '\b'
	case 'a':
		return '\a'
	}
	return c
}
