package respwire_test

import (
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/observe/respwire"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == cleanup.WatchdogArg {
		_ = cleanup.Watch(os.Stdin)
		return
	}
	os.Exit(m.Run())
}

var images = map[string]string{"redis": "redis:8", "valkey": "valkey/valkey:8"}

type server struct {
	container, direct, proxied string
	proxy                      *respwire.Proxy

	mu  sync.Mutex
	log []respwire.Command
}

func startServer(tb testing.TB, name string) *server {
	tb.Helper()
	if os.Getenv("EFFECTDIFF_TEST_DOCKER") == "" {
		tb.Skip("set EFFECTDIFF_TEST_DOCKER=1 to run tests that need Docker")
	}
	reg, err := cleanup.New()
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := reg.Close(); err != nil {
			tb.Error(err)
		}
	})
	run := "respwire" + strconv.Itoa(os.Getpid())
	s := &server{container: "effectdiff-" + run + "-base-" + name}
	if err := docker.Pull(tb.Context(), images[name], nil); err != nil {
		tb.Fatal(err)
	}
	err = docker.Start(tb.Context(), reg, docker.Container{RunID: run, Name: s.container, Image: images[name], Port: 6379})
	if err != nil {
		tb.Fatal(err)
	}
	if s.direct, err = docker.Address(tb.Context(), s.container, 6379); err != nil {
		tb.Fatal(err)
	}
	c := redis.NewClient(&redis.Options{Addr: s.direct, MaxRetries: -1})
	defer func() { _ = c.Close() }()
	for deadline := time.Now().Add(30 * time.Second); c.Ping(tb.Context()).Err() != nil; {
		if time.Now().After(deadline) {
			tb.Fatal(name + " was not ready")
		}
		time.Sleep(100 * time.Millisecond)
	}
	l, err := docker.Listen(tb.Context())
	if err != nil {
		tb.Fatal(err)
	}
	s.proxy = &respwire.Proxy{
		Upstream: s.direct,
		OnCommand: func(c respwire.Command) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.log = append(s.log, c)
		},
		OnError: func(err error) { tb.Errorf("proxy: %v", err) },
	}
	go s.proxy.Serve(l)
	tb.Cleanup(func() {
		_ = l.Close()
		s.proxy.Close()
	})
	s.proxied = l.Addr().String()
	return s
}

func (s *server) commands() []respwire.Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.log
	s.log = nil
	return out
}

// take returns what was seen since the last call, without the handshake of the
// client.
func (s *server) take() (out []string) {
	for _, c := range s.commands() {
		if c.Name == "HELLO" || strings.HasPrefix(c.Name, "CLIENT ") {
			continue
		}
		text := c.Name
		for _, a := range c.Args {
			text += " " + string(a)
		}
		text += " -> " + c.Reply + c.Err
		if c.Tx > 0 {
			text += " tx" + strconv.Itoa(c.Tx)
		}
		if c.DB > 0 {
			text += " db" + strconv.Itoa(c.DB)
		}
		if c.Discarded {
			text += " discarded"
		}
		out = append(out, text)
	}
	return out
}

