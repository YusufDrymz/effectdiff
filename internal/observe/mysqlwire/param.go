package mysqlwire

import (
	"fmt"
	"math"
	"strconv"
)

// Types with a binary form of their own. All others are length encoded strings.
const (
	typeTiny      = 0x01
	typeShort     = 0x02
	typeLong      = 0x03
	typeFloat     = 0x04
	typeDouble    = 0x05
	typeNull      = 0x06
	typeTimestamp = 0x07
	typeLongLong  = 0x08
	typeInt24     = 0x09
	typeDate      = 0x0a
	typeTime      = 0x0b
	typeDatetime  = 0x0c
	typeYear      = 0x0d
)

// readValue reads one value in the binary protocol and returns it as text.
func readValue(r *reader, t paramType) string {
	integer := func(n int) string {
		v := r.uint(n)
		if t.unsigned {
			return strconv.FormatUint(v, 10)
		}
		shift := 64 - 8*n
		return strconv.FormatInt(int64(v<<shift)>>shift, 10)
	}
	switch t.typ {
	case typeTiny:
		return integer(1)
	case typeShort, typeYear:
		return integer(2)
	case typeLong, typeInt24:
		return integer(4)
	case typeLongLong:
		return integer(8)
	case typeFloat:
		return strconv.FormatFloat(float64(math.Float32frombits(uint32(r.uint(4)))), 'g', -1, 32)
	case typeDouble:
		return strconv.FormatFloat(math.Float64frombits(r.uint(8)), 'g', -1, 64)
	case typeDate, typeDatetime, typeTimestamp:
		return readDate(r, t.typ)
	case typeTime:
		return readTime(r)
	case typeNull:
		return ""
	}
	return string(r.bytes())
}

// readDate reads a value of 0, 4, 7 or 11 bytes. What is left out is zero.
func readDate(r *reader, typ byte) string {
	v := reader{b: r.take(int(r.uint(1))), ok: true}
	part := func(n int) uint64 {
		if len(v.b) < n {
			return 0
		}
		return v.uint(n)
	}
	year, month, day := part(2), part(1), part(1)
	s := fmt.Sprintf("%04d-%02d-%02d", year, month, day)
	if typ == typeDate {
		return s
	}
	hour, minute, second := part(1), part(1), part(1)
	return s + fmt.Sprintf(" %02d:%02d:%02d", hour, minute, second) + micros(part(4))
}

// readTime reads a value of 0, 8 or 12 bytes.
func readTime(r *reader) string {
	b := r.take(int(r.uint(1)))
	if len(b) < 8 {
		return "00:00:00"
	}
	v := reader{b: b, ok: true}
	sign := ""
	if v.uint(1) == 1 {
		sign = "-"
	}
	hours := v.uint(4)*24 + v.uint(1)
	minute, second := v.uint(1), v.uint(1)
	var fraction uint64
	if len(v.b) >= 4 {
		fraction = v.uint(4)
	}
	return fmt.Sprintf("%s%02d:%02d:%02d", sign, hours, minute, second) + micros(fraction)
}

func micros(n uint64) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(".%06d", n)
}

// readParams reads the NULL bitmap, the types and the values of count
// parameters. named is set when every type is followed by a name, long holds the
// values that were sent ahead. types are those of the previous execution, the
// ones to remember are returned.
func readParams(r *reader, count int, named bool, types []paramType, long map[int][]byte) ([]Param, []paramType) {
	// Every parameter takes at least a bit, more cannot be in the message.
	if count < 0 || count > 8*len(r.b) {
		r.ok = false
		return nil, types
	}
	nulls := r.take((count + 7) / 8)
	if r.uint(1) == 1 {
		types = nil
		for range count {
			typ, flags := byte(r.uint(1)), byte(r.uint(1))
			if named {
				r.bytes()
			}
			if !r.ok {
				return nil, nil
			}
			types = append(types, paramType{typ: typ, unsigned: flags&0x80 != 0})
		}
	}
	if !r.ok || len(types) < count {
		r.ok = false
		return nil, types
	}
	params := make([]Param, 0, count)
	for i := range count {
		p := Param{Type: types[i].typ, Unsigned: types[i].unsigned}
		if data, sent := long[i]; sent {
			p.Text = string(data)
		} else if p.Null = nulls[i/8]&(1<<(i%8)) != 0 || p.Type == typeNull; !p.Null {
			p.Text = readValue(r, types[i])
		}
		if !r.ok {
			break
		}
		params = append(params, p)
	}
	return params, types
}
