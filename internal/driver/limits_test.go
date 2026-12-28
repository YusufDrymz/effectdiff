package driver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/scenario"
)

func TestUploadsOnlyRegularFiles(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(big, maxUpload+1); err != nil { // sparse
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		os.DevNull: "only a regular file",
		big:        "larger than 100 MiB",
	} {
		step := &scenario.Step{Request: "POST /", Files: map[string]string{"f": path}}
		_, err := newRequest(context.Background(), "http://localhost", dir, step, scenario.Vars{})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want %q in it", path, err, want)
		}
	}
}

func TestAnswerTooLarge(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		chunk := make([]byte, 1<<20)
		for range MaxAnswer>>20 + 1 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := send(server.Client(), req)
	if got.Err != nil || !got.TooLarge || got.Status != http.StatusOK || len(got.Body) != 0 {
		t.Errorf("got status %d, %d bytes, too large %v, %v", got.Status, len(got.Body), got.TooLarge, got.Err)
	}
}
