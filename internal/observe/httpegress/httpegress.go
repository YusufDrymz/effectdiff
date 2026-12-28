// Package httpegress is a proxy for the outgoing HTTP calls of a service.
//
// It reports every call and answers it: from the real upstream, from a
// recording or from a stub. A host that no target names is never called unless
// it is on this machine, so a test run cannot reach a real system by surprise.
//
// Not supported: WebSocket and other protocol upgrades, and requests that are
// still being sent while the answer arrives (gRPC streaming from the client).
package httpegress

import (
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

// Call is one request of the service and what came of it. Secrets in URL,
// Header and Body are replaced with "(hidden)".
type Call struct {
	Start    time.Time
	Duration time.Duration
	Method   string
	// URL is the URL as meant: it names the upstream also when the request came
	// in through the local address of a target.
	URL    string
	Header http.Header
	Body   []byte // decompressed if it was gzip
	Status int
	Err    string // set when there was no complete answer
	// Truncated reports that Body was longer than what is kept.
	Truncated bool
	// Unrecorded reports a call that had to be answered without the upstream and
	// had no recording: the answer is made up.
	Unrecorded bool
}

// Mode says where the answers of a target come from.
type Mode string

// The modes a target can have.
const (
	ModeLive     Mode = "live"
	ModeRecorded Mode = "recorded"
	ModeStub     Mode = "stub"
)

// Target is one dependency the service calls.
type Target struct {
	Name     string
	Upstream *url.URL
	Mode     Mode
	Stubs    []Stub
}

// Stub is a fixed answer.
type Stub struct {
	Method string // empty means any
	Path   string // a path.Match pattern
	Status int    // 200 if zero
	Header map[string]string
	Body   []byte
}

// Proxy answers the calls of one service. Set the fields before serving.
type Proxy struct {
	Targets []Target
	Store   *Store
	CA      *CA // needed to see inside HTTPS in forward mode
	// Record calls the upstream of every target that is not a stub and keeps the
	// answer in Store.
	Record bool
	// OnCall is called once per call, before the service has the whole answer.
	// It is called from many goroutines.
	OnCall  func(target string, c Call)
	OnError func(error)
	// Transport reaches the upstreams. The default one is used if nil.
	Transport http.RoundTripper

	mu      sync.Mutex
	closed  bool
	servers []*http.Server
	conns   map[net.Conn]struct{} // taken over from a server by CONNECT
	inner   *connListener
	played  map[playKey]bool
	wg      sync.WaitGroup
	busy    atomic.Int64
	once    sync.Once
	rt      http.RoundTripper
}

// Busy reports whether a call is in flight.
func (p *Proxy) Busy() bool { return p.busy.Load() > 0 }

// Close ends all listeners and connections and waits for the calls in flight.
func (p *Proxy) Close() {
	p.mu.Lock()
	p.closed = true
	servers := p.servers
	for c := range p.conns {
		_ = c.Close()
	}
	p.mu.Unlock()
	for _, s := range servers {
		_ = s.Close()
	}
	p.wg.Wait()
}

func (p *Proxy) report(err error) {
	if p.OnError != nil {
		p.OnError(err)
	}
}

// enter counts a handler so that Close can wait for it.
func (p *Proxy) enter() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.wg.Add(1)
	return true
}

func (p *Proxy) transport() http.RoundTripper {
	p.once.Do(func() {
		if p.rt = p.Transport; p.rt != nil {
			return
		}
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.DisableCompression = true // the service gets what the upstream sends
		p.rt = t
	})
	return p.rt
}
