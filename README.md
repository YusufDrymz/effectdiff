# effectdiff

[Türkçe](README.tr.md)

Git shows what changed in the code. effectdiff shows what changed in the behaviour.

It runs the old and the new version of a service side by side, sends both the same requests and
compares the responses, the SQL they run, the rows they write and the calls they make.

![effectdiff finds an audit row that refers to the wrong order and a query that runs once per row](docs/demo/demo.gif)

Both responses in this example are the same as before. The audit log now points to another order,
and the list needs one query per order.

- Your code stays as it is. effectdiff sits between the service and its database as a proxy.
- Rules decide, not a language model. The same change gives the same result.
- Another query with the same effect is not reported as a problem.
- Everything runs on your machine or in your CI. There is no account and no telemetry.

## Install

```sh
brew install yusufdrymz/tap/effectdiff
```

or

```sh
go install github.com/YusufDrymz/effectdiff/cmd/effectdiff@latest
```

There are binaries for Linux, macOS and Windows in the
[releases](https://github.com/YusufDrymz/effectdiff/releases), and an
[image](docs/ci.md#the-image) for Linux machines. effectdiff needs git and Docker. On Windows
only the parts that work without Docker are tested.

## Start

In your project:

```console
$ effectdiff init
found a Go service in backend
trying ./bin/service serve
wrote backend/effectdiff.yaml
wrote backend/effectdiff/smoke.yaml with 6 requests, add the ones that matter to you
```

`init` recognizes Go, Node.js and Python projects, finds migrations, health checks and routes,
and tries its guesses until the service runs. For other languages, start from one of the
[examples](examples). Then change something and compare:

```console
$ effectdiff run
```

`effectdiff show F1` explains a difference, and `.effectdiff/report.html` shows every request with
what both versions did:

![The report: two lanes, one for each version, that part where the behaviour differs](docs/demo/report.png)

If a difference is intended, `effectdiff accept F1 --reason "new wording"` remembers that in a file
you commit. When something does not work, `effectdiff doctor` says what to do about it.

Both versions are checked out into temporary git worktrees, so your files, index and branch stay
as they are. Ctrl-C stops everything and removes the checkouts.

## Requests

A scenario is a list of requests that build on each other:

```yaml
name: place an order
steps:
  - request: POST /login
    save: { token: $.token }

  - request: POST /orders
    headers: { Authorization: "Bearer {{ token }}" }
    body: { items: [SKU-A, SKU-B] }
```

You do not have to write it by hand. `effectdiff record` makes one while you use the service,
`effectdiff import` reads HAR and OpenAPI files, and `effectdiff run -- npm test` uses the
integration tests you already have.

## What it understands

| | |
|---|---|
| Requests | JSON, GraphQL, forms and file uploads over HTTP |
| Databases | PostgreSQL, MySQL, MariaDB, Redis, Valkey, from Docker images or your compose file |
| Calls to other services | HTTP and HTTPS, answered from a recording, a stub or the real service |
| CI | GitHub Actions with a comment on the pull request, GitLab, JUnit, JSON |
| Languages | English, Turkish, Spanish, German, Brazilian Portuguese, Simplified Chinese, Japanese |

`make bench` applies 42 known regressions and 20 harmless refactorings to [a small shop](bench/shop).
CI fails when one is missed or raises an alarm.

It does not understand gRPC, WebSocket and message queues, and it cannot see what triggers do in MySQL.

## Documentation

Also at [effectdiff.yusufdariyemez.com](https://effectdiff.yusufdariyemez.com/).

- [How the comparison works](docs/comparing.md), severities, the live page and `--watch`
- [Scenarios](docs/scenarios.md)
- [Databases and other services](docs/databases.md)
- [Config](docs/config.md)
- [CI](docs/ci.md)
- [Compatibility](docs/compatibility.md) with languages, drivers and HTTP clients

The command line follows `--lang`, then `EFFECTDIFF_LANG`, then the locale of the system, and stays
English in CI. The report follows the browser and has a menu.

## Build

```sh
make build
./bin/effectdiff version
```

The page of the report is written in Vue and committed as built, so the binary needs only Go.
After a change in `web`, run `make web`, which needs Node.js 22 or later. For `npm run dev`, copy
a `.effectdiff/last.json` to `web/dev-result.json`.

The website is made from `docs` by `npm ci && npm run build` in `site`. Its tests want the Turkish
pages in `docs/tr` to have the same sections and code as the English ones.

## License

[MIT](LICENSE)
