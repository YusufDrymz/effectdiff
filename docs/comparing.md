# How the comparison works

`effectdiff run` sends the same [scenarios](scenarios.md) to both versions. The base version is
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

How well this works is measured: `make bench` applies 42 known regressions and 20 harmless
refactorings to [a small shop](../bench/shop), and CI fails when one is missed or raises an alarm.

Not covered: what triggers and cascades do in MySQL and MariaDB, results of queries that do not
reach the response, gRPC and WebSocket.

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
