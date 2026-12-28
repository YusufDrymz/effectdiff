package respwire

import "github.com/YusufDrymz/effectdiff/internal/observe/budget"

// charge counts what p holds against the budget. What does not fit is dropped,
// the command is still reported.
func (s *session) charge(p *pending) {
	n := budget.Entry
	for _, arg := range p.cmd.Args {
		n += 24 + len(arg)
	}
	for _, key := range p.cmd.Keys {
		n += 16 + len(key)
	}
	if s.queued.Take(n) {
		p.size = n
		return
	}
	// Some commands say how the ones after them are read, those keep their
	// arguments.
	switch p.cmd.Name {
	case "SELECT", "HELLO", "CLIENT REPLY", "SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE",
		"UNSUBSCRIBE", "PUNSUBSCRIBE", "SUNSUBSCRIBE":
	default:
		p.cmd.Args, p.cmd.Keys = nil, nil
	}
	p.cmd.Truncated, p.cmd.Dropped = true, true
}

// release gives back what is still queued or held. Calling report does the same
// for one command.
func (s *session) release() {
	for _, list := range [][]*pending{s.queue, s.held} {
		for _, p := range list {
			s.queued.Give(p.size)
			p.size = 0
		}
	}
}
