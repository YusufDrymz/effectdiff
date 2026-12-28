// Package budget bounds the memory that observing takes. The limits of single
// messages do not help against many of them.
package budget

import (
	"strings"
	"sync/atomic"
)

const (
	// Default is the limit where none is set.
	Default = 256 << 20
	// Entry is charged for every entry on top of what it holds.
	Entry = 256
	// keep is what stays of a text that does not fit.
	keep = 200
)

// Queue counts the bytes held for messages that are not answered yet. All
// connections of a proxy share it. A nil Queue has no limit.
type Queue struct {
	Max  int64 // Default if zero
	used atomic.Int64
}

// Take charges n bytes. When they do not fit nothing is charged.
func (q *Queue) Take(n int) bool {
	if q == nil {
		return true
	}
	limit := q.Max
	if limit == 0 {
		limit = Default
	}
	if q.used.Add(int64(n)) > limit {
		q.used.Add(int64(-n))
		return false
	}
	return true
}

// Give returns what was taken.
func (q *Queue) Give(n int) {
	if q != nil {
		q.used.Add(int64(-n))
	}
}

// Used is the number of bytes taken.
func (q *Queue) Used() int64 { return q.used.Load() }

// Cut shortens s. The result does not hold on to the memory of s.
func Cut(s string) string {
	if len(s) <= keep {
		return s
	}
	return strings.Clone(s[:keep])
}
