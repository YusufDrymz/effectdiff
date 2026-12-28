package observe

import (
	"net/http"
	"time"
)

// Call is an HTTP request the service sent.
type Call struct {
	Start, End time.Time
	Method     string
	URL        string // with the real host, also when a proxy answered
	Header     http.Header
	Body       []byte
	Status     int
	Err        string // there was no complete answer
	// Truncated means that Body holds only the beginning of what was sent.
	Truncated bool
	// Unrecorded calls were not answered by the real service, nor from a recording.
	Unrecorded bool
}

// Start is when the event began.
func (e Event) Start() time.Time {
	if e.Call != nil {
		return e.Call.Start
	}
	if e.Command != nil {
		return e.Command.Start
	}
	if e.Row != nil {
		return e.Row.Commit
	}
	return e.Query.Start
}
