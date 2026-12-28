package respwire

import (
	"strings"
	"testing"
)

func TestKeys(t *testing.T) {
	for in, want := range map[string]string{
		// name | keys | w for write
		"get k":                                  "GET|k|",
		"SET k v GET":                            "SET|k|w",
		"mset a 1 b 2":                           "MSET|a b|w",
		"del a b c":                              "DEL|a b c|w",
		"blpop a b 0":                            "BLPOP|a b|w",
		"bitop AND d a b":                        "BITOP|d a b|w",
		"object encoding k":                      "OBJECT ENCODING|k|",
		"xgroup create s g $":                    "XGROUP CREATE|s|w",
		"zunionstore d 2 a b":                    "ZUNIONSTORE|d a b|w",
		"lmpop 2 a b LEFT":                       "LMPOP|a b|w",
		"eval s 1 k v":                           "EVAL|k|w",
		"eval_ro s 0 v":                          "EVAL_RO||",
		"fcall f 2 a b":                          "FCALL|a b|w",
		"xread count 1 streams a b 0 0":          "XREAD|a b|",
		"xreadgroup group streams c STREAMS s >": "XREADGROUP|s|w",
		"sort k by w_* get #":                    "SORT|k|",
		"sort k limit 0 1 store d":               "SORT|k d|w",
		"georadius k 1 2 3 km":                   "GEORADIUS|k|",
		"georadius k 1 2 3 km store d":           "GEORADIUS|k d|w",
		"migrate h 1 k 0 9":                      "MIGRATE|k|w",
		"migrate h 1  0 9 copy keys a b":         "MIGRATE|a b|w",
		"publish c m":                            "PUBLISH||",
		"spublish c m":                           "SPUBLISH||",
		"json.set k $ 1":                         "JSON.SET|k|w",
		"newcommand k":                           "NEWCOMMAND||w",
		"config frobnicate":                      "CONFIG||w",
		"zunionstore d x a":                      "ZUNIONSTORE|d|w",
		"lmpop 99999999 a":                       "LMPOP|a|w",
		"get":                                    "GET||",
	} {
		// Split on single spaces, so that two of them make an empty argument.
		v := value{typ: '*'}
		for _, w := range strings.Split(in, " ") {
			v.items = append(v.items, value{typ: '$', text: []byte(w)})
		}
		c, _ := newCommand(v)
		write := ""
		if c.Write {
			write = "w"
		}
		if got := c.Name + "|" + strings.Join(c.Keys, " ") + "|" + write; got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

func TestPattern(t *testing.T) {
	for in, want := range map[string]string{
		"user:42:cart": "user:{id}:cart",
		"session:550e8400-e29b-41d4-a716-446655440000": "session:{id}",
		"cache:9f86d081884c7d659a2feaa0c55ad015":       "cache:{id}",
		"commit:9fceb02d":                              "commit:{id}",
		"token:eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9":   "token:{id}",
		"sess:Xk3_9fLpQ2-mZ7aBcD1eF":                   "sess:{id}",
		"order-2024-01/items":                          "order-{id}-{id}/items",
		"{user:7}.followers":                           "{user:{id}}.followers",
		"rate_limit:v2:login":                          "rate_limit:v2:login",
		"leaderboard:weekly_active_users":              "leaderboard:weekly_active_users",
		"queue:facade:default":                         "queue:facade:default",
		"job_12345678901234567":                        "job_{id}",
		"":                                             "",
	} {
		if got := Pattern(in); got != want {
			t.Errorf("Pattern(%q) = %q, want %q", in, got, want)
		}
	}
}
