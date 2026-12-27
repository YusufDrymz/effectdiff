package hint

import (
	"strings"
	"testing"
)

func TestFor(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Cannot connect to the Docker daemon at unix:///var/run/docker.sock.", "Docker is not running"},
		{"tls error: server refused TLS connection", "sslmode=disable"},
		{"web/embed.go:9:12: pattern all:dist: no matching files found", `"go:embed all:dist"`},
		{`ERROR: relation "users" does not exist (SQLSTATE 42P01)`, "The table users is missing"},
		{`ERROR: relation "users" already exists`, `remove the migration from "setup"`},
		{`ERROR:  extension "vector" is not available`, "no extension vector"},
		{"Error: Cannot find module 'express'", "npm ci"},
		{"ModuleNotFoundError: No module named 'fastapi'", "virtual environment"},
		{"sh: migrate: command not found", "The command migrate is not installed"},
		{"sh: 1: migrate: not found", "The command migrate is not installed"},
		{"listen tcp :8080: bind: address already in use", "listen on $PORT or {{ service.port }}"},
		{"dial tcp 127.0.0.1:6379: connect: connection refused", "needs Redis"},
		{"config: JWT_SECRET is required", "variable JWT_SECRET"},
		{"panic: missing required environment variable: API_TOKEN", "variable API_TOKEN"},
		{`required key APP_DB_HOST missing value`, "variable APP_DB_HOST"},
		{"KeyError: 'SECRET_KEY'", "variable SECRET_KEY"},
		{"Error: STRIPE_KEY must be set", "variable STRIPE_KEY"},
		{`env: environment variable "DB_DSN" should not be empty`, "variable DB_DSN"},
		{"something else went wrong", ""},
	}
	for _, tt := range tests {
		got := For(tt.in)
		if tt.want == "" && got != "" || !strings.Contains(got, tt.want) {
			t.Errorf("%q: %q, want %q in it", tt.in, got, tt.want)
		}
	}
}
