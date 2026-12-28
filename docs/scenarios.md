# Scenarios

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

There are JSON Schemas for both files in [schema](../schema), and complete projects in
[examples](../examples). [Compatibility](compatibility.md) lists the languages, drivers and HTTP
clients they try.
