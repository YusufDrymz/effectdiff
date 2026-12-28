package main

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

// printer keeps lines from different goroutines apart.
type printer struct {
	mu      sync.Mutex
	w       io.Writer
	queries bool
}

func (p *printer) printf(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintf(p.w, format, args...)
}

func (p *printer) query(version string, q pgwire.Query) {
	if !p.queries {
		return
	}
	p.printf("%s  %8s  %s\n", version, q.Duration.Round(10*time.Microsecond), queryText(q))
}

func (p *printer) call(version string, c observe.Call) {
	if p.queries {
		p.printf("%s  %8s  %s\n", version, c.End.Sub(c.Start).Round(10*time.Microsecond), callText(c))
	}
}

func (p *printer) command(version string, c observe.Command) {
	if p.queries {
		p.printf("%s  %8s  %s\n", version, "", commandText(c))
	}
}

// queryText shows a statement on one line, with its result.
func queryText(q pgwire.Query) string {
	result := strings.Join(q.Tags, ", ")
	switch {
	case q.Aborted:
		result = i18n.T().Trace.ConnectionClosed
	case q.Code != "":
		result = i18n.F(i18n.T().Trace.Error, "code", q.Code, "message", q.Message)
	}
	return strings.Join(strings.Fields(q.SQL), " ") + "  -> " + result
}
