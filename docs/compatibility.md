# Compatibility

What has been tried with the services in [examples](../examples). Each of them runs in a container
and is compared with itself three times, which must find nothing, and with a lost write, a row that
refers to the wrong record and a payment that is made twice. All of these are found.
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

### PHP does not accept the certificate by itself

With `CURL_CA_BUNDLE` set, an HTTPS call from the curl extension of the `php:8.4.29-cli-alpine3.25`
image still fails with `SSL certificate problem: unable to get local issuer certificate`. The
variable belongs to the curl command, so the code has to pass it on:

```php
if ($bundle = getenv('CURL_CA_BUNDLE')) {
    curl_setopt($curl, CURLOPT_CAINFO, $bundle);
}
```
