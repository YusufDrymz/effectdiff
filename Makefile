.PHONY: build test lint bench

build:
	CGO_ENABLED=0 go build -o bin/effectdiff ./cmd/effectdiff

test:
	go test -race ./...

# Needs Docker. Fails when a regression is missed or a refactoring raises an alarm.
bench: build
	go run ./bench

lint:
	golangci-lint run
