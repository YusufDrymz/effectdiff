package observe

import "time"

// RowChange is a row that was really written, whatever statement, trigger or
// cascade did it.
type RowChange struct {
	Commit time.Time
	Table  string
	Op     string // insert, update, delete or truncate
	// New is the row afterwards, Old what is known of it before.
	Old, New []Column
	Key      []string // columns of the primary key
}

// Column is a value in a row.
type Column struct {
	Name, Text string
	Null       bool
	Unchanged  bool // the value was not sent because it stayed the same
}

// AddRows records what was written during the current step. Call it after
// Settle, the changes of a transaction are known once it is committed.
func (c *Collector) AddRows(source string, changes []RowChange) {
	c.mu.Lock()
	defer c.mu.Unlock()
	step := len(c.steps) - 1 // NoStep before the first one
	for _, r := range changes {
		c.events = append(c.events, Event{Step: step, Source: source, Row: &r})
	}
}
