package observe

import "github.com/YusufDrymz/effectdiff/internal/observe/budget"

// Incomplete reports that values were dropped because there was more to keep
// than the budget of this collector or of a proxy allows.
func (c *Collector) Incomplete() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.incomplete
}

// keep adds e. Beyond the budget the event still counts, without its values.
func (c *Collector) keep(e Event) {
	limit := c.MaxKept
	if limit == 0 {
		limit = budget.Default
	}
	n := int64(size(e))
	dropped := e.Query != nil && e.Query.Dropped || e.Command != nil && e.Command.Dropped
	if c.kept+n > limit {
		strip(&e)
		dropped = true
	} else {
		c.kept += n
	}
	c.incomplete = c.incomplete || dropped
	c.events = append(c.events, e)
}

func size(e Event) (n int) {
	n = budget.Entry
	switch {
	case e.Query != nil:
		q := e.Query
		n += len(q.SQL) + len(q.Message)
		for _, p := range q.Params {
			n += 32 + len(p.Value)
		}
		for _, p := range q.Returned {
			n += 32 + len(p.Value)
		}
	case e.Call != nil:
		n += len(e.Call.URL) + len(e.Call.Body) + len(e.Call.Err)
		for name, values := range e.Call.Header {
			n += len(name)
			for _, v := range values {
				n += len(v)
			}
		}
	case e.Command != nil:
		n += len(e.Command.Reply) + len(e.Command.Err)
		for _, list := range [][]string{e.Command.Args, e.Command.Keys} {
			for _, v := range list {
				n += 16 + len(v)
			}
		}
	case e.Row != nil:
		for _, list := range [][]Column{e.Row.Old, e.Row.New} {
			for _, col := range list {
				n += 48 + len(col.Name) + len(col.Text)
			}
		}
	}
	return n
}

// strip removes the values of e. What e points to is its own copy.
func strip(e *Event) {
	switch {
	case e.Query != nil:
		q := e.Query
		q.SQL, q.Message = budget.Cut(q.SQL), budget.Cut(q.Message)
		q.Params, q.Returned, q.Truncated = nil, nil, true
	case e.Call != nil:
		e.Call.URL, e.Call.Err = budget.Cut(e.Call.URL), budget.Cut(e.Call.Err)
		e.Call.Header, e.Call.Body = nil, nil
	case e.Command != nil:
		e.Command.Reply, e.Command.Err = budget.Cut(e.Command.Reply), budget.Cut(e.Command.Err)
		e.Command.Args, e.Command.Keys = nil, nil
	case e.Row != nil:
		e.Row.Old, e.Row.New, e.Row.Key = nil, nil, nil
	}
}
