# effectdiff

Git shows what changed in the code. effectdiff shows what changed in the behaviour.

It runs the old and the new version of a service with the same requests and compares
the responses, the SQL they run, the rows they write and the calls they make.

Early development. It works for services that talk HTTP and PostgreSQL.

## Start

You need git and Docker. In your project:

```console
$ effectdiff init
found a Go service in backend
trying ./bin/service serve
wrote backend/effectdiff.yaml
wrote backend/effectdiff/smoke.yaml with 6 requests, add the ones that matter to you
```

`init` recognizes Go, Node.js and Python projects, finds migrations, health checks and routes,
and tries its guesses until the service runs. Variables that look like credentials for other
services are kept empty in the config, so a real key from your shell is not used by accident.

Then change something and compare:

```console
$ effectdiff run
1 of 3 requests behave differently

  F1   BREAKING  POST /orders
       audit.order_id points to another record: 4 → 1

Details: effectdiff show F1
Report:  .effectdiff/report.html
```

When something does not work, `effectdiff doctor` checks the setup step by step and says what
to do about it.

Both versions are checked out into temporary git worktrees, so your files, index and
branch stay as they are. Ctrl-C stops everything and removes the checkouts.

## PostgreSQL

```yaml
service:
  # ...
  env:
    DATABASE_URL: "{{ postgres.main.url }}"

dependencies:
  postgres.main:
    version: 17
    setup:
      - migrate up          # a command, run in the checkout of each version
      - sql: seed.sql       # or a file
```

Each version gets its own server in Docker, prepared by its own migrations. The service
talks to it through a proxy, and `--queries` prints what goes by:

```console
$ effectdiff up --queries
base  http://localhost:52811  (3f2c9a1b7e)
head  http://localhost:52812  (a94be07c55 + uncommitted changes)
base     1.34ms  SELECT o.id, array_agg(i.sku ORDER BY i.id) FROM orders o JOIN ... -> SELECT 3
head      900µs  SELECT id, NULL::text[] FROM orders ORDER BY id -> SELECT 3
head      640µs  SELECT array_agg(sku ORDER BY id) FROM items WHERE order_id = $1 -> SELECT 1
head      310µs  SELECT array_agg(sku ORDER BY id) FROM items WHERE order_id = $1 -> SELECT 1
head      290µs  SELECT array_agg(sku ORDER BY id) FROM items WHERE order_id = $1 -> SELECT 1
```

The proxy does not encrypt, so a client that insists on TLS (`sslmode=require`) cannot
connect. The provided URL has `sslmode=disable`.

## MySQL and MariaDB

A dependency called `mysql.<name>` or `mariadb.<name>` works in the same way, with the `version`,
`image` and `setup` keys. It offers `url`, `host`, `port`, `user`, `password` and `database`, and
`dsn` in the form of the Go driver. Setup commands get `MYSQL_HOST`, `MYSQL_TCP_PORT` and `MYSQL_PWD`.

Here writes are compared by their statements, so what a trigger or a cascade does is not visible.

## Redis and Valkey

`redis.<name>` and `valkey.<name>` take `version` or `image`, and `setup` steps that are commands.
They offer `url`, `host` and `port`. Keys are compared by their pattern, `cart:42` is `cart:{id}`. A
missing invalidation, another value in the cache or one `GET` per element is a difference.

## Docker Compose

When your project has a compose file, effectdiff can use it instead of the `version` of each
database. Every version of the service gets a private copy of the whole environment:

```yaml
compose:
  file: compose.yaml        # or a list
  without: [api]            # the service under test, and what else must not start

service:
  # ...
  env:
    DATABASE_URL: "{{ postgres.main.url }}"
    SEARCH_URL: "http://{{ compose.search.9200 }}"

dependencies:
  postgres.main:
    compose: db             # a service of the compose file
    setup: [migrate up]     # optional, runs once the services are healthy
```

The database is the one of the compose file, with its image, settings and init scripts, and the
proxy sits in front of it as usual. User, password and database name come from the `environment`
of the service (`POSTGRES_*`, `MYSQL_*`, `MARIADB_*`, `REDIS_PASSWORD` or `--requirepass`), with
the defaults of the official images. `*_PASSWORD_FILE` is not supported. `{{ compose.<service>.<port> }}`
is the address of any other service of the copy.

The copy takes the compose files of the checkout, so a changed init script is part of the
comparison. Files that git ignores, such as `.env`, are not there; variables of your shell are.
Your running project is not touched: names and ports are different, volumes start empty. To read
the changed rows PostgreSQL needs `wal_level=logical`, so effectdiff sets it in the copy and
restarts it once. Where that is not possible it says so and compares the statements.
`examples/go-postgres/effectdiff.compose.yaml` is a small example.

