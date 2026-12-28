package compose

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
)

const crashEnv = "EFFECTDIFF_TEST_COMPOSE_CRASH"

const fixture = `
name: effectdiff
services:
  app:
    image: alpine
    command: ["sh", "-c", "exit 1"]
    depends_on: [db]
  db:
    image: postgres:17-alpine
    container_name: effectdiff-fixture-db-${SUFFIX}
    environment: {POSTGRES_PASSWORD: "${PW}"}
    ports: ["127.0.0.1:${DBPORT}:5432"]
    volumes:
      - data:/var/lib/postgresql/data
      - ./init:/docker-entrypoint-initdb.d
      - ./state:/state
    secrets: [token]
    healthcheck: {test: [CMD, pg_isready, -h, 127.0.0.1, -U, postgres], interval: 500ms, retries: 60}
    restart: always
  cache:
    build: ./cache
    depends_on:
      db: {condition: service_healthy}
  seed:
    image: postgres:17-alpine
    command: ["true"]
    depends_on:
      db: {condition: service_healthy}
  report:
    image: alpine
    command: ["sleep", "300"]
    volumes: [anon:/anon, /scratch]
    depends_on:
      seed: {condition: service_completed_successfully}
volumes:
  data:
  anon:
secrets:
  token: {file: ./token}
`

func needDocker(t *testing.T) {
	t.Helper()
	if os.Getenv("EFFECTDIFF_TEST_DOCKER") == "" {
		t.Skip("set EFFECTDIFF_TEST_DOCKER=1 to run tests that need Docker")
	}
}

func randomID(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "test" + hex.EncodeToString(b)
}

func freeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}

func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "compose.yaml", fixture)
	write(t, dir, ".env", "PW=secret\nSUFFIX="+randomID(t)+"\nDBPORT="+freeAddress(t)+"\n")
	write(t, dir, "init/schema.sql", "CREATE TABLE orders (note text); INSERT INTO orders VALUES ('seed');")
	write(t, dir, "cache/Dockerfile", "FROM redis:7\n")
	write(t, dir, "state/keep", "mine")
	write(t, dir, "token", "t0ken")
	return dir
}

