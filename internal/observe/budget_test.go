package observe

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

func TestKeptBudget(t *testing.T) {
	long := strings.Repeat("x", 1000)
	c := &Collector{MaxKept: 2000}
	c.Begin()
	c.AddQuery("db", pgwire.Query{SQL: long, Start: time.Now()})
	if c.Incomplete() {
		t.Fatal("incomplete within the budget")
	}
	c.AddQuery("db", pgwire.Query{SQL: long, Params: []pgwire.Param{{Value: []byte(long)}}, Start: time.Now()})
	c.AddCall("api", Call{URL: "http://a/x", Body: []byte(long), Header: http.Header{"A": {long}}, Start: time.Now()})
	c.AddCommand("cache", Command{Name: "SET", Args: []string{"a", long + long}, Start: time.Now()})
	c.AddRows("db", []RowChange{{Table: "t", New: []Column{{Name: "a", Text: long + long}}}})
	if !c.Incomplete() {
		t.Error("not incomplete")
	}
	e := c.Events(0)
	if len(e) != 5 {
		t.Fatalf("%d events, all of them must count", len(e))
	}
	if len(e[0].Query.SQL) != len(long) || len(e[1].Query.SQL) >= len(long) || e[1].Query.Params != nil ||
		e[2].Call.Body != nil || e[2].Call.Header != nil || e[3].Command.Args != nil || e[4].Row.New != nil {
		t.Errorf("values kept or lost wrongly")
	}
}

// What a proxy had to drop makes the comparison incomplete too.
func TestDroppedByProxy(t *testing.T) {
	c := &Collector{}
	c.Begin()
	c.AddQuery("db", pgwire.Query{Dropped: true, Start: time.Now()})
	if !c.Incomplete() {
		t.Error("not incomplete")
	}
}
