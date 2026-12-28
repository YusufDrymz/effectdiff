# effectdiff in CI

`effectdiff run` writes its result to `.effectdiff/`. `effectdiff report` turns the last one
into something CI can show:

```sh
effectdiff report --format markdown --output comment.md   # for a pull request comment
effectdiff report --format junit --output effectdiff.xml  # one test case per request
effectdiff report --format json                           # the whole result
```

The Markdown ends with a hidden marker, by which the comment is found again. Give each service
of a repository its own `--key`. Values of the service are shown as literal text: they cannot
mention people, link issues, load images or add HTML. A comment stays below 60,000 characters.

In JUnit, a request with a breaking or warning difference fails.

## GitHub Actions

```yaml
# .github/workflows/effectdiff.yml
name: effectdiff
on: pull_request

permissions:
  contents: read
  pull-requests: write

jobs:
  effectdiff:
    runs-on: ubuntu-latest   # Linux with Docker
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0              # effectdiff looks for where the branch started
          persist-credentials: false  # the code under test needs no token
      # Set up here what your service needs to build and start.
      - uses: YusufDrymz/effectdiff/action@main
```

The action runs the comparison, writes the job summary, uploads `report.html` as the artifact
`effectdiff-report` and keeps one comment on the pull request up to date. The job ends with the
exit code of effectdiff: 0 no difference that matters, 1 differences, 2 the comparison failed.
To report without blocking, set `continue-on-error: true` on the step.

| Input | Default | Meaning |
|---|---|---|
| `version` | `source` | `source` builds the action's checkout with Go. `v1.2.3` or `latest` downloads a release |
| `config` | `effectdiff.yaml` | Config file, relative to `working-directory` |
| `args` | | More arguments of `effectdiff run`, such as `-- npm test`. Split at spaces and newlines, without quoting |
| `working-directory` | `.` | Directory to run in |
| `comment` | `true` | Comment on the pull request |
| `key` | | Name of the service, when the action runs more than once |
| `token` | `github.token` | Token for the comment |

The base is the merge base with the branch the pull request targets. `--base` in `args` picks
another.

### What runs with the token

effectdiff builds and starts the service of both versions, and runs your test command. The code
of the pull request therefore runs in the same job, on the same runner, as the step that writes
the comment. In the workflow above that job has a token with `pull-requests: write`. Code that
runs there, a dependency's install script included, can change files that a later step runs and
so get hold of that token. Pull requests from forks and from Dependabot get a read-only token
and cannot.

If your repository does not want that, keep the job that runs the code read-only and comment from
a second workflow:

```yaml
# .github/workflows/effectdiff.yml
name: effectdiff
on: pull_request

permissions:
  contents: read

jobs:
  effectdiff:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0
          persist-credentials: false
      - uses: YusufDrymz/effectdiff/action@main
        with:
          comment: false
```

```yaml
# .github/workflows/effectdiff-comment.yml
name: effectdiff comment
on:
  workflow_run:
    workflows: [effectdiff]
    types: [completed]

permissions:
  actions: read
  pull-requests: write

jobs:
  comment:
    if: github.event.workflow_run.event == 'pull_request'
    runs-on: ubuntu-latest
    steps:
      - uses: YusufDrymz/effectdiff/action/comment@main
```

This covers forks too, so it replaces the workflow of the next section. It protects the token
from the code that runs, not from someone who may push branches: a pull request from your own
repository can edit its workflow and ask for more permissions. And what the comment says comes
from the run of that code, see below.

### Pull requests from forks

Their token is read-only, so the action says so in a notice and does not comment. Dependabot
is treated the same way. A second workflow, which runs with the code of your default branch,
can do it:

```yaml
# .github/workflows/effectdiff-comment.yml
name: effectdiff comment
on:
  workflow_run:
    workflows: [effectdiff]   # the name of the workflow above
    types: [completed]

permissions:
  actions: read
  pull-requests: write

jobs:
  comment:
    if: >-
      github.event.workflow_run.event == 'pull_request' &&
      (github.event.workflow_run.head_repository.full_name != github.repository ||
       github.event.workflow_run.actor.login == 'dependabot[bot]')
    runs-on: ubuntu-latest
    steps:
      - uses: YusufDrymz/effectdiff/action/comment@main
```

It runs with write permission and reads what a run of untrusted code left behind, so:

