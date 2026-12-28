package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/i18n"
	"github.com/YusufDrymz/effectdiff/internal/scenario"
)

// Fixed, so that both versions get the same bytes.
const boundary = "effectdiff-e1a7b0c94d5f"

// newRequest builds the request of a step. File paths are relative to dir.
func newRequest(ctx context.Context, base, dir string, step *scenario.Step, vars scenario.Vars) (*http.Request, error) {
	path, err := vars.Path(step.Path())
	if err != nil {
		return nil, err
	}
	body, contentType, err := encode(dir, step, vars)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, step.Method(), base+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		req.Body, req.GetBody = http.NoBody, nil
	}
	req.Header.Set("User-Agent", "effectdiff")
	req.Header.Set("Accept", "*/*")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for name, value := range step.Headers {
		if value, err = vars.Text(value); err != nil {
			return nil, err
		}
		if strings.EqualFold(name, "Host") {
			req.Host = value
			continue
		}
		req.Header.Set(name, value)
	}
	return req, nil
}

func encode(dir string, step *scenario.Step, vars scenario.Vars) (body []byte, contentType string, err error) {
	switch {
	case !step.Body.IsZero():
		body, err = vars.JSON(&step.Body)
		return body, "application/json", err
	case step.GraphQL != nil:
		g := struct {
			Query     string          `json:"query"`
			Operation string          `json:"operationName,omitempty"`
			Variables json.RawMessage `json:"variables,omitempty"`
		}{Query: step.GraphQL.Query, Operation: step.GraphQL.Operation}
		if !step.GraphQL.Variables.IsZero() {
			if g.Variables, err = vars.JSON(&step.GraphQL.Variables); err != nil {
				return nil, "", err
			}
		}
		body, err = json.Marshal(g)
		return body, "application/json", err
	case step.Text != "":
		text, err := vars.Text(step.Text)
		return []byte(text), "text/plain; charset=utf-8", err
	case step.Files != nil:
		return encodeMultipart(dir, step, vars)
	case step.Form != nil:
		form := url.Values{}
		for name, value := range step.Form {
			if value, err = vars.Text(value); err != nil {
				return nil, "", err
			}
			form.Set(name, value)
		}
		return []byte(form.Encode()), "application/x-www-form-urlencoded", nil
	}
	return nil, "", nil
}

func encodeMultipart(dir string, step *scenario.Step, vars scenario.Vars) ([]byte, string, error) {
	var out bytes.Buffer
	w := multipart.NewWriter(&out)
	if err := w.SetBoundary(boundary); err != nil {
		return nil, "", err
	}
	for _, name := range slices.Sorted(maps.Keys(step.Form)) {
		value, err := vars.Text(step.Form[name])
		if err != nil {
			return nil, "", err
		}
		if err := w.WriteField(name, value); err != nil {
			return nil, "", err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(step.Files)) {
		path, err := vars.Text(step.Files[name])
		if err != nil {
			return nil, "", err
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		if err := addFile(w, name, path); err != nil {
			return nil, "", err
		}
	}
	err := w.Close()
	return out.Bytes(), w.FormDataContentType(), err
}

// An upload is built in memory before the request goes out.
const maxUpload = 100 << 20

func addFile(w *multipart.Writer, field, path string) error {
	// Checked before opening: a pipe with no writer would block for good.
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New(i18n.F(i18n.T().Run.UploadNotFile, "path", path))
	}
	tooLarge := errors.New(i18n.F(i18n.T().Run.UploadTooLarge, "path", path))
	if info.Size() > maxUpload {
		return tooLarge
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	part, err := w.CreateFormFile(field, filepath.Base(path))
	if err != nil {
		return err
	}
	// The file may have grown since.
	n, err := io.Copy(part, io.LimitReader(f, maxUpload+1))
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if n > maxUpload {
		return tooLarge
	}
	return nil
}
