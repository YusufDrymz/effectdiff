# effectdiff

Git shows what changed in the code. effectdiff shows what changed in the behaviour.

It runs the old and the new version of a service with the same requests and compares
the responses, the SQL they run, the rows they write and the calls they make.

Early development. What works today is starting both versions side by side:

```yaml
# effectdiff.yaml
service:
  build: go build -o bin/api ./cmd/api
  start: ./bin/api          # has to listen on $PORT
  ready: /healthz
```

```console
$ effectdiff up --base main
base  http://localhost:52811  (3f2c9a1b7e)
head  http://localhost:52812  (a94be07c55 + uncommitted changes)
```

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

Both examples are in [examples](examples).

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
| `setup` | Steps that create the schema and test data, in order |

It offers `{{ postgres.<name>.url }}`, and `host`, `port`, `user`, `password` and `database`
in the same way. Setup commands also get `PGHOST` and the other variables `psql` reads.

Git-ignored files are not part of the checkouts. If the service needs one, such as
`node_modules`, create it in `build`.

## Build

```sh
make build
./bin/effectdiff version
```

## License

[MIT](LICENSE)
