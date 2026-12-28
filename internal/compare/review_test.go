package compare

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/finding"
	"github.com/YusufDrymz/effectdiff/internal/observe"
	"github.com/YusufDrymz/effectdiff/internal/observe/pgwire"
)

func differences(base, head []answer) []finding.Finding {
	return Compare(play(0, base...), play(20*time.Second, base...), play(90*time.Second, head...))
}

func TestSecretsInsideValuesAreHidden(t *testing.T) {
	const insert = "INSERT INTO users (meta) VALUES ($1)"
	tests := []struct {
		name       string
		base, head answer
	}{
		{"an object is gone", ok(`{"auth":{"password":"hunter2","user":"a"}}`), ok(`{}`)},
		{"in a list", ok(`{"accounts":[{"api_key":"hunter2"}]}`), ok(`{"accounts":null}`)},
		{"JSON in a string", ok(`{"raw":"{\"password\":\"hunter2\"}"}`), ok(`{}`)},
		{"another type", ok(`{"auth":{"password":"hunter2"}}`), ok(`{"auth":[]}`)},
		{"a json column", ok(`{}`, q(insert, "INSERT 0 1", `{"password":"hunter2"}`)), ok(`{}`, q(insert, "INSERT 0 1", `{"password":"hunter3"}`))},
		{"in a call", calling(post("/a", `{"auth":{"secret":"hunter2"}}`))[0], calling(post("/a", `{}`))[0]},
		{"long", ok(`{"auth":{"password":"hunter2","z":"` + strings.Repeat("x", 300) + `"}}`), ok(`{}`)},
	}
	for _, tt := range tests {
		found := differences(one(tt.base), one(tt.head))
		if len(found) == 0 {
			t.Errorf("%s: no difference", tt.name)
		}
		for _, f := range found {
			if strings.Contains(f.Base+f.Head, "hunter") {
				t.Errorf("%s: %s", tt.name, f.Text())
			}
		}
	}
}

// Accepted differences are kept by fingerprint, hiding must not change it.
func TestHiddenValuesKeepTheirFingerprint(t *testing.T) {
	found := differences(one(ok(`{"a":{"password":"x"}}`)), one(ok(`{"a":1}`)))
	want := finding.Finding{Scenario: "s", Request: "GET /", Kind: finding.FieldType, Subject: "$.a", Base: `object {"password":"x"}`, Head: "number 1"}
	want.Sign(true)
	if len(found) != 1 || found[0].Fingerprint != want.Fingerprint {
		t.Errorf("got %+v, want fingerprint %s", found, want.Fingerprint)
	}
}

// from makes the statements of a run come from the named dependencies.
func from(r Run, deps []string, sources ...string) Run {
	r.Dependencies = deps
	for _, s := range r.Results[0].Steps {
		for i := range s.Events {
			s.Events[i].Source = sources[i]
		}
	}
	return r
}

func TestWriteToTheWrongDatabase(t *testing.T) {
	two := []string{"postgres.main", "postgres.audit"}
	answers := one(ok(`{}`, q("INSERT INTO log (a) VALUES ($1)", "INSERT 0 1", 1)))
	run := func(after time.Duration, deps []string, source string) Run {
		return from(play(after, answers...), deps, source)
	}
	found := Compare(run(0, two, "postgres.audit"), run(time.Minute, two, "postgres.audit"), run(time.Hour, two, "postgres.main"))
	var got []string
	for _, f := range found {
		got = append(got, string(f.Kind)+" "+f.Subject)
	}
	if want := "write_lost audit:log, write_new main:log"; strings.Join(got, ", ") != want {
		t.Errorf("got %q, want %q", got, want)
	}

	other := one(ok(`{}`, q("INSERT INTO log (a) VALUES ($1)", "INSERT 0 1", 2)))
	single := []string{"postgres.main", "redis.main"}
	found = Compare(run(0, single, "postgres.main"), run(time.Minute, single, "postgres.main"),
		from(play(time.Hour, other...), single, "postgres.main"))
	if len(found) != 1 || found[0].Subject != "log.a" {
		t.Errorf("one database: got %+v", found)
	}
}

