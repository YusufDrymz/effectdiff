// Package htmlreport writes a result as one HTML file that works offline.
package htmlreport

import (
	"bytes"
	_ "embed" // the page
	"encoding/json"
	"errors"
)

// The page is built from the web directory with "make web".
//
//go:embed report.html
var page []byte

var slot = []byte(`<script type="application/json" id="result"></script>`)

// Render puts the result into the page.
func Render(result any) ([]byte, error) {
	// Marshal escapes "<", so that nothing in the result can end the script.
	data, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	before, after, ok := bytes.Cut(page, slot)
	if !ok {
		return nil, errors.New("the report page has no place for the result")
	}
	open, end, _ := bytes.Cut(slot, []byte("</"))
	return bytes.Join([][]byte{before, open, data, []byte("</"), end, after}, nil), nil
}