func (s *server) expect(t *testing.T, want ...string) {
	t.Helper()
	if got := s.take(); !slices.Equal(got, want) {
		t.Errorf("saw\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func (s *server) client(t *testing.T, protocol, db int) *redis.Client {
	t.Helper()
	c := redis.NewClient(&redis.Options{Addr: s.proxied, Protocol: protocol, DB: db, PoolSize: 1, MaxRetries: -1})
	t.Cleanup(func() { _ = c.Close() })
	if err := c.Ping(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	s.take()
	return c
}

func TestServers(t *testing.T) {
	for name := range images {
		t.Run(name, func(t *testing.T) {
			s := startServer(t, name)
			for _, protocol := range []int{2, 3} {
				t.Run("resp"+strconv.Itoa(protocol), func(t *testing.T) { testClient(t, s, protocol) })
			}
			t.Run("cli", func(t *testing.T) { testCLI(t, s) })
			t.Run("table", func(t *testing.T) { testTable(t, s) })
		})
	}
}

func testClient(t *testing.T, s *server, protocol int) {
	ctx := t.Context()
	c := s.client(t, protocol, 0)
	must := func(err error) {
		t.Helper()
		if err != nil && !errors.Is(err, redis.Nil) {
			t.Fatal(err)
		}
	}
	must(c.FlushAll(ctx).Err())
	s.take()

	must(c.Set(ctx, "k", "v", 0).Err())
	must(c.Get(ctx, "k").Err())
	must(c.Get(ctx, "none").Err())
	must(c.HSet(ctx, "h", "a", "1").Err())
	must(c.HGetAll(ctx, "h").Err())
	if c.Incr(ctx, "k").Err() == nil {
		t.Fatal("INCR of a string worked")
	}
	s.expect(t, "SET k v -> OK", "GET k -> v", "GET none -> (nil)", "HSET h a 1 -> 1",
		map[int]string{2: "HGETALL h -> [2 elements]", 3: "HGETALL h -> {1 entries}"}[protocol],
		"INCR k -> ERR value is not an integer or out of range")

	_, err := c.Pipelined(ctx, func(p redis.Pipeliner) error {
		for i := range 3 {
			p.RPush(ctx, "l", i)
		}
		p.LRange(ctx, "l", 0, -1)
		return nil
	})
	must(err)
	s.expect(t, "RPUSH l 0 -> 1", "RPUSH l 1 -> 2", "RPUSH l 2 -> 3", "LRANGE l 0 -1 -> [3 elements]")

	_, err = c.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Incr(ctx, "n")
		p.LLen(ctx, "l")
		return nil
	})
	must(err)
	s.expect(t, "MULTI -> OK tx1", "INCR n -> 1 tx1", "LLEN l -> 3 tx1", "EXEC -> [2 elements] tx1")

	err = c.Watch(ctx, func(tx *redis.Tx) error {
		must(s.client(t, protocol, 0).Set(ctx, "n", 5, 0).Err())
		_, err := tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.Incr(ctx, "n")
			return nil
		})
		return err
	}, "n")
	if !errors.Is(err, redis.TxFailedErr) {
		t.Fatal(err)
	}
	got := s.take()
	if !slices.Contains(got, "INCR n ->  tx1 discarded") && !slices.Contains(got, "INCR n ->  tx2 discarded") {
		t.Errorf("watch: %q", got)
	}

	must(c.Eval(ctx, "return redis.call('GET', KEYS[1])", []string{"k"}).Err())
	sha, err := c.ScriptLoad(ctx, "return 7").Result()
	must(err)
	must(c.EvalSha(ctx, sha, nil).Err())
	got = s.take()
	if len(got) != 3 || got[0] != "EVAL return redis.call('GET', KEYS[1]) 1 k -> v" || got[2] != "EVALSHA "+sha+" 0 -> 7" {
		t.Errorf("scripts: %q", got)
	}

	// A consumer that waits is not work.
	popped := make(chan error, 1)
	other := s.client(t, protocol, 0)
	go func() { popped <- other.BLPop(context.Background(), 0, "jobs").Err() }()
	time.Sleep(200 * time.Millisecond)
	if s.proxy.Busy() {
		t.Error("busy while BLPOP waits")
	}
	must(c.RPush(ctx, "jobs", "x").Err())
	must(<-popped)
	// The server may answer either of the two first.
	got = s.take()
	slices.Sort(got)
	if !slices.Equal(got, []string{"BLPOP jobs 0 -> [2 elements]", "RPUSH jobs x -> 1"}) {
		t.Errorf("blocking: %q", got)
	}

	sub := s.client(t, protocol, 0).Subscribe(ctx, "a", "b")
	for range 2 {
		_, err := sub.Receive(ctx)
		must(err)
	}
	must(c.Publish(ctx, "a", "hello").Err())
	_, err = sub.ReceiveMessage(ctx)
	must(err)
	must(sub.Ping(ctx))
	_, err = sub.Receive(ctx)
	must(err)
	must(sub.Unsubscribe(ctx))
	for range 2 {
		_, err := sub.Receive(ctx)
		must(err)
	}
	got = s.take()
	want := []string{"SUBSCRIBE a b -> OK", "PUBLISH a hello -> 1"}
	if len(got) != 4 || !slices.Equal(got[:2], want) || !strings.HasPrefix(got[2], "PING") || got[3] != "UNSUBSCRIBE -> OK" {
		t.Errorf("pubsub: %q", got)
	}
	must(sub.Close())

	two := s.client(t, protocol, 2)
	must(two.Set(ctx, "k", "v", 0).Err())
	s.expect(t, "SET k v -> OK db2")

	time.Sleep(50 * time.Millisecond)
	if s.proxy.Busy() {
		t.Error("still busy")
	}
}

func testCLI(t *testing.T, s *server) {
	_, port, _ := net.SplitHostPort(s.proxied)
	cli := func(stdin string, args ...string) {
		t.Helper()
		args = append([]string{"exec", "-i", s.container, "redis-cli", "-h", docker.HostName, "-p", port}, args...)
		out, err := docker.Cmd{Args: args, Stdin: strings.NewReader(stdin)}.Run(t.Context())
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	s.take()
	cli("", "set", "a key", "1")
	cli("", "-3", "get", "a key")
	s.expect(t, "SET a key 1 -> OK", "GET a key -> 1")
	cli("multi\nincr c\ndiscard\nselect 1\nget c\n")
	got := s.take()
	got = slices.DeleteFunc(got, func(l string) bool { return strings.HasPrefix(l, "COMMAND") })
	want := []string{"MULTI -> OK tx1", "INCR c ->  tx1 discarded", "DISCARD -> OK tx1", "SELECT 1 -> OK", "GET c -> (nil) db1"}
	for i := range got {
		got[i] = strings.ReplaceAll(got[i], "tx2", "tx1")
	}
	if !slices.Equal(got, want) {
		t.Errorf("saw %q", got)
	}
	// Inline commands.
	c, err := net.Dial("tcp", s.proxied)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte("PING\r\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}
	s.expect(t, "PING -> PONG")
}

func BenchmarkProxy(b *testing.B) {
	s := startServer(b, "redis")
	for _, to := range []struct{ name, addr string }{{"direct", s.direct}, {"proxied", s.proxied}} {
		b.Run(to.name, func(b *testing.B) {
			c := redis.NewClient(&redis.Options{Addr: to.addr, PoolSize: 1})
			defer func() { _ = c.Close() }()
			for b.Loop() {
				if err := c.Set(b.Context(), "k", "v", 0).Err(); err != nil {
					b.Fatal(err)
				}
				s.commands()
			}
		})
	}
}
