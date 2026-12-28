package observe

import "time"

// Command is what the service told a key value store.
type Command struct {
	Start time.Time
	Name  string // "SET", "CLIENT SETNAME"
	Args  []string
	Keys  []string
	Write bool
	Reply string // "OK", "3", "(nil)"
	Err   string
	Lost  bool // part of a transaction that did not happen
	// Truncated means that only the beginning of the arguments is known.
	Truncated bool
	// Dropped values: there was more to hold than the budget allows.
	Dropped bool
}

// AddCommand records a command.
func (c *Collector) AddCommand(source string, cmd Command) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last = time.Now()
	c.add(Event{Step: c.stepAt(cmd.Start), Source: source, Command: &cmd})
}
