# Hub architecture

How the code of the team hub is laid out, and the rules that keep it that way. What the hub
does is in [README.md](README.md). What it speaks is in [docs/hub/protocol.md](../docs/hub/protocol.md).

The hub is one Go binary with one SQLite database. It depends on the standard library plus
the SQLite driver. Inside, it is a modular monolith: one package per feature under
`internal/`, plus a few shared packages they all build on.

## A request

```
net/http server (cmd/flagman-hub)
  └─ server.New: security headers → request log and metrics → auth.Middleware (who is calling)
       └─ routes.go: the route → a feature's handler (graphs/http.go)
            └─ service.go: may this person do it, in one transaction
                 ├─ rules.go, validate.go: pure decisions
                 └─ store.go: SQL
```

## Packages

| Package | Kind | What it holds |
|---|---|---|
| `cmd/flagman-hub` | program | `main` only calls `run(ctx, args, getenv, ...)`. `run` reads the settings, opens the store, builds the services and serves until a signal, then stops gracefully; or runs one of the other commands (`healthcheck`, `backup`). |
| `internal/server` | server | `routes.go`: every route of the hub in one file. `server.go`: the middleware, plus the small handlers of its own (health, `/api/v1/info`, `/api/v1/me`, static files). |
| `internal/auth` | feature | Who is calling: web sessions (OIDC, trusted proxy, emergency admin), fm's device flow and tokens, `Identity`. |
| `internal/graphs` | feature | Graphs: their snapshots, their journal of entries (`journal_*.go`), the history of their items (`history_*.go`), the live stream (`stream_*.go`), export and deletion. |
| `internal/api` | base | The protocol's common ground: reading JSON bodies by the protocol's rules, and writing answers and errors. |
| `internal/store` | base | Opening SQLite, migrations, `InTx` (`tx.go`), the time format (`time.go`), the audit log (`audit.go`). |
| `internal/config` | base | Settings from the environment, checked at start. |
| `internal/browser` | base | Opens a page in the default browser of the person who runs the local hub: the system's own call on Windows, `osascript` on macOS, `xdg-open` on Linux. |
| `internal/fsperm` | base | Keeps the data directory and the local owner's key to the hub's user on Windows, where file modes mean nothing (an access list of its own). A no-op elsewhere. |
| `web` | web pages | The pages and their scripts and styles, built into the binary (`embed`). `graph.js` is the graph's page, `/g/{id}`: it reads the graph through the protocol like any client. |
| `internal/metrics` | base | Counters for `/metrics`, written in the Prometheus text format without a library. A nil `*Metrics` counts nothing: a feature that counts (the event streams, #61) takes one through its `Config`, and its tests pass none. |

The journal is not a feature of its own: an entry moves the graph's `last_seq` in the same
transaction, refers to items of the current snapshot, and is deleted and exported with the
graph. So it lives in `graphs`, in files of its own (`journal_http.go`, `journal_service.go`,
`journal_store.go`, `journal_rules.go`) split the same way as the rest of the package.

The history of items is in `graphs` for the same reason (`history_*.go`): the hub writes it
in the transaction that stores a snapshot, matches its changes with the `move` entries of
the journal, and deletes and exports it with the graph.

The live stream is in `graphs` too (`stream_*.go`): its events are the graph's own changes.
After a transaction commits, the service wakes the graph's open streams (`stream_broker.go`);
the wake-up carries nothing, and each stream reads what changed from the graph's rows
(`stream_service.go`). So a stream sends entries in `seq` order with none missed, however
commits and wake-ups interleave. A change to a graph's snapshot also wakes the streams of
the graphs above it (`wakeParents`, through the `subgraph_links` table) with a wake-up of
another kind, which the stream passes on as the `subgraph` event without reading anything. The streams are the hub's only state outside the database,
and it is per process: the hub runs as one process. `main` registers `graphs.Service.Stop`
with `http.Server.RegisterOnShutdown`, since the server waits for open responses when it
stops.

**Which package may import which.** On every `go test ./...`, `internal/archtest` checks
the first three rules below for the non-test files under `internal/`. It also fails on a
package that is not in its table. The rule for `cmd` is not checked.

- A base package imports nothing of the hub.
- A feature imports base packages, and `auth` for `Identity`. Features never import each
  other otherwise, and never `server`. When two features need the same thing, it goes into
  a base package, or the server wires them together.
- `server` imports features and base packages. `cmd` imports everything.

## Inside a feature package

Each feature package splits its code into four kinds of file. `graphs` is the example to
copy.

| File | Holds | Does not hold |
|---|---|---|
| `http.go` | Handlers: decode and check the request in the order the protocol gives ("Errors"), call the service, write the answer. `fail` maps errors to protocol errors. | SQL, transactions, rules |
| `service.go` | The operations: who may do what, transactions (`store.InTx`), audit records. | `http.Request`, status codes (the answer kept for an `Idempotency-Key` is the one exception) |
| `store.go` | All the SQL of the package, as functions on a `store.Queryer` (a `*sql.DB` or a `*sql.Tx`). They return domain errors such as `ErrNotFound`, never `sql.ErrNoRows`. | Rules, HTTP |
| `rules.go`, `validate.go` and the like | Pure functions: conflict decisions, validation, canonical JSON. They are tested with tables. | I/O of any kind, randomness |

Handlers are methods of the feature's `Service`, named after what they serve (`Create`,
`GetSnapshot`). The feature's dependencies come in through `New(db, Config{...})`. The hub
has no package-level state: tests build as many hubs as they need.

