package htmlreport

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestRender(t *testing.T) {
	const nasty = `</script><script>alert(1)</script><!-- "ş"`
	got, err := Render(map[string]string{"text": nasty})
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := bytes.Cut(got, []byte(`id="result">`))
	if !ok {
		t.Fatal("there is no result in the page")
	}
	data, _, _ := bytes.Cut(rest, []byte("</script>"))
	var back map[string]string
	if err := json.Unmarshal(data, &back); err != nil || back["text"] != nasty {
		t.Errorf("got %q, %v from %s", back["text"], err, data)
	}
	if len(got) > 300_000 {
		t.Errorf("an empty report has %d bytes", len(got))
	}
}
