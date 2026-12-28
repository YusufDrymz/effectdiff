package httpegress

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// Store holds the recorded answers: a directory with one JSON file per target,
// made to be committed. Secrets are hidden before anything gets in.
type Store struct {
	dir string

	mu      sync.Mutex
	targets map[string][]entry
	changed map[string]bool
	// fresh marks what was recorded since Open. The first recording of a method,
	// path and query replaces the old ones.
	fresh map[string]bool
}

type file struct {
	Entries []entry `json:"entries"`
}

type entry struct {
	Method   string  `json:"method"`
	Path     string  `json:"path"`
	Query    string  `json:"query,omitempty"`
	Request  message `json:"request"`
	Status   int     `json:"status"`
	Response message `json:"response"`
}

// message has its body in the most readable of three forms.
type message struct {
	Header map[string][]string `json:"header,omitempty"`
	JSON   json.RawMessage     `json:"json,omitempty"`
	Text   string              `json:"text,omitempty"`
	Base64 []byte              `json:"base64,omitempty"`
}

func newMessage(header map[string][]string, body []byte) message {
	m := message{Header: header}
	switch {
	case len(body) == 0:
	case json.Valid(body) && utf8.Valid(body):
		m.JSON = body
	case utf8.Valid(body):
		m.Text = string(body)
	default:
		m.Base64 = body
	}
	return m
}

func (m message) body() []byte {
	switch {
	case m.JSON != nil:
		var b bytes.Buffer
		if json.Compact(&b, m.JSON) != nil {
			return m.JSON
		}
		return b.Bytes()
	case m.Text != "":
		return []byte(m.Text)
	}
	return m.Base64
}

// Open reads the recordings in dir. The directory may not exist yet.
func Open(dir string) (*Store, error) {
	s := &Store{dir: dir, targets: map[string][]entry{}, changed: map[string]bool{}, fresh: map[string]bool{}}
	files, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open recordings: %w", err)
	}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || f.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			return nil, fmt.Errorf("open recordings: %w", err)
		}
		var content file
		if err := json.Unmarshal(b, &content); err != nil {
			return nil, fmt.Errorf("open recordings: %s: %w", f.Name(), err)
		}
		s.targets[name] = content.Entries
	}
	return s, nil
}

// Save writes the targets that got new recordings.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.changed {
		if err := s.write(name); err != nil {
			return fmt.Errorf("save recordings of %s: %w", name, err)
		}
		delete(s.changed, name)
	}
	return nil
}

func (s *Store) write(name string) error {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(file{s.targets[name]}); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".save-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone already after the rename
	_, err = tmp.Write(b.Bytes())
	if err = errors.Join(err, tmp.Chmod(0o644), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.dir, name+".json"))
}

func (s *Store) add(target string, r request, status int, header map[string][]string, body []byte) error {
	if target == "" || target != filepath.Base(target) || strings.HasPrefix(target, ".") {
		return fmt.Errorf("record: %q cannot be a file name", target)
	}
	h := r.hider // the answer may repeat a secret of the request
	out := h.header(header)
	for _, name := range []string{"Content-Length", "Date"} {
		delete(out, name) // wrong or noise at replay
	}
	body, contentType := h.body(out.Get("Content-Type"), body)
	if contentType != "" {
		out.Set("Content-Type", contentType)
	}
	h.scrubHeader(out)
	e := entry{
		Method: r.method, Path: r.path, Query: r.query,
		Request:  newMessage(r.stored, []byte(h.scrub(string(r.body)))),
		Status:   status,
		Response: newMessage(out, []byte(h.scrub(string(body)))),
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if key := target + " " + r.loose(); !s.fresh[key] {
		s.fresh[key] = true
		s.targets[target] = slices.DeleteFunc(s.targets[target], func(old entry) bool { return old.loose() == r.loose() })
	}
	s.targets[target] = append(s.targets[target], e)
	s.changed[target] = true
	return nil
}
