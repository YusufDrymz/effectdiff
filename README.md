# effectdiff

Git shows what changed in the code. effectdiff shows what changed in the behaviour.

It runs the old and the new version of a service with the same requests and compares
the responses, the SQL they run, the rows they write and the calls they make.

Early development: only `effectdiff version` works today.

## Build

```sh
make build
./bin/effectdiff version
```

## License

[MIT](LICENSE)
