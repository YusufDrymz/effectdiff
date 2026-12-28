package uiserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Trigger asks for a comparison. While one runs, all further requests make one
// more after it.
func (s *Server) Trigger() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Server) work(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
		s.update(func(st *state) { st.Running, st.Log, st.Error = true, []string{}, "" })
		err := s.backend.Run(ctx, progress{s})
		s.update(func(st *state) {
			st.Running = false
			st.Version++
			if err != nil {
				st.Error = err.Error()
			}
		})
	}
}

// logLimit keeps a service that complains about every request from filling
// the page.
const logLimit = 50

// progress collects what a comparison prints.
type progress struct{ s *Server }

func (p progress) Write(b []byte) (int, error) {
	p.s.update(func(st *state) {
		for line := range strings.Lines(string(b)) {
			if line = strings.TrimRight(line, "\r\n"); line != "" {
				st.Log = append(st.Log, line)
			}
		}
		if n := len(st.Log) - logLimit; n > 0 {
			st.Log = st.Log[n:]
		}
	})
	return len(b), nil
}

func (s *Server) update(change func(*state)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.state)
	for ch := range s.watching {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *Server) snapshot() state {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	st.Log = slices.Clone(st.Log)
	return st
}

// events sends the whole state after every change, so that nothing is lost
// when the page connects late or again.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	changed := make(chan struct{}, 1)
	changed <- struct{}{}
	s.mu.Lock()
	s.watching[changed] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.watching, changed)
		s.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	out := http.NewResponseController(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		}
		data, err := json.Marshal(s.snapshot())
		if err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return
		}
		if err := out.Flush(); err != nil {
			return
		}
	}
}
