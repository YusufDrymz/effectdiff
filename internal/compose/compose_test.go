package compose

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == cleanup.WatchdogArg {
		_ = cleanup.Watch(os.Stdin)
		return
	}
	if dir := os.Getenv(crashEnv); dir != "" {
		crash(dir)
	}
	os.Exit(m.Run())
}

func TestRead(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("needs docker compose, but no daemon")
	}
	dir := t.TempDir()
	write(t, dir, ".env", "PW=from$$dotenv\nUNUSED=1\n")
	write(t, dir, "base.yaml", "services:\n  common:\n    image: redis:7\n    environment: {A: '1'}\n")
	write(t, dir, "compose.yaml", `
name: effectdiff
services:
  db:
    image: postgres:17-alpine
    environment: {PW: "${PW}", LITERAL: "a$$b"}
    ports: ["5433:5432", "6000"]
    expose: ["7000"]
  cache:
    extends: {file: base.yaml, service: common}
  tool:
    image: alpine
    profiles: [debug]
`)
	p, err := Read(t.Context(), []string{"compose.yaml"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []Service{
		{Name: "cache", Image: "redis:7", Ports: map[int]string{}, Env: map[string]string{"A": "1"}},
		{Name: "db", Image: "postgres:17-alpine", Ports: map[int]string{5432: "127.0.0.1:5433", 6000: "", 7000: ""},
			Env: map[string]string{"PW": "from$dotenv", "LITERAL": "a$b"}},
	}
	// ${PW} in .env is itself interpolated: $$ is one dollar sign.
	if got := p.Services(); !reflect.DeepEqual(got, want) {
		t.Errorf("services = %+v, want %+v", got, want)
	}
	if _, err := Read(t.Context(), []string{"none.yaml"}, dir); err == nil {
		t.Error("no error for a missing file")
	}
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// Readable for the users inside the containers.
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
