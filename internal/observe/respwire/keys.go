package respwire

import (
	"bytes"
	"strconv"
)

type command struct {
	write    bool
	blocking bool // may wait for another client
	keys     []keySpec
}

// keySpec is a key spec of the server: where the search for keys begins and how
// they follow from there. Positions count the name as 0.
type keySpec struct {
	pos     int    // where to begin, without a keyword
	keyword string // otherwise the keys follow this word
	from    int    // where the search for it starts, from the end if negative

	// A range of keys: up to last, relative to the first one, or counted from
	// the end if negative. With limit only that fraction of the rest.
	last, step, limit int

	counted         bool // the number of keys is an argument
	countAt, offset int  // where the number and the first key are
}

func span(pos, last, step, limit int) keySpec {
	return keySpec{pos: pos, last: last, step: step, limit: limit}
}

func after(keyword string, from, last, step, limit int) keySpec {
	return keySpec{keyword: keyword, from: from, last: last, step: step, limit: limit}
}

func counted(pos, countAt, offset, step int) keySpec {
	return keySpec{pos: pos, counted: true, countAt: countAt, offset: offset, step: step}
}

// containers are the commands that have subcommands.
var containers = map[string]bool{}

func init() {
	for name := range commands {
		for i := range name {
			if name[i] == ' ' {
				containers[name[:i]] = true
			}
		}
	}
}

func word(b []byte, w string) bool { return bytes.EqualFold(b, []byte(w)) }

// find returns the positions of the keys of one spec.
func (k keySpec) find(argv [][]byte) (out []int) {
	n, pos := len(argv), k.pos
	if k.keyword != "" {
		pos = 0
		i, step := k.from, 1
		if k.from < 0 {
			i, step = n+k.from, -1
		}
		for ; i > 0 && i < n; i += step {
			if word(argv[i], k.keyword) {
				pos = i + 1
				break
			}
		}
		if pos == 0 {
			return nil
		}
	}
	if k.counted {
		if pos+k.countAt >= n {
			return nil
		}
		count, err := strconv.Atoi(string(argv[pos+k.countAt]))
		if err != nil {
			return nil
		}
		for i := pos + k.offset; count > 0 && i < n; i += k.step {
			out = append(out, i)
			count--
		}
		return out
	}
	last := pos + k.last
	switch {
	case k.last < 0 && k.limit > 1:
		last = pos + (n-pos)/k.limit - 1
	case k.last < 0:
		last = n + k.last
	}
	for i := pos; i <= last && i < n; i += max(1, k.step) {
		out = append(out, i)
	}
	return out
}

// analyze finds the keys and says whether the command writes and may block. The
// server marks the specs of a few commands as incomplete, those are read here.
func analyze(name string, c command, argv [][]byte) (keys []int, write, blocking bool) {
	switch name {
	case "XREAD", "XREADGROUP":
		keys, blocking = streams(argv)
		return keys, c.write, blocking
	case "SORT", "SORT_RO", "GEORADIUS", "GEORADIUSBYMEMBER":
		if len(argv) < 2 {
			return nil, false, false
		}
		keys = []int{1}
		// These only write when they are told where to store the result.
		if dest := destination(name, argv); dest > 0 {
			return append(keys, dest), true, false
		}
		return keys, false, false
	case "MIGRATE":
		return migrated(argv), c.write, false
	}
	for _, k := range c.keys {
		keys = append(keys, k.find(argv)...)
	}
	return keys, c.write, c.blocking
}

// streams reads "[GROUP g c] [COUNT n] [BLOCK ms] [NOACK] STREAMS key... id...".
func streams(argv [][]byte) (keys []int, blocking bool) {
	for i := 1; i < len(argv); i++ {
		switch {
		case word(argv[i], "GROUP"):
			i += 2
		case word(argv[i], "COUNT"), word(argv[i], "CLAIM"):
			i++
		case word(argv[i], "BLOCK"):
			blocking = true
			i++
		case word(argv[i], "STREAMS"):
			for j := range (len(argv) - i - 1) / 2 {
				keys = append(keys, i+1+j)
			}
			return keys, blocking
		}
	}
	return nil, blocking
}

// destination returns the position of the key after STORE, the last one wins.
func destination(name string, argv [][]byte) (dest int) {
	i := 2
	switch name {
	case "GEORADIUS": // key longitude latitude radius unit
		i = 6
	case "GEORADIUSBYMEMBER": // key member radius unit
		i = 5
	}
	for ; i < len(argv); i++ {
		switch {
		case word(argv[i], "LIMIT"):
			i += 2
		case word(argv[i], "BY"), word(argv[i], "GET"), word(argv[i], "COUNT"):
			i++
		case (word(argv[i], "STORE") || word(argv[i], "STOREDIST")) && i+1 < len(argv):
			i++
			dest = i
		}
	}
	return dest
}

// migrated reads "host port key|"" db timeout [...] [KEYS key...]".
func migrated(argv [][]byte) (keys []int) {
	if len(argv) > 3 && len(argv[3]) > 0 {
		keys = []int{3}
	}
	for i := 6; i < len(argv); i++ {
		switch {
		case word(argv[i], "AUTH"):
			i++
		case word(argv[i], "AUTH2"):
			i += 2
		case word(argv[i], "KEYS"):
			for j := i + 1; j < len(argv); j++ {
				keys = append(keys, j)
			}
			return keys
		}
	}
	return keys
}
