//go:build unix

package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/finding"
)

const cartService = `package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/redis/go-redis/v9"
)

func main() {
	opts, err := redis.ParseURL(os.Getenv("REDIS_URL"))
	if err != nil {
		log.Fatal(err)
	}
	db := redis.NewClient(opts)
	http.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if db.Ping(r.Context()).Err() != nil {
			w.WriteHeader(503)
		}
	})
	http.HandleFunc("POST /carts", func(w http.ResponseWriter, r *http.Request) {
		id := db.Incr(r.Context(), "carts").Val()
		db.Set(r.Context(), fmt.Sprintf("cart:%d", id), fmt.Sprintf("{\"id\":%d,\"at\":%d}", id, time.Now().Unix()), time.Hour)
		db.Del(r.Context(), "summary")
		fmt.Fprintf(w, "{\"id\":%d}", id)
	})
	http.HandleFunc("GET /summary", func(w http.ResponseWriter, r *http.Request) {
		if text, err := db.Get(r.Context(), "summary").Result(); err == nil {
			fmt.Fprint(w, text)
			return
		}
		text := fmt.Sprintf("{\"carts\":%s}", db.Get(r.Context(), "carts").Val())
		db.Set(r.Context(), "summary", text, time.Minute)
		fmt.Fprint(w, text)
	})
	log.Fatal(http.ListenAndServe(":"+os.Getenv("PORT"), nil))
}
`

func TestCompareRedis(t *testing.T) {
	if os.Getenv(dockerEnv) == "" {
		t.Skipf("set %s=1 to run tests that need Docker", dockerEnv)
	}
	const config = "service:\n  build: go build -o bin/example .\n  start: ./bin/example\n  ready: /healthz\n  env: {REDIS_URL: '{{ redis.main.url }}'}\n" +
		"dependencies:\n  redis.main: {version: 8}\nscenarios: [order.yaml]\n"
	const steps = "name: carts\nsteps:\n  - request: GET /summary\n  - request: POST /carts\n  - request: GET /summary\n"
	tests := []struct {
		name, config string
		old, new     string
		want         []finding.Kind // without info
	}{
		{"no change", config, "", "", nil},
		{"no change on valkey", strings.ReplaceAll(config, "redis.main", "valkey.main"), "", "", nil},
		{"not invalidated", config, `		db.Del(r.Context(), "summary")` + "\n", "", []finding.Kind{finding.Body, finding.WriteLost, finding.WriteLost}},
		{"kept forever", config, "time.Minute", "0", []finding.Kind{finding.WriteValue, finding.WriteValue}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := testProject{t, t.TempDir(), t.TempDir()}
			for name, content := range map[string]string{"main.go": cartService, "effectdiff.yaml": tt.config, "order.yaml": steps} {
				p.write(name, content)
			}
			for _, name := range []string{"go.mod", "go.sum"} {
				data, err := os.ReadFile("../../" + name)
				if err != nil {
					t.Fatal(err)
				}
				p.write(name, string(data))
			}
			p.git("init", "-q", "-b", "main")
			p.commit()
			p.write("main.go", strings.Replace(cartService, tt.old, tt.new, 1))
			r, _ := p.compare()
			var got []finding.Kind
			for _, f := range r.Findings {
				if f.Severity != finding.Info {
					got = append(got, f.Kind)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) || len(r.Unstable) > 0 || len(r.Warnings) > 0 {
				for _, f := range append(r.Findings, r.Unstable...) {
					t.Logf("%s request %d: %s", f.Severity, f.Step, f.Text())
				}
				t.Errorf("found %v, want %v, warnings %q", got, tt.want, r.Warnings)
			}
		})
	}
}
