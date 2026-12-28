package record

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// origin is a value in a response that a later request can refer to.
type origin struct {
	exchange int
	selector string // as in "save"
	key      string // name of the field, header or cookie
	created  bool   // the request was not a GET
}

// links knows where values came from and names the variables for them.
type links struct {
	origins map[string][]origin
	// known are values the client sent before any response had them.
	known map[string]bool
	names map[string]string // selector and exchange: variable
	used  map[string]bool
	saves []map[string]string // by exchange: variable: selector

	secrets map[string]string // variable: value
}

func newLinks(n int) *links {
	return &links{
		origins: map[string][]origin{}, known: map[string]bool{}, names: map[string]string{}, used: map[string]bool{},
		saves: make([]map[string]string, n), secrets: map[string]string{},
	}
}

var (
	uuid      = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	digits    = regexp.MustCompile(`^[0-9]{1,18}$`)
	idName    = regexp.MustCompile(`(?i)(^|_|-)(id|uuid|number|no|code|slug|key)s?$|[a-z](Id|ID|Uuid|UUID|Number|Code|Slug|Key)s?$`)
	sensitive = regexp.MustCompile(`(?i)passw|passcode|^pin$|^otp$|secret|token|authorization|api[_-]?key|credential|card_?number|cvv|cvc|iban`)
	identKey  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
)

// distinctive values do not occur in two places by accident.
func distinctive(v string) bool {
	if uuid.MatchString(v) || len(v) >= 16 && !strings.ContainsAny(v, " \t\n") {
		return true
	}
	return len(v) >= 6 && strings.ContainsAny(v, "0123456789") && strings.ContainsFunc(v, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) &&
		!strings.ContainsAny(v, " \t\n@:/")
}

// learn remembers what a response offers.
func (l *links) learn(i int, e Exchange) {
	add := func(value, selector, key string) {
		if value == "" || l.known[value] {
			return
		}
		l.origins[value] = append(l.origins[value], origin{i, selector, key, e.Method != http.MethodGet})
	}
	for _, c := range (&http.Response{Header: e.ResponseHeader}).Cookies() {
		add(c.Value, "cookie "+c.Name, c.Name)
	}
	if u, err := url.Parse(e.ResponseHeader.Get("Location")); err == nil && len(u.Path) > 1 {
		add(u.RequestURI(), "header Location", "location")
	}
	for name := range e.ResponseHeader {
		if sensitive.MatchString(name) {
			add(strings.TrimPrefix(e.ResponseHeader.Get(name), "Bearer "), "header "+name, name)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(e.ResponseBody))
	dec.UseNumber()
	var body any
	if dec.Decode(&body) != nil {
		return
	}
	var walk func(path, key string, v any)
	walk = func(path, key string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for name, field := range v {
				at := path + "." + name
				if !identKey.MatchString(name) {
					if strings.Contains(name, `"`) {
						continue
					}
					at = path + `["` + name + `"]`
				}
				walk(at, name, field)
			}
		case []any:
			for i, item := range v {
				walk(path+"["+strconv.Itoa(i)+"]", key, item)
			}
		case string:
			add(v, path, key)
		case json.Number:
			add(v.String(), path, key)
		}
	}
	walk("$", "", body)
}

// find returns the variable for a value of a request, if it came from an earlier
// response. name is the field or parameter it is used for.
func (l *links) find(value, name string, inPath bool) (variable string, ok bool) {
	candidates := l.origins[value]
	if len(candidates) == 0 {
		return "", false
	}
	var best *origin
	if distinctive(value) {
		best = &candidates[0]
		for i := range candidates {
			// The shortest way, and what was created over what was listed.
			c := &candidates[i]
			if c.created && !best.created || c.created == best.created && len(c.selector) < len(best.selector) {
				best = c
			}
		}
	} else if digits.MatchString(value) && (inPath || idName.MatchString(name)) {
		// Small numbers are everywhere. Only the id of something that was created
		// changes from run to run, ids of the test data stay the same.
		for i := range candidates {
			if c := &candidates[i]; c.created && idName.MatchString(c.key) && (best == nil || len(c.selector) < len(best.selector)) {
				best = c
			}
		}
	}
	if best == nil {
		return "", false
	}
	return l.variable(*best), true
}

func (l *links) variable(o origin) string {
	place := fmt.Sprintf("%d %s", o.exchange, o.selector)
	if name, ok := l.names[place]; ok {
		return name
	}
	name := l.unique(variableName(o.key))
	l.names[place] = name
	if l.saves[o.exchange] == nil {
		l.saves[o.exchange] = map[string]string{}
	}
	l.saves[o.exchange][name] = o.selector
	return name
}

func (l *links) unique(name string) string {
	out := name
	for i := 2; l.used[out]; i++ {
		out = name + strconv.Itoa(i)
	}
	l.used[out] = true
	return out
}

var notInName = regexp.MustCompile(`[^A-Za-z0-9_]+`)

func variableName(key string) string {
	name := strings.Trim(notInName.ReplaceAllString(key, "_"), "_")
	if name == "" || name[0] >= '0' && name[0] <= '9' {
		return "value"
	}
	return strings.ToLower(name[:1]) + name[1:]
}

// secret returns the variable for a value that must not be in the file.
func (l *links) secret(name, value string) string {
	for known, v := range l.secrets {
		if v == value {
			return "env." + known
		}
	}
	base := "EFFECTDIFF_" + strings.ToUpper(strings.Trim(notInName.ReplaceAllString(name, "_"), "_"))
	out := base
	for i := 2; ; i++ {
		if _, taken := l.secrets[out]; !taken {
			break
		}
		out = base + "_" + strconv.Itoa(i)
	}
	l.secrets[out] = value
	return "env." + out
}
