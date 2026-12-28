package respwire_test

import (
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/YusufDrymz/effectdiff/internal/observe/respwire"
)

// testTable looks for commands the server has and the table does not know, or
// knows differently. A command without keys that is unknown counts as a write.
func testTable(t *testing.T, s *server) {
	c := redis.NewClient(&redis.Options{Addr: s.direct})
	defer func() { _ = c.Close() }()
	all, err := c.Command(t.Context()).Result()
	if err != nil {
		t.Fatal(err)
	}
	for name, info := range all {
		if strings.Contains(name, "|") {
			continue
		}
		write := name == "eval" || name == "evalsha" || name == "fcall"
		for _, flag := range info.Flags {
			write = write || flag == "write"
		}
		// SORT and GEORADIUS write only with STORE, which is not sent here.
		if name == "sort" || strings.HasPrefix(name, "georadius") && !strings.HasSuffix(name, "_ro") {
			write = false
		}
		if got := respwire.Describe(name); got.Write != write {
			t.Errorf("%s: write = %v, the server says %v", name, got.Write, write)
		}
	}
}
