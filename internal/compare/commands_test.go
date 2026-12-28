package compare

import (
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

func set(key, v string) observe.Command {
	return observe.Command{Name: "SET", Keys: []string{key}, Args: []string{key, v}, Write: true, Reply: "OK"}
}

func get(key string) observe.Command {
	return observe.Command{Name: "GET", Keys: []string{key}, Args: []string{key}, Reply: "x"}
}

func caching(commands ...observe.Command) []answer {
	return []answer{{status: 200, body: "{}", commands: commands}}
}

func TestCommands(t *testing.T) {
	del := func(n string) observe.Command {
		return observe.Command{Name: "DEL", Keys: []string{"cart:7"}, Args: []string{"cart:7"}, Write: true, Reply: n}
	}
	check(t, []comparisonTest{
		{"same", caching(get("cart:7"), set("cart:7", `{"a":1}`)), nil, caching(get("cart:7"), set("cart:7", `{ "a": 1 }`)), nil},
		{"not invalidated", caching(del("1")), nil, caching(), []string{"write_lost: cart:{id} is not written any more: DEL cart:{id}"}},
		{"nothing to invalidate", caching(del("0")), nil, caching(), nil},
		{"other key", caching(set("cart:7", "a")), nil, caching(set("basket:7", "a")), []string{
			"write_lost: cart:{id} is not written any more: SET cart:{id}", "write_new: basket:{id} is written now: SET basket:{id}",
		}},
		{"value", caching(set("cart:7", `{"a":1}`)), nil, caching(set("cart:7", `{"a":2}`)), []string{"write_value: cart:{id}.a gets another value: 1 → 2"}},
		{"one per element", caching(get("p:1")), nil, caching(get("p:1"), get("p:2"), get("p:3")), []string{"repeated_query: runs 3 times, was 1: GET p:{id}"}},
		{"connection", caching(), nil, caching(observe.Command{Name: "PING"}, observe.Command{Name: "CLIENT SETNAME", Args: []string{"x"}}), nil},
		{"fails", caching(get("a")), nil, caching(observe.Command{Name: "GET", Keys: []string{"a"}, Args: []string{"a"}, Err: "WRONGTYPE Operation"}), []string{
			"query_error: statement fails: WRONGTYPE WRONGTYPE Operation: GET a", "queries: statements changed: GET a → nothing",
		}},
	})
}

func TestCachedIdsAreShifted(t *testing.T) {
	run := func(id string) Run {
		a := caching(set("order:"+id, `{"id":`+id+`}`))
		a[0].queries = []pgwire.Query{returning(q("INSERT INTO orders (total) VALUES ($1) RETURNING id", "INSERT 0 1", 5), id)}
		return play(0, a...)
	}
	if got := Compare(run("7"), run("7"), run("9")); len(got) != 0 {
		t.Errorf("a shifted id is a difference: %+v", got)
	}
	if got := Compare(run("7"), run("7"), play(0, caching(set("order:1", `{"id":1}`))...)); len(got) == 0 {
		t.Error("another key is no difference")
	}
}

func TestCutCommandsAreNamed(t *testing.T) {
	long := set("cart:7", "aaaa")
	long.Truncated = true
	run := play(0, caching(long)...)
	if got := Incomplete([]Run{run, run}, []Run{run}); len(got) != 1 {
		t.Errorf("got %q", got)
	}
}