## Other services

Name the services yours calls over HTTP, and effectdiff compares what is sent to them:

```yaml
service:
  env:
    PAYMENTS_URL: "{{ http.payments.url }}"

dependencies:
  http.payments:
    upstream: https://api.payments.example
  http.mail:
    stubs:
      - request: POST /messages
        status: 202
        body: { queued: true }
```

`effectdiff trace --record` sends the scenarios once, calls the real services and keeps their
answers in `.effectdiff/recordings/`. Commit that directory. From then on both versions get the
recorded answers, and nothing leaves your machine. Headers, parameters and fields that look like
secrets are replaced before anything is written, but look through a recording before you commit it.

| `mode` | What answers |
|---|---|
| `recorded` | The recording. The default. A call that is not in it gets status 502 and is reported |
| `stub` | The answers in the config |
| `live` | The real service, several times per run and with all consequences. Only for sandboxes |

As soon as there is one such dependency, the service also gets the proxy variables
(`HTTPS_PROXY` and so on) and a certificate made for this run, so that calls to fixed addresses are
seen too. How well that works depends on the language. Go on macOS does not accept the certificate,
and Node.js reads the variables from version 22.21. The address in `{{ http.<name>.url }}` always works.

## Comparing

`effectdiff run` sends the same [scenarios](#scenarios) to both versions. The base version is
the commit where your branch left the default branch, `--base` picks another.

The exit code is 0 when nothing important changed, 1 when something did, and 2 when the
comparison itself failed. That includes a scenario that stops in the base version already. `--json` prints the result for other programs.

- `.effectdiff/report.html` shows every request with what both versions did, side by side. It is
  one file that works offline, so CI can keep it as an artifact. Press `?` for the keys. Values
  that differ are in it, so treat it like a log.
- `effectdiff show F1` explains a finding with the statements both versions ran.
- `effectdiff accept F1 --reason "new wording"` marks it as intended. The entry goes to
  `.effectdiff/accepted.yaml`, which you commit and review with the change. When the behaviour
  changes again, the finding is back.

| Severity | Examples |
|---|---|
| breaking | Another status, a field that is gone, null or of another type, a lost write, a reference to another record |
| warning | Another value, a new write, one query per row (N+1), a failing statement, a call to another service that is missing, repeated or different |
| info | A new field, other SQL with the same effect, another order. Does not affect the exit code |

How it avoids false alarms, without guessing:

- The base version runs twice, each time with fresh test data. What differs between those
  two runs is random, so only its type and presence are compared.
- Writes are compared by the rows that change in the database, not by the text of the statements.
  Rows written by a trigger or a cascade count, and another statement with the same effect does not.
- Ids that the database or the service generates are matched between the versions. Order 4
  may become order 5, as long as everything that referred to 4 now refers to 5.
- Times are compared relative to the request or to the creation of the test data.
- Writes of a transaction that was rolled back do not count.
- When there are differences, both versions run once more. What does not show up again is
  listed as unstable. Scenarios that involve chance, such as a random pick, get four more runs.

How well this works is measured: `make bench` applies 25 known regressions and 11 harmless
refactorings to [a small shop](bench/shop), and CI fails when one is missed or raises an alarm.

Not covered yet: calls to other services, effects of triggers, and results of queries that
do not reach the response.

## In the browser and while you work

```console
$ effectdiff run --watch
$ effectdiff ui
```

`run --watch` compares again after every change to a file that git does not ignore, until
Ctrl-C. Base is not run again while its commit, the config, the scenarios and the recordings
stay the same, so only the new version has to be built and started. After ten minutes, on a
new day, with a test command or with a `mode: live` dependency base runs again.

`effectdiff ui` shows the last result on `127.0.0.1` and opens the browser. It is the same page
as the report, and from it you can run a comparison, follow what it is doing and accept a
difference with a reason, which writes `accepted.yaml` as `effectdiff accept` does. Add
`--watch` to have the page follow your changes. The printed link carries a random token,
whoever has it can use the page while the command runs.

## In CI

There is a GitHub Action that keeps one comment on the pull request up to date:

```yaml
- uses: actions/checkout@v7
  with:
    fetch-depth: 0
- uses: YusufDrymz/effectdiff/action@main
```

`effectdiff report` writes the last result as Markdown, JUnit or JSON for other systems.
[docs/ci.md](docs/ci.md) has the full workflows, pull requests from forks and GitLab.

## Scenarios

A scenario is a list of requests that build on each other:

```yaml
# scenarios/order.yaml
name: place an order
steps:
  - request: POST /login
    save: { token: $.token }

  - request: POST /orders
    headers: { Authorization: "Bearer {{ token }}" }
    body: { items: [SKU-A, SKU-B] }
    save: { order: $.id }

  - request: GET /orders?after={{ order }}
```

`effectdiff trace` runs the scenarios against your working tree and shows what every
request did, including the work that goes on after the response:

```console
$ effectdiff trace
place an order
  1. POST /login -> 200 (1.1ms)
  2. POST /orders -> 201 (12.5ms)
       begin  -> BEGIN
       INSERT INTO orders DEFAULT VALUES RETURNING id  -> INSERT 0 1
       INSERT INTO items (order_id, sku) SELECT $1, unnest($2::text[])  -> INSERT 0 2
       commit  -> COMMIT
       after the response: INSERT INTO audit (order_id) VALUES ($1)  -> INSERT 0 1
  3. GET /orders?after=4 -> 200 (3.2ms)
       SELECT o.id, array_agg(i.sku ORDER BY i.id) FROM orders o JOIN ...  -> SELECT 4
```

You do not have to write them by hand:

- **`effectdiff record "place an order"`** starts the service with fresh test data and prints an
  address. Use the service there, with a browser or anything else, and press Ctrl-C. Tokens and
  the ids of what you created are taken from the responses again, and the recording is repeated
  once to make sure that it works. `--port 8080` lets your frontend find it in the usual place.
- **`effectdiff import har file.har`** reads what the network tab of a browser exports.
- **`effectdiff import openapi api.yaml`** takes the GET operations that have examples.
- **`effectdiff run -- npm test`** runs your own integration tests against both versions instead.
  They find the service at `$EFFECTDIFF_URL`. Requests pass one at a time, so that every query
  can be assigned to one.

Passwords and keys are never written to a scenario. A recording has `{{ env.EFFECTDIFF_PASSWORD }}`
instead, with the value in `.effectdiff/secrets.yaml`, which git ignores. In CI, set the variable.

| Key of a step | Meaning |
|---|---|
| `request` | Method and path. Redirects are not followed |
| `headers` | Request headers |
| `body` | Sent as JSON. `"{{ id }}"` alone keeps the type, so a number stays a number |
| `form`, `files` | Form fields and uploads, paths are relative to the scenario file |
| `graphql` | `query`, `variables` and `operation` |
| `text` | Sent as it is |
| `save` | Variables for later steps: `$.data[0].id`, `header Location` or `cookie csrf` |

Cookies are kept within a scenario. All scenarios share one database, in the order they
are listed in the config:

```yaml
scenarios:
  - scenarios/*.yaml
```

Requests are sent one at a time, so a query belongs to the request during which it
started. A step is over once no query is running, no transaction is open and nothing
happened for 50 ms, or after 2 s. `settle: { quiet: 100ms, limit: 5s }` changes that.
Background work that
starts even later is still recognized when it was on time in at least one other run.

There are JSON Schemas for both files in [schema](schema), and complete projects in
[examples](examples). [Compatibility](docs/compatibility.md) lists the languages, drivers and HTTP
clients they try.

## Config

| Key | Meaning |
|---|---|
| `build` | Command that builds the service, optional |
| `start` | Command that starts it. The port is in `$PORT` and in `{{ service.port }}` |
| `dockerfile` | Build and run a container instead of `build` and `start`, needs `port` |
| `port` | Port the container listens on |
| `ready` | Path that answers below 400 once the service is ready. Without it any HTTP answer counts |
| `ready_timeout` | How long to wait for that, `1m` by default |
| `env` | Environment variables for the service |

A dependency is called `postgres.<name>` and has these keys:

| Key | Meaning |
|---|---|
| `version` | PostgreSQL version, a tag of the official image |
| `image` | Another image instead, for example one with extensions |
| `setup` | Steps that create the schema and test data, in order. `sql: migrations/*.sql` runs all files by name |

It offers `{{ postgres.<name>.url }}`, and `host`, `port`, `user`, `password` and `database`
in the same way. Setup commands also get `PGHOST` and the other variables `psql` reads.

Git-ignored files are not part of the checkouts. If the service needs one, such as
`node_modules`, create it in `build`.

## Languages

The command line and the report speak English, Turkish, Spanish, German, Brazilian Portuguese,
Simplified Chinese and Japanese. The command line follows `--lang`, then `EFFECTDIFF_LANG`, then the
locale of the system, and stays English in CI. The report follows the browser and has a menu. JSON,
JUnit and pull request comments are always English.

## Build

```sh
make build
./bin/effectdiff version
```

The page of the report is written in Vue and committed as built, so the binary needs only Go.
After a change in `web`, run `make web`, which needs Node.js 22 or later. For `npm run dev`, copy
a `.effectdiff/last.json` to `web/dev-result.json`.

## License

[MIT](LICENSE)
