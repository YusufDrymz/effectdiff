package respwire

import "strings"

// pushed handles what the server sends about channels, and RESP3 pushes. It
// reports false for an ordinary reply.
func (s *session) pushed(v value) bool {
	push := v.typ == '>'
	if !push && (v.typ != '*' || s.resp3) || len(v.items) == 0 {
		return push
	}
	kind := string(v.items[0].text)
	switch kind {
	case "message", "pmessage", "smessage":
		return push || s.subscribed() > 0
	case "subscribe", "psubscribe", "ssubscribe", "unsubscribe", "punsubscribe", "sunsubscribe":
		return s.confirm(kind, v) || push
	}
	return push // "invalidate" and the like
}

func (s *session) subscribed() (n int) {
	for _, set := range s.subs {
		n += len(set)
	}
	return n
}

// confirm handles the answer to a (un)subscribe: one for every channel.
func (s *session) confirm(kind string, v value) bool {
	var p *pending
	if len(s.queue) > 0 && s.queue[0].cmd.Name == strings.ToUpper(kind) {
		p = s.queue[0]
	}
	// An array that looks like one can also be an ordinary reply.
	if len(v.items) != 3 || p == nil && v.typ != '>' && s.subscribed() == 0 {
		return false
	}
	prefix, leaving := strings.CutSuffix(kind, "unsubscribe")
	if !leaving {
		prefix = strings.TrimSuffix(kind, "subscribe")
	}
	set := s.subs[prefix]
	if set == nil {
		set = map[string]bool{}
		s.subs[prefix] = set
	}
	before := len(set)
	if channel := v.items[1]; !channel.null {
		if leaving {
			delete(set, string(channel.text))
		} else {
			set[string(channel.text)] = true
		}
	}
	if p == nil {
		return true // the server ended a subscription on its own
	}
	p.got++
	if p.need == 0 {
		// Without arguments it is one for every channel there was.
		if p.need = len(p.cmd.Args); p.need == 0 {
			p.need = max(1, before)
		}
		p.cmd.Reply, p.cmd.Duration = "OK", s.now().Sub(p.cmd.Start)
		s.report(p)
	}
	if p.got >= p.need {
		s.pop()
		s.flush()
	}
	return true
}
