# Config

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

MySQL, Redis, services from a compose file and calls to other services are described in
[Databases and other services](databases.md).

Git-ignored files are not part of the checkouts. If the service needs one, such as
`node_modules`, create it in `build`.