func dockerCLI(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// leftovers lists everything that carries the label of the run.
func leftovers(t *testing.T, id string) []string {
	t.Helper()
	var out []string
	for _, list := range [][]string{{"ps", "-a", "-q"}, {"network", "ls", "-q"}, {"volume", "ls", "-q"}, {"image", "ls", "-q"}} {
		out = append(out, strings.Fields(dockerCLI(t, append(list, "--filter", "label=effectdiff.run="+id)...))...)
	}
	return out
}

func query(t *testing.T, containerName, sql string) string {
	t.Helper()
	return dockerCLI(t, "exec", containerName, "psql", "-U", "postgres", "-h", "127.0.0.1", "-At", "-c", sql)
}

// startUserProject runs the fixture the way its owner would. It refuses to touch
// a project named effectdiff that it did not create.
func startUserProject(t *testing.T, dir string) {
	t.Helper()
	for _, list := range [][]string{{"ps", "-a", "-q"}, {"volume", "ls", "-q"}, {"network", "ls", "-q"}} {
		if dockerCLI(t, append(list, "--filter", "label=com.docker.compose.project=effectdiff")...) != "" {
			t.Skip("a compose project named effectdiff exists already")
		}
	}
	file := dir + "/compose.yaml"
	t.Cleanup(func() { dockerCLI(t, "compose", "-f", file, "down", "-v", "--rmi", "local") })
	dockerCLI(t, "compose", "-f", file, "up", "-d", "--wait", "db")
}

func TestTwoCopiesBesideTheUsersProject(t *testing.T) {
	needDocker(t)
	dir, id := project(t), randomID(t)
	startUserProject(t, dir)
	userDB := dockerCLI(t, "compose", "-f", dir+"/compose.yaml", "ps", "-q", "db")
	query(t, userDB, "INSERT INTO orders VALUES ('user')")
	userPort := dockerCLI(t, "port", userDB, "5432")

	reg, err := cleanup.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	logs := t.TempDir()
	var (
		wg     sync.WaitGroup
		copies [2]*Project
		errs   [2]error
	)
	for i, version := range []string{"base", "head"} {
		wg.Go(func() {
			copies[i], errs[i] = Up(t.Context(), reg, Spec{
				RunID: id, Version: version, Files: []string{"compose.yaml"}, Dir: dir, Without: []string{"app"}, LogDir: logs,
			})
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	addresses := map[string]bool{}
	for i, version := range []string{"base", "head"} {
		p := copies[i]
		if _, ok := p.Service("app"); ok {
			t.Error("app was started")
		}
		db, _ := p.Service("db")
		cache, _ := p.Service("cache")
		for _, address := range []string{db.Ports[5432], cache.Ports[6379]} {
			if !strings.HasPrefix(address, "127.0.0.1:") || addresses[address] || !open(address) {
				t.Errorf("%s: bad address %q", version, address)
			}
			addresses[address] = true
		}
		name := "effectdiff-" + id + "-" + version
		c := name + "-db-1"
		if got := query(t, c, "SELECT string_agg(note, ',') FROM orders"); got != "seed" {
			t.Errorf("%s sees %q", version, got)
		}
		query(t, c, "DELETE FROM orders")
		// The writable directory is empty, the secret cannot be changed.
		if got := dockerCLI(t, "exec", c, "sh", "-c", "ls /state; touch /state/new; cat /run/secrets/token; touch /run/secrets/token /docker-entrypoint-initdb.d/x 2>/dev/null || echo ' ro'"); got != "t0ken ro" {
			t.Errorf("%s mounts: %q", version, got)
		}
		if got := dockerCLI(t, "inspect", "-f", "{{.HostConfig.RestartPolicy.Name}}", c); got != "no" && got != "" {
			t.Errorf("restart policy %q", got)
		}
		if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "/state") {
			t.Errorf("warnings = %q", p.Warnings)
		}
	}
	if got := query(t, userDB, "SELECT string_agg(note, ',' ORDER BY note) FROM orders"); got != "seed,user" {
		t.Errorf("user data = %q", got)
	}
	if got := dockerCLI(t, "port", userDB, "5432"); got != userPort {
		t.Errorf("user port = %q, was %q", got, userPort)
	}

	anonymous := dockerCLI(t, "inspect", "-f", `{{range .Mounts}}{{if eq .Destination "/scratch"}}{{.Name}}{{end}}{{end}}`, "effectdiff-"+id+"-base-report-1")
	if err := reg.Close(); err != nil {
		t.Fatal(err)
	}
	if left := leftovers(t, id); len(left) > 0 {
		t.Errorf("left behind: %q", left)
	}
	if exec.Command("docker", "volume", "inspect", anonymous).Run() == nil {
		t.Errorf("anonymous volume %s is still there", anonymous)
	}
}

func TestStartError(t *testing.T) {
	needDocker(t)
	for _, tt := range []struct{ name, service, want string }{
		{"exit", "{image: alpine, command: [sh, -c, 'echo broken-thing; exit 3']}", "broken-thing"},
		{"unhealthy", "{image: alpine, command: [sh, -c, 'echo sick-thing; sleep 60'], healthcheck: {test: [CMD, 'false'], interval: 200ms, retries: 2}}", "sick-thing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir, id := t.TempDir(), randomID(t)
			write(t, dir, "compose.yaml", "name: effectdiff\nservices:\n  bad: "+tt.service+"\n")
			reg, err := cleanup.New()
			if err != nil {
				t.Fatal(err)
			}
			_, err = Up(t.Context(), reg, Spec{RunID: id, Version: "base", Files: []string{"compose.yaml"}, Dir: dir})
			if err == nil || !strings.Contains(fmt.Sprintf("%v %+v", err, err), tt.want) {
				t.Errorf("error = %+v, want %q in it", err, tt.want)
			}
			if err := reg.Close(); err != nil {
				t.Error(err)
			}
			if left := leftovers(t, id); len(left) > 0 {
				t.Errorf("left behind: %q", left)
			}
		})
	}
}

// crash brings a copy up, says so and waits to be killed.
func crash(dir string) {
	reg, err := cleanup.New()
	if err != nil {
		panic(err)
	}
	spec := Spec{RunID: os.Getenv(crashEnv + "_ID"), Version: "base", Files: []string{"compose.yaml"}, Dir: dir, Without: []string{"app"}}
	_, err = Up(context.Background(), reg, spec)
	fmt.Println("up:", err)
	time.Sleep(time.Minute)
}

func TestNothingSurvivesAKill(t *testing.T) {
	needDocker(t)
	for _, when := range []string{"starting", "up"} {
		t.Run(when, func(t *testing.T) {
			dir, id := project(t), randomID(t)
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), crashEnv+"="+dir, crashEnv+"_ID="+id, "TMPDIR="+t.TempDir())
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
			if when == "up" {
				line, err := bufio.NewReader(out).ReadString('\n')
				if err != nil || line != "up: <nil>\n" {
					t.Fatalf("%q %v", line, err)
				}
			} else {
				eventually(t, "a container exists", func() bool {
					return dockerCLI(t, "ps", "-a", "-q", "--filter", "label=effectdiff.run="+id) != ""
				})
			}
			_ = cmd.Process.Kill()
			eventually(t, "everything is gone", func() bool { return len(leftovers(t, id)) == 0 })
			time.Sleep(3 * time.Second) // and nothing comes back
			if left := leftovers(t, id); len(left) > 0 {
				t.Errorf("left behind: %q", left)
			}
		})
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting until %s", what)
}
