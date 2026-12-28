package compare

import (
	"mime"
	"slices"
	"strconv"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/observe"
)

const (
	statusSuffix    = " status"
	mediaTypeSuffix = " header Content-Type"
)

// isOutcome reports whether the values of a finding are a status or a content
// type. They are no secrets, also when the address of the call mentions one.
func isOutcome(kind finding.Kind, subject string) bool {
	return kind == finding.CallValue && (strings.HasSuffix(subject, statusSuffix) || strings.HasSuffix(subject, mediaTypeSuffix))
}

func status(c *observe.Call) string {
	if c.Err != "" {
		return "no answer" // the error text differs from run to run
	}
	return strconv.Itoa(c.Status)
}

// mediaType is the Content-Type without its parameters: boundaries are random
// and whether a charset is named is up to the client library.
func mediaType(c *observe.Call) string {
	header := c.Header.Get("Content-Type")
	if t, _, err := mime.ParseMediaType(header); err == nil {
		return t
	}
	return header
}

// recorded reports whether the status of both is real. A made up answer says
// nothing about the other service.
func recorded(b, h *observe.Call) bool { return !b.Unrecorded && !h.Unrecorded }

func outcomeDiffers(b, h *observe.Call) bool {
	return recorded(b, h) && status(b) != status(h) || mediaType(b) != mediaType(h)
}

// compareOutcomes looks at how paired calls ended and what they said they sent.
func compareOutcomes(noises map[string]*callVariation, pairs [][2]*query, out *collector) {
	// Equal calls can be answered in another order, so all of a shape count.
	was, is := map[string][]string{}, map[string][]string{}
	for _, m := range pairs {
		if recorded(m[0].call, m[1].call) {
			was[m[0].text] = append(was[m[0].text], status(m[0].call))
			is[m[0].text] = append(is[m[0].text], status(m[1].call))
		}
	}
	for _, list := range []map[string][]string{was, is} {
		for _, all := range list {
			slices.Sort(all)
		}
	}
	for _, m := range pairs {
		b, h, n := m[0], m[1], noises[m[0].text]
		if x, y := status(b.call), status(h.call); !n.status && recorded(b.call, h.call) && x != y && !slices.Equal(was[b.text], is[b.text]) {
			out.add(finding.CallValue, b.text+statusSuffix, x, y, false)
		}
		if x, y := mediaType(b.call), mediaType(h.call); !n.mediaType && x != y {
			out.add(finding.CallValue, b.text+mediaTypeSuffix, orNothing(x), orNothing(y), false)
		}
	}
}