- It checks out nothing and runs nothing from the artifact.
- It takes the pull request number only if that is the one open pull request of the run's branch
  at the commit the run tested. When the same commit is open against two branches, or the pull
  request is closed by then, nobody is told.
- It reads two files from the artifact, up to a size limit, and writes the comment again from
  the result, so the escaping does not depend on the fork.

A fork can still change what its own run reports. Read the comment on a fork as a claim of its
author, and do not use it as the only check. Do not add a checkout of the pull request to this
workflow, and do not use `pull_request_target` instead: both give the code of a stranger a token
that can write.

Workflows that run on `workflow_run` only start once they are on the default branch.

### Releases

With `version: v1.2.3` the action downloads these files of the release:

- `effectdiff_1.2.3_<linux|darwin>_<amd64|arm64>.tar.gz` with the binary `effectdiff`
- `checksums.txt` with a `sha256sum` line for each

The checksum finds a broken download. It does not protect against a release that someone
replaced. Pin the action to a commit if that matters to you.

## The image

`ghcr.io/yusufdrymz/effectdiff` holds effectdiff, git and the docker command, for Linux machines
where only Docker is installed. The service has to be built by its `dockerfile`, as the image has no
compilers:

```sh
docker run --rm --network host \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /tmp:/tmp -v "$PWD:$PWD" -w "$PWD" \
  ghcr.io/yusufdrymz/effectdiff run
```

`$PWD` has to be the root of the repository. The paths must be the same inside and outside, because
the Docker of the machine mounts files from them. Whoever has the socket controls that Docker, and
the files in `.effectdiff` will belong to root. With Docker Desktop, install the binary instead.

## GitLab

effectdiff reaches its containers on `127.0.0.1`, so the job has to run where Docker runs: on a
runner with the shell executor, or a Docker executor that has the Docker socket and uses the
host network. A `docker:dind` service does not work. The job needs git, Go, Docker, curl and jq.

For the merge request note, make a project access token with the `api` scope and store it as
the masked variable `EFFECTDIFF_TOKEN`. `CI_JOB_TOKEN` cannot write notes. Whoever can change
`.gitlab-ci.yml` on a branch can read the variables of its pipelines, so keep the token's role low.

```yaml
effectdiff:
  tags: [docker-shell]   # your runner
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
  variables:
    GIT_DEPTH: 0
  script:
    - go install github.com/YusufDrymz/effectdiff/cmd/effectdiff@main
    - export PATH="$(go env GOPATH)/bin:$PATH"
    - target=$CI_MERGE_REQUEST_TARGET_BRANCH_NAME
    - git fetch origin "+refs/heads/$target:refs/remotes/origin/$target"
    - |
      code=0
      # The code under test does not get the token.
      env -u EFFECTDIFF_TOKEN effectdiff run --base "origin/$target" || code=$?
      [ "$code" -le 1 ] || exit "$code"
      effectdiff report --format junit --output effectdiff.xml
      effectdiff report --format markdown --output effectdiff.md

      if [ -n "$EFFECTDIFF_TOKEN" ]; then
        api="$CI_API_V4_URL/projects/$CI_PROJECT_ID/merge_requests/$CI_MERGE_REQUEST_IID/notes"
        auth="PRIVATE-TOKEN: $EFFECTDIFF_TOKEN"
        me=$(curl -fsS -H "$auth" "$CI_API_V4_URL/user" | jq .id)
        note=$(curl -fsS -H "$auth" "$api?per_page=100" | jq --argjson me "$me" 'first(.[]
          | select(.author.id == $me and (.body | sub("\\s+$"; "") | endswith("<!-- effectdiff-report -->")))
          | .id)')
        if [ -n "$note" ]; then
          curl -fsS -o /dev/null -H "$auth" -X PUT --data-urlencode "body@effectdiff.md" "$api/$note"
        else
          curl -fsS -o /dev/null -H "$auth" -X POST --data-urlencode "body@effectdiff.md" "$api"
        fi
      fi
      exit "$code"
  allow_failure:
    exit_codes: 1   # differences are a warning, remove this to block
  artifacts:
    when: always
    paths:
      - .effectdiff/report.html
    reports:
      junit: effectdiff.xml
```

With `--key`, the marker is `<!-- effectdiff-report:<key> -->`.
