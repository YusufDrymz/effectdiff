.PHONY: build test lint bench web

build:
	CGO_ENABLED=0 go build -o bin/effectdiff ./cmd/effectdiff

test:
	go test -race ./...

# Needs Docker. Fails when a regression is missed or a refactoring raises an alarm.
bench: build
	go run ./bench $(ARGS)

# Builds the page of the report into internal/htmlreport. Commit the result.
web:
	cd web && npm ci && npm test && npm run build

lint:
	golangci-lint run
