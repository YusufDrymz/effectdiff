// Package uiserver shows the last result in the browser, on this machine only,
// and lets the page run a comparison and accept findings.
package uiserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/htmlreport"
)

// Backend is what the page works with.
type Backend struct {
	// Result is the last result, nil when there is none yet.
	Result func() (any, error)
	// Run compares and writes what it is doing to progress.
	Run func(ctx context.Context, progress io.Writer) error
	// Accept marks the findings with these fingerprints as intended.
	Accept func(fingerprints []string, reason string) error
}

// Server serves one page. Anything on this machine can reach a port, and so can
// any web page in the browser of the user, so every request has to prove that
// it comes from the page this server opened.
type Server struct {
	backend Backend
	token   string
	port    string
	wake    chan struct{}

	mu       sync.Mutex
	state    state
	watching map[chan struct{}]bool
}

// state is what the page is told while it is open.
type state struct {
	Version int      `json:"version"` // counts up when the result may have changed
	Running bool     `json:"running"`
	Log     []string `json:"log"`
	Error   string   `json:"error"`
}

// New returns a server for the listener on port, which has to be on the
// loopback interface.
func New(backend Backend, port int) *Server {
	token := make([]byte, 24)
	_, _ = rand.Read(token) // never fails
	return &Server{
		backend: backend, token: hex.EncodeToString(token), port: fmt.Sprint(port),
		wake: make(chan struct{}, 1), watching: map[chan struct{}]bool{},
		state: state{Version: 1, Log: []string{}},
	}
}

// URL is the address that opens the page.
func (s *Server) URL() string { return "http://127.0.0.1:" + s.port + "/?token=" + s.token }

// cookie carries the port in its name: cookies do not, and two of these servers
// must not overwrite each other.
func (s *Server) cookie() string { return "effectdiff_" + s.port }

// Handler checks every request before it does anything.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.HandleFunc("GET /api/result", s.result)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("POST /api/run", s.run)
	mux.HandleFunc("POST /api/accept", s.accept)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		if status, why := s.refuse(r); status != 0 {
			http.Error(w, why, status)
			return
		}
		if token := r.URL.Query().Get("token"); r.URL.Path == "/" && s.is(token) {
			http.SetCookie(w, &http.Cookie{Name: s.cookie(), Value: s.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			// Out of the address bar and the history.
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if c, err := r.Cookie(s.cookie()); err != nil || !s.is(c.Value) {
			http.Error(w, "open the link that effectdiff printed", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) is(token string) bool {
	return subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) == 1
}

// refuse looks at where a request comes from. The status is 0 for a good one.
func (s *Server) refuse(r *http.Request) (int, string) {
	// A foreign name that resolves to this machine (DNS rebinding) shows here.
	if r.Host != net.JoinHostPort("127.0.0.1", s.port) && r.Host != net.JoinHostPort("localhost", s.port) {
		return http.StatusForbidden, "unknown host"
	}
	// The port is part of the origin, other local servers are foreign too.
	origin := r.Header.Get("Origin")
	if origin != "" && origin != "http://"+r.Host || origin == "" && r.Method != http.MethodGet && r.Method != http.MethodHead {
		return http.StatusForbidden, "foreign origin"
	}
	if site := r.Header.Get("Sec-Fetch-Site"); r.URL.Path != "/" && site != "" && site != "same-origin" && site != "none" {
		return http.StatusForbidden, "foreign site"
	}
	if r.Method == http.MethodPost {
		// A form of another page cannot send this type.
		if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
			return http.StatusUnsupportedMediaType, "send application/json"
		}
	}
	return 0, ""
}

var (
	// The page may talk to this server and nothing else. The file on disk keeps
	// the policy that lets it talk to nobody.
	policy     = []byte("default-src 'none';")
	livePolicy = []byte("default-src 'none'; connect-src 'self';")
	resultTag  = []byte(`<script type="application/json" id="result">`)
)

// render is the page of the report with the one global that tells it that
// there is a server behind it.
func render(result any, version int) ([]byte, error) {
	page, err := htmlreport.Render(result)
	if err != nil {
		return nil, err
	}
	if !bytes.Contains(page, policy) || !bytes.Contains(page, resultTag) {
		return nil, errors.New("the report page does not look as expected")
	}
	page = bytes.Replace(page, policy, livePolicy, 1)
	global := fmt.Appendf(nil, "<script>window.effectdiff={version:%d}</script>\n", version)
	return bytes.Replace(page, resultTag, append(global, resultTag...), 1), nil
}

func (s *Server) page(w http.ResponseWriter, _ *http.Request) {
	version := s.snapshot().Version // before the result, to err towards loading again
	result, err := s.backend.Result()
	if err == nil {
		var page []byte
		if page, err = render(result, version); err == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(page)
			return
		}
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func (s *Server) result(w http.ResponseWriter, _ *http.Request) {
	result, err := s.backend.Result()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func (s *Server) run(w http.ResponseWriter, _ *http.Request) {
	s.Trigger()
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) accept(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Fingerprints []string `json:"fingerprints"`
		Reason       string   `json:"reason"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.backend.Accept(in.Fingerprints, in.Reason); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	s.update(func(st *state) { st.Version++ })
	w.WriteHeader(http.StatusNoContent)
}

// Serve answers on l until ctx ends. A comparison that is running then is
// waited for, it has containers and checkouts to remove.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	// Requests end with ctx, the stream of events would never end otherwise.
	ctx, cancel := context.WithCancel(ctx)
	srv := &http.Server{
		Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.work(ctx)
	}()
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Serve(l) }()
	var err error
	select {
	case err = <-stopped:
	case <-ctx.Done():
	}
	cancel()
	_ = srv.Close()
	<-done
	return err
}