`auth` is older than this layout and follows it loosely:
- `tokens.go` and `users.go` are its stores;
- `device_api.go`, `device_pages.go` and `handlers.go` are its handlers;
- `client_addr.go` works out the caller's address.
- `access_rules.go` holds its pure decisions: the role, the allowlist and the public identity
  providers.

## Errors

- Store and service return domain errors: `ErrNotFound`, `ErrNotOwner`, or a type that
  carries the details (`*RevConflict{Rev}`).
- Each feature has one `fail(w, op, err)`: it maps known errors to the protocol's codes.
  Anything else is logged with `op` and answered `500 internal`, without the cause.
  `graphs` works this way; `auth` is older and still answers errors in its handlers.
- Request problems (`415`, `413`, `bad_json`, `invalid` with the field) are answered by
  `api.ReadJSON` and the feature's validation before any service call.

## Logs and audit

- `slog` writes JSON to stdout.
- The request log has the method, the path (never the query), the status and the duration.
- Audit records go through `store.Audit`: a row of the `audit` table and a `"msg":"audit"`
  line on stdout. Inside a transaction, `Add` stores the record with the action, and `Emit`
  writes the line after the commit. An action without a transaction of its own calls `Write`.
  What must not reach a log (the text of a hidden entry) goes into `Private`: the table only.
- Never log tokens, codes, cookies, passwords, request bodies or snapshot content. Ids are fine.

## Web pages

- The sign-in pages (`auth`) are Go `html/template`. The graph's page, `/g/{id}`, is static
  (`web/static/graph.*`): the server only checks the sign-in and serves the file, and the
  script reads the graph through the protocol and the stream, like any other client.
- Text from people (titles, questions, notes, names, even ids) reaches the page only as text:
  the script builds elements with `createElement` and text nodes, makes links only from
  `http` and `https` URLs, and never uses `innerHTML` or its relatives. `web/web_test.go`
  fails on them; `cmd/flagman-hub/browser_test.go` opens a graph full of markup in a headless
  browser and fails if any of it loads or runs. The CSP stops inline script on top of that.
- The graph's layout is ported from the local page, `plugin/page/taskgraph.html`, function
  by function. A change to the layout there belongs in `graph.js` too. What both pages work out
  the same way (what a link is, the text for an agent, which items are not linked) is in
  `graphmodel.js`; the local page carries a copy of it, and `tests/test_page.py` keeps the two
  equal.

## Database

- SQLite, `STRICT` tables, foreign keys on.
- `_txlock=immediate`: a transaction holds the write lock from its start, so what it reads
  stays true until it commits.
- Migrations are numbered files in `internal/store/migrations`, applied at start. Never edit
  one that has shipped; add the next.
- Times are text in `store.TimeLayout` (UTC, milliseconds), so they sort in time order.

## Tests

- **Handlers.** Each feature tests its handlers through HTTP, with `httptest` and a real
  store in a temp directory.
- **Pure rules.** Table tests.
- **The protocol.** The fixtures in `docs/hub/fixtures` run here and in the Python
  reference, so the hub and fm cannot drift apart.
- **The whole hub.** `cmd/flagman-hub` tests start it on a real port through `serve`
  (plain and TLS) and check the commands through `run`. In CI they also run sign-in
  against a real Keycloak.
- **Routes.** `server/routes_test.go` lists the API surface and checks which handler serves
  each route. A route that is lost from `routes.go`, misspelled, or bound to the wrong
  handler fails there.

## Adding an endpoint

1. Write it into `docs/hub/protocol.md`, with fixtures if it takes or returns data.
2. SQL goes into the feature's `store.go`, with a migration if the schema changes.
3. The decision goes into `service.go`, and into a pure function if it can be one, with a
   table test.
4. Add the handler to `http.go`, and a new error to `fail`.
5. Add one line to `server/routes.go` and one to `routes_test.go`. Mount the handler in the
   feature's test harness.
6. Write an HTTP test of the answers, the errors in the protocol's order, and who may call it.

## What the hub does not use, and why

- **Interfaces for stores, repositories, DI containers, Clean Architecture layers.** There
  is one database and one implementation, so they would add code and indirection and catch
  nothing. Tests use a real SQLite in a temp directory instead of mocks.
- **An ORM or SQL code generation.** The SQL is short and sits in one file per feature,
  where it can be read whole.
- **A web framework.** Go's `http.ServeMux` has method and path patterns. Each dependency is
  one more thing for the companies that run the hub to audit.
