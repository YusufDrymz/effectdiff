# Databases and other services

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
[examples/go-postgres/effectdiff.compose.yaml](../examples/go-postgres/effectdiff.compose.yaml) is a
small example.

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