func TestHeadStops(t *testing.T) {
	two := []answer{ok(`{}`), ok(`{}`)}
	head := func(first answer) Run {
		r := play(time.Hour, first)
		r.Results[0].Scenario.Steps = play(0, two...).Results[0].Scenario.Steps
		r.Results[0].Stopped = `cannot save "id"`
		return r
	}
	found := Compare(play(0, two...), play(time.Minute, two...), head(ok(`{}`)))
	if len(found) != 1 || found[0].Kind != finding.Stops || found[0].Severity != finding.Breaking || found[0].Step != 1 ||
		!strings.Contains(found[0].Text(), `cannot save "id"`) {
		t.Errorf("got %+v", found)
	}
	found = Compare(play(0, two...), play(time.Minute, two...), head(answer{status: 500}))
	if len(found) != 1 || found[0].Kind != finding.Status {
		t.Errorf("explained by the status: got %+v", found)
	}
}

func TestCallOutcomes(t *testing.T) {
	const charge = "POST pay /token"
	sent := func(status int, contentType string) observe.Call {
		c := post("/token", `{}`)
		c.Status, c.Header = status, http.Header{"Content-Type": {contentType}}
		return c
	}
	fine := sent(200, "application/json")
	unrecorded := sent(502, "application/json")
	unrecorded.Unrecorded = true
	check(t, []comparisonTest{
		{"status", calling(fine), nil, calling(sent(503, "application/json")), []string{"call_value: " + charge + " status: 200 → 503"}},
		{"status varies in base", calling(fine), calling(sent(503, "application/json")), calling(sent(429, "application/json")), nil},
		{"another order", calling(sent(200, "application/json"), sent(503, "application/json")), nil, calling(sent(503, "application/json"), sent(200, "application/json")), nil},
		{"made up answer", calling(fine), nil, calling(unrecorded), nil},
		{"content type", calling(fine), nil, calling(sent(200, "text/plain")), []string{"call_value: " + charge + " header Content-Type: application/json → text/plain"}},
		{"charset and boundary", calling(sent(200, "multipart/form-data; boundary=a")), nil, calling(sent(200, "multipart/form-data; boundary=b; charset=utf-8")), nil},
	})

	base, head := []Run{play(0, calling(fine)...), play(time.Minute, calling(fine)...)}, []Run{play(time.Hour, calling(sent(503, "application/json"))...)}
	found, _ := Decide(base, head)
	if rows := Steps(base, head, found)[0].Rows; len(rows) != 1 || rows[0].Kind != RowValues || len(rows[0].Findings) != 1 {
		t.Errorf("rows: %+v", rows)
	}
}

func TestIncomplete(t *testing.T) {
	long := post("/charges", `{"a":`)
	long.Truncated = true
	cut := q("INSERT INTO log (a) VALUES ($1)", "INSERT 0 1", 1)
	cut.Truncated = true
	answers := []answer{{status: 200, body: "{}", calls: []observe.Call{long, long}, queries: []pgwire.Query{cut}}}
	base := []Run{play(0, answers...), play(time.Minute, answers...)}
	got := Incomplete(base, []Run{play(time.Hour, answers...), play(2*time.Hour, answers...)})
	if len(got) != 2 || !strings.HasPrefix(got[0], "not compared to the end: s, request 1 (GET /)") {
		t.Errorf("truncated: got %q", got)
	}

	huge := play(time.Hour, ok(""))
	huge.Results[0].Steps[0].Response.TooLarge = true
	small := []answer{ok(`{"a":1}`)}
	base = []Run{play(0, small...), play(time.Minute, small...)}
	if found, _ := Decide(base, []Run{huge}); len(found) != 0 {
		t.Errorf("too large: got %+v", found)
	}
	got = Incomplete(base, []Run{huge})
	if len(got) != 1 || !strings.Contains(got[0], "larger than 64 MiB") {
		t.Errorf("too large: got %q", got)
	}
}
