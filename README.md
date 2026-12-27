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

Git-ignored files are not part of the checkouts. If the service needs one, such as
`node_modules`, create it in `build`.

## Build

```sh
make build
./bin/effectdiff version
```

## License

[MIT](LICENSE)
