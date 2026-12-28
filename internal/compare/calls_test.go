package compare

import (
	"net/http"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

func post(url, body string, header ...string) observe.Call {
	h := http.Header{"Content-Type": {"application/json"}}
	for i := 0; i < len(header); i += 2 {
		h.Set(header[i], header[i+1])
	}
	return observe.Call{Method: "POST", URL: "https://pay.example" + url, Body: []byte(body), Header: h, Status: 200}
}

// calling is an answer after these calls to "http.pay".
func calling(calls ...observe.Call) []answer {
	return []answer{{status: 200, body: "{}", calls: calls}}
}

func TestCalls(t *testing.T) {
	const charge = "POST pay /charges"
	const (
		idA = "0b7ad5a2-9a0f-4f57-8d2c-1f1c9d1b0a01"
		idB = "0b7ad5a2-9a0f-4f57-8d2c-1f1c9d1b0a02"
		idC = "0b7ad5a2-9a0f-4f57-8d2c-1f1c9d1b0a03"
	)
	ten, form := post("/charges", `{"amount":10}`), http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
	check(t, []comparisonTest{
		{"same", calling(ten), nil, calling(post("/charges", `{ "amount": 10.0 }`)), nil},
		{"gone", calling(ten), nil, calling(), []string{"call_lost: " + charge + " is not called any more"}},
		{"new", calling(), nil, calling(ten), []string{"call_new: " + charge + " is called now"}},
		{"twice", calling(ten), nil, calling(ten, ten), []string{"call_count: " + charge + " is called 2 times, was 1"}},
		{"retries vary in base", calling(ten), calling(ten, ten), calling(ten, ten), nil},
		{"another value", calling(ten), nil, calling(post("/charges", `{"amount":1000}`)), []string{"call_value: " + charge + " $.amount: 10 → 1000"}},
		{"another type", calling(ten), nil, calling(post("/charges", `{"amount":"10"}`)), []string{"call_value: " + charge + ` $.amount: number 10 → string "10"`}},
		{"a field is gone", calling(ten), nil, calling(post("/charges", `{}`)), []string{"call_value: " + charge + " $.amount: 10 → nothing"}},
		{"a field is renamed", calling(ten), nil, calling(post("/charges", `{"total":10}`)), []string{
			"call_value: " + charge + " $.amount: 10 → nothing", "call_value: " + charge + " $.total: nothing → 10",
		}},
		{"random in base", calling(post("/charges", `{"key":"a1b2c3d4e5"}`)), calling(post("/charges", `{"key":"f6g7h8i9j0"}`)), calling(post("/charges", `{"key":"k1l2m3n4o5"}`)), nil},
		{"random, but gone", calling(post("/charges", `{"key":"a1b2c3d4e5"}`)), calling(post("/charges", `{"key":"f6g7h8i9j0"}`)), calling(post("/charges", `{}`)), []string{
			"call_value: " + charge + ` $.key: "a1b2c3d4e5" → nothing`,
		}},
		{"order does not matter", calling(ten, post("/mail", "{}")), nil, calling(post("/mail", "{}"), ten), nil},
		{"another record in the path", calling(post("/orders/7/pay", "")), nil, calling(post("/orders/8/pay", "")), []string{
			"identity: POST pay /orders/{id}/pay points to another record: 7 → 8",
		}},
		{"query", calling(post("/charges?live=1", "")), nil, calling(post("/charges?live=0", "")), []string{`call_value: ` + charge + ` ?live: "1" → "0"`}},
		{
			"form", calling(observe.Call{Method: "POST", URL: "https://pay.example/charges", Header: form, Body: []byte("a=1&b=2")}), nil,
			calling(observe.Call{Method: "POST", URL: "https://pay.example/charges", Header: form, Body: []byte("b=3&a=1")}), []string{`call_value: ` + charge + ` $.b: "2" → "3"`},
		},
		{"text", calling(post("/charges", "one\ntwo")), nil, calling(post("/charges", "one\n2")), []string{"call_value: " + charge + " body: two → 2"}},
		{"credentials", calling(post("/charges", "", "Authorization", "Bearer x")), calling(post("/charges", "", "Authorization", "Bearer y")), calling(post("/charges", "")), []string{
			"call_value: " + charge + " header Authorization: sent → nothing",
		}},
		{"secrets are hidden", calling(post("/charges", `{"api_key":"abc"}`)), nil, calling(post("/charges", `{"api_key":"xyz"}`)), []string{
			"call_value: " + charge + " $.api_key: (hidden) → (hidden)",
		}},
		{
			"ids of the database", calling(post("/orders/"+idA, `{"order_id":"`+idA+`"}`)), calling(post("/orders/"+idB, `{"order_id":"`+idB+`"}`)),
			calling(post("/orders/"+idC, `{"order_id":"`+idC+`"}`)), nil,
		},
	})
}

func TestCallNamesTheWrongOrder(t *testing.T) {
	run := func(after time.Duration, id, sent string) Run {
		return play(after, answer{
			status: 200, body: "{}", calls: []observe.Call{post("/charges", `{"order_id":`+sent+`}`)},
			queries: []pgwire.Query{returning(q("INSERT INTO orders (total) VALUES ($1) RETURNING id", "INSERT 0 1", 5), id)},
		})
	}
	base, again := run(0, "41", "41"), run(0, "52", "52")
	if got := Compare(base, again, run(0, "63", "63")); len(got) != 0 {
		t.Errorf("the right order is a difference: %+v", got)
	}
	got := Compare(base, again, run(0, "63", "1"))
	if len(got) != 1 || got[0].Kind != finding.Identity || got[0].Subject != "POST pay /charges $.order_id" {
		t.Errorf("got %+v", got)
	}
}

func TestStepsShowCalls(t *testing.T) {
	run := func(calls ...observe.Call) Run { return play(0, calling(calls...)...) }
	ten, other := post("/charges/4", `{"amount":10}`), post("/charges/4", `{"amount":11}`)
	unknown := post("/refunds", "")
	unknown.Unrecorded = true
	base, head := []Run{run(ten), run(ten)}, []Run{run(other, unknown)}
	found, _ := Decide(base, head)
	rows := Steps(base, head, found)[0].Rows
	if len(rows) != 2 || rows[0].Kind != RowValues || !rows[0].Call || rows[0].Head != "POST pay /charges/{id}" ||
		rows[1].Kind != RowHead || rows[1].HeadNote != "not recorded" {
		t.Errorf("got %+v", rows)
	}
}
