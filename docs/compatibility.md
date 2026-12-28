# Compatibility

What has been tried with the services in [examples](../examples). Each of them runs in a container
and is compared with itself three times, which must find nothing, and with a lost write, a row that
refers to the wrong record and a payment that is made twice. All of these are found, with the one
exception [below](#a-wrong-reference-is-missed-when-the-insert-reads-the-whole-row-back).
`.github/workflows/compat.yml` repeats this.

## Tested

| Example | Runtime | Database access | Cache | HTTP clients |
|---|---|---|---|---|
| node-express | Node.js 24.24.0, Express 5.3.0 | pg 8.23.1, parameterized queries | redis 6.4.0 | `fetch` |
| node-prisma | Node.js 24.24.0, Express 5.3.0 | Prisma 7.10.1 with `@prisma/adapter-pg` | | `node:http`, `node:https` |
| python-fastapi | Python 3.13.18, FastAPI 0.170.1 | SQLAlchemy 2.1.10, psycopg 3.3.11 | redis 8.2.1 | requests 2.34.2, httpx 0.29.0 (HTTPS) |
| java-spring | Java 21, Spring Boot 4.2.1 | pgjdbc 42.7.15, HikariCP 7.1.0, `JdbcTemplate` | Lettuce 7.8.0 | `RestTemplate`, `java.net.http` (HTTPS) |
| php-pdo | PHP 8.4.29, built-in server | PDO mysqlnd, prepared on the server | phpredis 6.4.0 | curl extension, libcurl 8.24.0 |

Servers: PostgreSQL 17.12, MySQL 8.4.13, Redis 8.6.10.

Where two HTTP clients are named, the second one makes the HTTPS call. That call goes to a fixed
address, so it reaches effectdiff only through the proxy variables and with its certificate.

The drivers run with their default settings, except that PDO does not emulate prepared statements.
Other settings, such as TLS to a database, have not been tried.

## What does not work by itself

### Calls to `{{ http.<name>.url }}` from a container go through the proxy

The address is on `host.docker.internal`, the service also gets `HTTP_PROXY`, and `NO_PROXY` does
not name that host. The client then asks the proxy for the address of effectdiff itself, the call
gets status 502 and the report says `no answer for POST http://host.docker.internal:<port>/charges`.
Seen with `node:http`, `fetch`, requests, `RestTemplate` and the PHP curl extension.

Until this is fixed, exclude the host in the config:

```yaml
service:
  env:
    NO_PROXY: localhost,127.0.0.1,host.docker.internal
    no_proxy: localhost,127.0.0.1,host.docker.internal
```

Java does not read these. It gets system properties through `JAVA_TOOL_OPTIONS`, and an option on
the command line wins over them:

```sh
java "-Dhttp.nonProxyHosts=localhost|127.*|host.docker.internal" -jar app.jar
```

### PHP does not accept the certificate by itself

With `CURL_CA_BUNDLE` set, an HTTPS call from the curl extension of the `php:8.4.29-cli-alpine3.25`
image still fails with `SSL certificate problem: unable to get local issuer certificate`. The
variable belongs to the curl command, so the code has to pass it on:

```php
if ($bundle = getenv('CURL_CA_BUNDLE')) {
    curl_setopt($curl, CURLOPT_CAINFO, $bundle);
}
```

### A service that fails in both versions

When a request fails in base already, for one of the reasons above for example, `effectdiff run`
prints warnings and can still exit with 0. Read the warnings after setting up a service.

## Known gaps

### A wrong reference is missed when the insert reads the whole row back

Prisma inserts with `RETURNING` and every column of the table. All returned values count as ids
that the database made up, the reference among them. When head writes `order_id` 3 where base
writes 4, the two are taken for the same record and nothing is reported. The same happens with any
driver: in [go-postgres](../examples/go-postgres), add `RETURNING id, order_id` to the insert into
`audit` and pass `id-1` in head. Without the `RETURNING` the change is found.

### A shifted id can be reported as a wrong reference

The database's ids are matched between the versions when no statement has sent the same value. With
tiny test data that can happen by chance: the node-express and java-spring examples with
`quantity: 2` instead of 7 report `audit.id points to another record: 2 → 1` next to the lost write.
