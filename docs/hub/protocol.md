# Flagman hub protocol, version 1

The contract between the team hub (`flagman-hub`, Go, in `hub/`) and its clients: `fm` and
the hub's own web pages. Both sides build against this document and test against the
fixtures in [`fixtures/`](fixtures/). Part of the 2.0.0 work, see
[#54](https://github.com/makspost5/Flagman/issues/54).

**Status: released with 2.0.0.** Changes follow the rules in [Versioning](#versioning).

Key words: **must** and **must not** are requirements that a test can check; **should** is a
recommendation.

## Contents

- [Overview](#overview)
- [Conventions](#conventions)
- [Errors](#errors)
- [Authentication](#authentication)
- [Endpoints](#endpoints)
- [Snapshots](#snapshots)
- [Journal entries](#journal-entries)
- [Answers and wait-me](#answers-and-wait-me)
- [Moves from the web](#moves-from-the-web)
- [Live updates (SSE)](#live-updates-sse)
- [What the client must do before sending](#what-the-client-must-do-before-sending)
- [Trust](#trust)
- [Versioning](#versioning)
- [Fixtures](#fixtures)

## Overview

A graph on the hub has two channels:

- **Snapshot.** The graph itself (items, stages, statuses, dependencies), written only by
  the graph's owner, from `fm`. Each snapshot replaces the previous one as a whole. It is
  the local `taskgraph.js` (format version 1) passed through an allow-list of fields.
- **Journal.** Append-only entries that people write: decisions, questions, answers,
  handoffs, blockers, comments, moves. The owner's agent writes notes through `fm`; teammates
  answer, comment and move items on the web. Entries are never edited; a wrong one is hidden.

A teammate who answers a question on the web writes a journal entry; the owner's `fm` pulls
it and moves the item out of `wait-me` in the local graph, and the next snapshot carries the
new status. A teammate who changes an item's status or stage on the web writes a `move`
entry, which the owner's `fm` applies the same way. Nobody but the owner writes the snapshot.

## Conventions

- **Base path:** every endpoint below is under `/api/v1`. Web pages (`/g/{id}`, `/device`)
  are not part of the API.
- **JSON:** request and response bodies are JSON objects in UTF-8. Every `POST` and `PUT`
  must have `Content-Type: application/json` (a `charset=utf-8` parameter is allowed) and a
  JSON object as its body, `{}` when there is nothing to send; another content type gets
  `415`. A body that is not a JSON object, is not valid UTF-8, or holds an unpaired surrogate
  escape (`"\ud800"`) gets `400 bad_json`. Responses carry
  `Content-Type: application/json; charset=utf-8` and `Cache-Control: no-store`.
- **Unknown fields:** the hub rejects a request that has a field this document does not
  list (`400 unknown_field`). Clients must ignore response fields they do not know.
- **Absent and null:** in requests an optional field may be absent or `null`; both mean
  "not set". In responses the optional fields of an entry and of graph metadata are always
  present, with `null` when not set. A snapshot comes back as the hub stored it (see
  [Snapshots](#snapshots)).
- **Times** set by the hub are RFC 3339 in UTC with milliseconds:
  `2026-12-08T07:59:26.123Z`. Clients must accept any RFC 3339 time. Times inside a
  snapshot are the owner's local times, copied from `taskgraph.js` as they are.
- **Characters and bytes:** text limits are counted in characters (Unicode code points),
  except the journal entry `body`, which is limited in bytes of its UTF-8 encoding.
- **Strings** must not contain control characters other than tab and line feed, nor the
  bidirectional overrides and isolates that make text read differently from what it is: the
  hub rejects U+0000–U+0008, U+000B–U+001F, U+007F–U+009F, U+202A–U+202E and U+2066–U+2069
  (`400 invalid`).
- **Ids:** graph ids, user ids and token values are opaque strings. Clients must not parse
  them. A graph id matches `^[a-z0-9]{1,64}$`; the hub makes 12 characters from a
  cryptographically secure random source.
- **Request size:** a request body is at most 1 MiB (`PUT` and `POST` of snapshots) or
  64 KiB (everything else); larger bodies get `413 too_large`.
- **Client identification:** `fm` sends `User-Agent: flagman-fm/<version>`.
- **No cross-origin access:** the hub sends no CORS headers.

## Errors

Every error response, except `304` and the stream, has this body:

```json
{"error": {"code": "rev_conflict", "message": "the hub has snapshot rev 8; this one was based on rev 7", "field": null, "details": {"rev": 8}}}
```

- `code`: a stable machine-readable string from the table below. Clients decide what to do
  by `code` and the HTTP status, never by `message`.
- `message`: an English sentence for people. It may change at any time.
- `field`: for validation errors, the path of the offending field in the request body, such
  as `snapshot.items[3].title`: object keys joined with `.`, list indexes as `[n]` counted
  from 0. `null` otherwise.
- **Order of checks:** credentials (`401`), the `Origin` of a web request (`403 bad_origin`),
  the graph or entry exists (`404`), permissions that do not depend on the body (owner,
  admin, author: `403 forbidden`), the body (`415`, `413`, `400`), then permissions that do
  (which kinds of entry a channel may write: `403 forbidden`); the first that fails answers. When the body has several problems the
  hub reports one; which one is not specified.
- `details`: an object with extra data for some codes (listed below), otherwise `null`.

| Status | `code` | When | `details` |
|---|---|---|---|
| 400 | `bad_json` | The body is not a JSON object. | |
| 400 | `unknown_field` | A field this document does not list. | |
| 400 | `invalid` | Wrong type, value, format or reference; a missing required field. | |
| 400 | `too_long` | A text over its limit. | `{"max": N}` |
| 400 | `too_many` | A list over its limit. | `{"max": N}` |
| 400 | `authorization_pending`, `slow_down`, `access_denied`, `expired_token`, `invalid_grant`, `unsupported_grant_type` | Token endpoint, see [Authentication](#authentication). | |
| 401 | `unauthorized` | No credentials, or an expired or revoked access token. Sent with `WWW-Authenticate: Bearer`. | |
| 403 | `forbidden` | Signed in, but not allowed (not the owner, not an admin, wrong channel). | |
| 403 | `bad_origin` | A web request that changes something from another origin, or with neither the hub's `Origin` nor `Sec-Fetch-Site: same-origin`. | |
| 404 | `not_found` | No such graph, entry or endpoint, or the graph was deleted. | |
| 405 | `method_not_allowed` | | |
| 409 | `rev_conflict` | The snapshot, or a move whose item changed since, was based on another revision. | `{"rev": N}`, the current one |
| 409 | `idempotency_key_reused` | The same `Idempotency-Key` came with a different request. | |
| 409 | `subgraph_status` | A move of an item linked to a subgraph, whose status and stage come from it. Field `item`. | |
| 413 | `too_large` | The body is over the size limit. | `{"max": N}` bytes |
| 415 | `unsupported_media_type` | A body that is not `application/json`. | |
| 429 | `rate_limited`, `too_many_streams` | Too many requests or open streams. `Retry-After` gives seconds. | |
| 500 | `internal` | A bug on the hub. The message says nothing about the cause. | |
| 503 | `unavailable` | The hub is starting, stopping or its database is busy. `Retry-After` may be set. | |

A client must not retry a `4xx` other than `401` (after a refresh, see below), `408` and
`429`. It should retry `429`, `5xx` and network errors with a growing pause, and honour
`Retry-After`.

What `fm` does with a queued record the hub refuses for good:

- `400` or `403` on an entry: drops it from the queue and keeps it, with the code and
  field, for `fm hub status`. Exception: `400 invalid` on `item` while a snapshot of the
  graph is still queued or in conflict; the entry stays queued until the snapshot is in.
- `404` for the graph: stops syncing it; `fm hub status` says the graph is gone from the hub.
- `400` or `413` on the snapshot: the client prepared something the hub does not take (a
  bug on one side, or a hub with other limits). Stops sending snapshots of the graph and
  reports the code and field; entries wait.
- `409 idempotency_key_reused`: a bug in the client. Drops the record and reports it.
- `403` on the snapshot: the graph has another owner now (see
  [`POST .../owner`](#post-apiv1graphsidowner)); stops syncing it and says who owns it.
- `409 rev_conflict`: see [`PUT .../snapshot`](#put-apiv1graphsidsnapshot).

## Authentication

Two kinds of callers:

- **Web pages** sign in through SSO and then hold a session cookie, or sit behind a trusted
  proxy that signs people in (`oauth2-proxy`); both are issue #57. The cookie is
  `HttpOnly`, `SameSite=Lax`, and `Secure` with the `__Host-` prefix when the base URL is
  `https`.
- **`fm`** uses a bearer token: `Authorization: Bearer <access token>`. It gets tokens with
  the device flow below.

Three kinds of requests follow from this:

- a **bearer request** carries a valid bearer token, whatever cookies it also carries; a
  request with an `Authorization` header whose token is not valid is anonymous (`401` where
  credentials are needed), even when it also carries a session cookie;
- a **web request** is any other request in which the person is signed in, by the session
  cookie or by the trusted proxy;
- an **anonymous request** has neither: `GET /api/v1/info` and the token endpoints
  (`/device/code`, `/token`, `/token/revoke`), which take no credentials.

**Cross-site requests.** A web request with a method other than `GET` and `HEAD` must carry
an `Origin` header equal to the hub's origin: the scheme, host and port of
`FLAGMAN_HUB_BASE_URL`. When the browser sends `Origin: null` or no `Origin` (an extension
can make it), `Sec-Fetch-Site: same-origin` stands in for it, which pages cannot set;
browsers send that header only to HTTPS and `localhost`. Any other `Origin` gets `403
bad_origin` whatever `Sec-Fetch-Site` says, and so does a request with neither. Bearer and
anonymous requests are not checked for `Origin`; `fm` sends none. Web sign-in, by cookie or
by proxy, needs `FLAGMAN_HUB_BASE_URL` to be set, so that the origin never comes from request
headers a proxy may rewrite; without it the hub serves only bearer and anonymous requests.

**Bearer requests do less than the web.** The agent that holds a token reads text written
by other people, so a token can do the person's own work and no more: admin powers (handing
a graph to someone else, deleting someone else's graph, hiding someone else's entry) work
only in web requests and answer bearer requests with `403 forbidden`.

When a web session or a token is revoked, or its person removed, the hub closes the streams
opened with it within a minute. The hub checks the credentials of a stream again every
minute, and it sends no event on a check older than that: the next event checks first. A
check that fails (the hub cannot read its database) or takes longer than 10 seconds counts
as a revoked sign-in, and the stream ends; the client's reconnect goes through the full
sign-in and gets `503` while the hub cannot check. A stream of a person signed in by the
trusted proxy ends after 10 minutes, and sends nothing after that, so that the browser
reconnects through the proxy and the proxy checks the sign-in again.

Tokens and device codes are opaque strings that start with `fmh_` (access tokens `fmh_at_`,
refresh tokens `fmh_rt_`, device codes `fmh_dc_`), so that secret scanners, `fm`'s own included, recognise them. The hub stores
only their hashes. A token never appears in a URL, a log line or an error message, and `fm`
never prints it, takes it as an argument or reads it from an environment variable.

### Device flow

Follows [RFC 8628](https://www.rfc-editor.org/rfc/rfc8628) with JSON bodies and this
document's error format.

**1. Start.** `POST /api/v1/device/code`, no credentials, body `{}`:

```json
{
  "device_code": "fmh_dc_4kQ9...",
  "user_code": "WDJB-MJHT",
  "verification_uri": "https://hub.example.com/device",
  "verification_uri_complete": "https://hub.example.com/device?code=WDJB-MJHT",
  "expires_in": 600,
  "interval": 5
}
```

`fm` prints `verification_uri` and `user_code` (it may also print the complete URI) and
never the `device_code`. The person opens the page, signs in through SSO, checks that the
code on the page is the one in their terminal and confirms.

Someone could send a person a link with their own code in it and get a token for that
person. The `/device` page makes this hard: it shows when the code was requested and from
which address and client (`User-Agent`), says to confirm only a sign-in the person has just
started in their own terminal, and asks for an explicit confirmation even when the code came
in the link. A user code is 8 letters from `BCDFGHJKLMNPQRSTVWXZ`, shown as `XXXX-XXXX`,
accepted in any case and with or without the dash; it works once and expires with its device
code. The hub limits how often codes may be requested: 10 in 10 minutes per address (for
IPv6, per /64; behind a reverse proxy listed in `FLAGMAN_HUB_REVERSE_PROXIES`, the address
of the client), and at most 1000 codes wait at once; more get `429 rate_limited` with
`Retry-After`. Entering codes on `/device` is limited per signed-in person, 20 in 15
minutes, so people behind one proxy do not share the limit. A hub where nobody can confirm a
code (no `FLAGMAN_HUB_BASE_URL` or no sign-in through SSO) answers `POST /device/code` with
`404 not_found`.

**2. Poll.** `POST /api/v1/token` every `interval` seconds:

```json
{"grant_type": "urn:ietf:params:oauth:grant-type:device_code", "device_code": "fmh_dc_4kQ9..."}
```

Until the person confirms, the answer is `400 authorization_pending`. On `400 slow_down` the
client adds 5 seconds to its interval for the rest of the flow. `400 access_denied` (the
person declined) and `400 expired_token` (more than `expires_in` passed) end the flow.

On success, `200`:

```json
{
  "access_token": "fmh_at_...",
  "token_type": "Bearer",
  "expires_in": 3600,
  "refresh_token": "fmh_rt_...",
  "user": {"id": "u_8d2k4m1q", "login": "ivan", "name": "Ivan Petrov"}
}
```

A device code works once: a second successful poll gets `400 invalid_grant`.

### Refresh

`POST /api/v1/token`, no credentials:

```json
{"grant_type": "refresh_token", "refresh_token": "fmh_rt_..."}
```

`200` with `access_token`, `token_type`, `expires_in` and `user`. If the answer also has a
`refresh_token`, the client must store it in place of the old one. Hub 2.1.0 and later
rotate: every refresh answers with a new `refresh_token`, and the old one stops working (hub
2.0.x answers without one). A revoked or expired refresh token gets `400 invalid_grant`: the
client stops syncing and tells the person to run `fm hub login` again.

A replaced refresh token that comes back gets `400 invalid_grant` as well. Within a minute of
its refresh that is all: two clients sharing one credentials file refreshed at the same
moment, and the one that lost reads the file again and goes on with the token the other
saved (`fm` also reads the file before every refresh). Later than that, two copies of the
sign-in exist, one of them probably stolen: the hub ends the sign-in, with every access
token from it, and writes `access_removed` with `"reason":"refresh_reused"` to its audit
log. The person runs `fm hub login` again. Revoking a replaced refresh token revokes its
sign-in too. The hub keeps the last 50 replaced tokens of a sign-in; an older one is only
refused.

Strict rotation has a cost: when the hub has replaced the token but its answer never reaches
the client (a dropped connection, a timeout, the client killed before it saved), the client
still holds the old token. Within the minute it is refused, later it ends the sign-in and
leaves the same audit record as a copy would. So `refresh_reused` means "check with the
person", not always theft; the person runs `fm hub login` again either way.

Access tokens live one hour. A refresh token stops working 90 days after the sign-in, after
30 days without use, or when it is revoked, whichever comes first; the person then runs
`fm hub login` again. The client refreshes when the access token has expired or a request gets
`401 unauthorized`, then repeats the request once. A second `401` is final.

### Revoke

`POST /api/v1/token/revoke`, no credentials, body `{"token": "fmh_rt_..."}`. Revokes the
refresh token and every access token issued from it. An access token in `token` revokes the
same way: the refresh token it came from and all its access tokens. Always `204`, also for an unknown
token ([RFC 7009](https://www.rfc-editor.org/rfc/rfc7009)). `fm hub logout` calls it and then
deletes its credentials file. Revoking all tokens of a person, or one token of someone else,
happens on the web and is not part of this protocol.

### Local owner

A hub started with `FLAGMAN_HUB_LOCAL=1` serves one person on their own machine
([hub README](../../hub/README.md#local-mode)). It has no device flow (`/api/v1/device/code`
answers `404`). The owner's key is in the file `local-owner.key` in the hub's data directory,
which only the person's user of the operating system can read; the client sends it as
`Authorization: Local KEY`. Every other hub answers these endpoints `404`.

- `POST /api/v1/local/token`, no body. `200` with the same body as the device flow's token
  answer (`access_token`, `token_type`, `expires_in`, `refresh_token`, `user`). The tokens then
  refresh and revoke as above.
- `POST /api/v1/local/signin-link`, no body. `200` with `{"url": "http://127.0.0.1:PORT/auth/local?code=...",
  "expires_in": 120}`. Opening the URL in a browser signs it in as the owner once; a used or
  expired code shows a page that says so (`403`).
- `POST /api/v1/local/shutdown`, no body. `202` with `{"stopping": true}`, then the hub stops
  cleanly, as on SIGTERM.

A missing or wrong key gets `401 unauthorized`; after five wrong keys from one address within
15 minutes, `429 too_many_requests` until the oldest of them is 15 minutes old. A request to
the local hub whose `Host` is not the hub's own `127.0.0.1:PORT` gets `421` before anything
else, whatever its path.

## Endpoints

| Method and path | Who | What |
|---|---|---|
| `GET /api/v1/info` | anyone | Hub and protocol version, limits. |
| `POST /api/v1/device/code` | anyone | Start the device flow. |
| `POST /api/v1/token` | anyone | Device flow poll and refresh. |
| `POST /api/v1/token/revoke` | anyone with the token | Revoke a sign-in by its refresh or access token. |
| `GET /api/v1/me` | signed in | The current user. |
| `GET /api/v1/graphs` | signed in | Active or archived graphs with title and progress. |
| `POST /api/v1/graphs` | signed in | Publish a graph with its first snapshot; the caller owns it. |
| `GET /api/v1/graphs/{id}` | signed in | Graph metadata. |
| `PUT /api/v1/graphs/{id}/archive` | owner or web admin | Archive or restore the graph. |
| `DELETE /api/v1/graphs/{id}` | owner; admin from the web | Delete the graph, its snapshots and its journal. |
| `POST /api/v1/graphs/{id}/owner` | admin from the web | Hand the graph to another person. |
| `GET /api/v1/graphs/{id}/snapshot` | signed in | The current snapshot. |
| `PUT /api/v1/graphs/{id}/snapshot` | owner | Replace the snapshot. |
| `GET /api/v1/graphs/{id}/entries` | signed in | Journal entries after a sequence number. |
| `POST /api/v1/graphs/{id}/entries` | signed in, see [who may write what](#who-may-write-what) | Add an entry. |
| `POST /api/v1/graphs/{id}/entries/{seq}/hide` | the entry's author; admin from the web | Hide an entry. |
| `GET /api/v1/graphs/{id}/stream` | signed in | Server-sent events for the graph. |
| `GET /api/v1/graphs/{id}/export` | signed in | The graph, its snapshot and journal in one document. |
| `GET /api/v1/graphs/{id}/subgraphs` | signed in | The graph's items linked to other graphs, with their progress. |
| `GET /api/v1/graphs/{id}/parents` | signed in | The items of other graphs that link to this graph. |
| `GET /api/v1/graphs/{id}/items/{item}/history` | signed in | When an item's status and stage changed, and who changed them. |

"Signed in" means any person who passed SSO (role `member` or `admin`, issue #57): every
signed-in person may read every graph of the installation, including archived graphs.

Unless stated otherwise, a missing graph gets `404 not_found`, and a request without valid
credentials gets `401 unauthorized` before anything else is checked (see the order of
checks under [Errors](#errors)).

### `GET /api/v1/info`

No credentials. `fm hub login URL` calls it first to check that the URL is a Flagman hub
that speaks this protocol.

```json
{
  "api": 1,
  "hub_version": "2.0.0",
  "base_url": "https://hub.example.com",
  "features": ["item_moves", "group_frames"],
  "limits": {"request_bytes": 65536, "snapshot_bytes": 1048576, "entry_body_bytes": 4096, "entries_page": 500}
}
```

`api` is the protocol version (this document is 1). `base_url` is
`FLAGMAN_HUB_BASE_URL`, or the URL the request came to when that is unset. `features` lists
optional additions within protocol version 1 that the hub supports (see [Versioning](#versioning)); a hub that follows
this document sends `["item_moves", "group_frames"]`:

- `item_moves`: the hub takes `move` entries with their request fields `status`, `stage` and
  `base_rev`, and keeps the history of items (see [Moves from the web](#moves-from-the-web)).
- `group_frames`: the hub takes the fields `frame` and `after` of a group in a snapshot and its
  page draws them (see [Format](#format)). To a hub without it the client
  sends the graph without these two fields, so the graph stays in sync, and tells the owner
  that the hub does not show frames.

Field-level snapshot limits are in
[`fixtures/snapshot-fields.json`](fixtures/snapshot-fields.json).

### `GET /api/v1/me`

```json
{"id": "u_8d2k4m1q", "login": "ivan", "name": "Ivan Petrov", "role": "member"}
```

A user object, here and in entries and graph metadata, has:

- `id`: the hub's opaque id of the person; stable.
- `login`: the short name shown as `@login`; unique on the hub. Taken from the IdP
  (`preferred_username`, or the part of the e-mail before `@`). When it is already taken by
  another person, the hub appends a number (`ivan2`); a person keeps their login once given.
- `name`: the display name, or `null`.

`role` (`member` or `admin`) is returned by `/me` only.

### `POST /api/v1/graphs`

Body: `{"snapshot": {...}}`, the first snapshot (see [Snapshots](#snapshots)). Optional
header `Idempotency-Key` (see below). `201` with the graph metadata and a `Location` header
pointing at `/api/v1/graphs/{id}`.

### Graph metadata

`GET /api/v1/graphs/{id}` returns, and `POST /api/v1/graphs` creates:

```json
{
  "id": "k7q2m9x4p1ab",
  "url": "https://hub.example.com/g/k7q2m9x4p1ab",
  "owner": {"id": "u_8d2k4m1q", "login": "ivan", "name": "Ivan Petrov"},
  "created_at": "2026-12-08T07:59:26.123Z",
  "rev": 1,
  "updated_at": "2026-12-08T07:59:26.123Z",
  "owner_synced_at": "2026-12-08T07:59:26.123Z",
  "last_seq": 0
}
```

- `url`: the permanent address of the graph's web page, `/g/{id}` under `base_url`.
- `rev`, `updated_at`: the current snapshot revision and when the hub stored it.
- `owner_synced_at`: the last time the owner's `fm` (a bearer token of the owner) called any
  endpoint of this graph. The web page warns when it is old. It moves even when nothing in
  the graph changed. Archiving pauses these timestamp writes and the warning.
- `archived` is `true` for archived graphs and omitted for active graphs.
- `last_seq`: the `seq` of the newest journal entry, `0` when there is none.

### `GET /api/v1/graphs`

The active graphs, most recently updated snapshot first (`updated_at`). Answers and
comments do not move a graph. `200` with the following fields.

```json
{
  "graphs": [
    {
      "id": "k7q2m9x4p1ab",
      "url": "https://hub.example.com/g/k7q2m9x4p1ab",
      "owner": {"id": "u_8d2k4m1q", "login": "ivan", "name": "Ivan Petrov"},
      "created_at": "2026-12-08T07:59:26.123Z",
      "rev": 14,
      "updated_at": "2026-12-09T10:02:11.481Z",
      "owner_synced_at": "2026-12-09T10:02:11.481Z",
      "last_seq": 6,
      "key": "T-1",
      "title": "Payments retry",
      "mine": true,
      "items": {"total": 9, "done": 4, "waiting": 1}
    }
  ]
}
```

- Each graph has the fields of the [graph metadata](#graph-metadata), and from its current
  snapshot:
  - `key`, `title`: the snapshot's `task.key` and `task.title`, `null` when missing or empty;
  - `items`: how many items it has, how many are `done`, and how many wait on a person
    (`wait-me`).
- `mine`: the caller owns the graph.
- An empty hub answers `{"graphs": []}`. Without `preview=1` the list is unpaged.

Both list modes accept two independent filters. Invalid values return `400 invalid`.

- `archived=1` selects the archive. The default `0` selects active graphs.
- `show_completed=0` excludes graphs with at least one item and every item done.
  The default `1` includes them. An empty graph is never complete.

Progress, completion and waiting in this list come from the snapshot. An item linked to a
subgraph counts with the status its owner last sent, so the list can lag behind the
graph's page until the owner's `fm` syncs.

These filters apply before search and pagination and also restrict the three counts.

The web catalog requests `GET /api/v1/graphs?preview=1`. Only this mode accepts the
following optional parameters. Invalid values return `400 invalid` with the parameter name.

- `limit` is 1 through 60, default 24. `offset` is nonnegative, default 0.
- `scope` is `all` (default), `mine` or `waiting` (graphs with an item in `wait-me`).
- `q` matches a substring of the key, title, owner's name or login, case insensitive.
  The trimmed, lowercased query may contain up to 512 UTF-8 bytes.

The hub filters before paging. The result also contains `counts` with the pre-search
`all`, `mine` and `waiting` totals and `more: true` when another page is available.
The list can change between requests. Each graph includes a `preview` object.

| Field | Meaning |
|---|---|
| `statuses` | Status of each of the first 18 items in snapshot order, or all if fewer. |
| `edges` | Up to 36 pairs of zero-based indexes into `statuses`, from prerequisite to dependent. A frame that comes `after` another adds pairs from the items that one ends with to those it starts with. |
| `conflicts` | Up to 36 pairs in the sample where neither item is done. |
| `partial` | True when any of these limits truncated the drawing. Counts still cover the whole graph. |
| `notes` | Journal entries other than hide records. A hidden entry counts once, as in the notebook. |

The preview response has an `ETag`. Send its value in `If-None-Match` on the same
request. The hub checks access before responding with `304` and no body for an unchanged page.
The response retains `Cache-Control: no-store`. The catalog keeps one first page per tab in
session storage and validates it before displaying it again.

### `PUT /api/v1/graphs/{id}/archive`

Owner or web admin. Send `{"archived":true}` to archive or `{"archived":false}` to
restore. Returns `204`, including for a repeat. The change applies to the whole team.
The URL, revision, update time and journal stay the same. Reads, writes and export
continue to work. A snapshot update does not restore a graph. The stream sends
updated metadata when the archive state changes.

### `DELETE /api/v1/graphs/{id}`

The owner, or an admin in a web request. `204`. The graph, its snapshots, its journal and
the history of its items are gone; afterwards every
endpoint of the graph answers `404`. Open streams get a `deleted` event and are closed.
`fm hub unpublish` calls it only when asked to.

### `POST /api/v1/graphs/{id}/owner`

An admin in a web request only; anyone else, an admin's token too, gets `403 forbidden`.
Body `{"login": "maria"}`. `200` with the graph metadata; `owner_synced_at` is `null` until
the new owner's `fm` syncs. Handing a graph to its owner changes nothing and answers `200`
too. An archived graph is handed over and stays archived. The change and the audit record
(`graph_owner_changed`) are one transaction, and open streams then get the `graph` event.

The previous owner keeps reading the graph like everyone else, and loses what only the owner
may do: their next `PUT` of the snapshot gets `403 forbidden` (`fm` then stops syncing that
graph and says who owns it now), and so do their agent entries, archive and delete. Those
are the new owner's now. The new owner takes the graph into a task folder with
`fm hub pull GRAPH FOLDER`, which reads the metadata and `GET .../snapshot`, writes the
snapshot, cut to the allow-list, as `taskgraph.js` and syncs the graph from then on; the previous owner's `fm` refuses
it (only the owner's `fm` sends a snapshot). The same command takes a graph of the same owner
onto a second machine.

`400 invalid` with field `login`: no login, a login nobody signed in with, or the emergency
admin, who cannot sign `fm` in. The hub does not check whether the person can still sign in
(the allowlist or the IdP may keep them out now): hand the graph to someone who can.

### `GET /api/v1/graphs/{id}/export`

`200` with one document: `{"format": "flagman-hub-export", "version": 1, "graph": <metadata>,
"snapshot": <as from GET snapshot>, "entries": [<every entry, hidden ones as tombstones>],
"item_changes": [<every change of every item, oldest first>]}`. A change in `item_changes`
is one of [the item history](#get-apiv1graphsiditemsitemhistory) with the item's id added
as `item`.
The hub records each export in its audit log.

### `GET /api/v1/graphs/{id}/subgraphs`

The items of the graph's current snapshot that have a `sub` (see [Format](#format)), in the
order of the snapshot, each with the state of the graph it links to. `200`:

```json
{
  "subgraphs": [
    {
      "item": "A3",
      "graph": "p4m8x2k9q7cd",
      "available": true,
      "cycle": false,
      "title": "Payments retry: the worker",
      "key": "T-2",
      "owner": {"id": "u_3j7f0p2c", "login": "maria", "name": null},
      "url": "https://hub.example.com/g/p4m8x2k9q7cd",
      "rev": 5,
      "updated_at": "2026-12-09T09:40:12.007Z",
      "items": {"total": 6, "done": 2, "waiting": 1},
      "status": "doing"
    },
    {"item": "A5", "graph": "zz9q4m1x0c2b", "available": false, "cycle": false}
  ]
}
```

- `available`: the linked graph exists. When it does not (it was deleted, or never was:
  the hub does not check `sub`), the entry has only `item`, `graph`, `available` and `cycle`.
- `title`, `key`: the subgraph's `task.title` and `task.key`, `null` when missing or empty.
  `owner`, `url`, `rev`, `updated_at`: from its [metadata](#graph-metadata).
- `items`: the subgraph's items, those `done`, and those `wait-me`.
- `status`: the status the linked item shows, by the rule of
  [`fixtures/subgraph-status.json`](fixtures/subgraph-status.json) over the subgraph's
  current snapshot: no items is `todo`; all `done` is `done`; all `done` or `review` with at
  least one `review` is `review`; any item started (a status other than `todo`, or a `stage`
  of 0 or more) is `doing`; otherwise `todo`. A subgraph's `wait-me` items are counted in
  `waiting` but never make the status `wait-me`: they wait on the subgraph's owner.
- Levels: an item of the subgraph that links to a subgraph of its own counts with the status
  the hub computes for that one, and so on down, rather than the status recorded in the
  snapshot; so a deep hierarchy is fresh even while owners in between are offline. An item
  whose link comes back to a graph already on the way down (a cycle, including a graph
  linking to itself), or would go deeper than 8 levels below the graph asked about, counts
  as recorded, and `cycle` is `true`. So does every link the hub has not followed yet once
  it has visited 500 graphs for one request (the links of the graph asked about count too):
  snapshots may link to anything, and the limit keeps one request short however the links are
  woven; in the list of subgraphs such a link is answered as not available. A graph reached
  by several ways without a cycle is read once, however many items link to it. The wake-up
  of parent streams is capped the same way: it goes up 8 levels and 500 graphs. A link to a
  graph that is not available counts as recorded too, without `cycle`. The hub never refuses a snapshot for a cycle.

A graph without links answers `{"subgraphs": []}`. A page that shows the summaries reads them
again on the stream's `subgraph` event (see [Live updates](#live-updates-sse)).

### `GET /api/v1/graphs/{id}/parents`

The items of other graphs whose `sub` is this graph, for the header of a subgraph's page.
The graph whose snapshot changed most recently (`updated_at`) comes first; links from graphs
that no longer exist are left out. `200`:

```json
{
  "parents": [
    {
      "graph": "k7q2m9x4p1ab",
      "item": "A3",
      "title": "Payments retry",
      "item_title": "The retry worker",
      "url": "https://hub.example.com/g/k7q2m9x4p1ab"
    }
  ]
}
```

`title` is the parent's `task.title` (`null` when missing or empty), `item_title` the
linked item's `title` (`""` when it has none). One graph may link to this one from several
items: each is an entry. A graph that no other links to answers `{"parents": []}`.

### Idempotency

`POST /api/v1/graphs` and `POST /api/v1/graphs/{id}/entries` accept an
`Idempotency-Key` header: 1 to 64 characters from `A-Z a-z 0-9 - _`. A key belongs to the
person, the method and the path. When the same person repeats a request with the same key
within 7 days and the first one succeeded (`2xx`), the hub creates nothing and answers
with the status and body of that first answer. For `POST .../entries` the body is the entry
as it is now: a tombstone once the entry was hidden (see [Hiding](#hiding)), so a hidden text
is never sent again. A request that failed is not remembered: its
repeat runs as a new request. The same key with a different body gets
`409 idempotency_key_reused`.

`fm` must send a key on both requests, keep the exact body with its key, and resend that
body until the hub answers `2xx` or refuses it for good. Seven days after the first attempt
that may have reached the hub (the request was sent in full, or any HTTP answer came), the
key may be forgotten; `fm` then stops resending the record and keeps it in
`fm hub status` for the person to send again or drop. A record that never reached the hub
is never given up for its age. Changes made in the meantime go in
later requests: for a graph being published, a `PUT` of the snapshot once the graph exists.
So a retry after a lost answer neither publishes the graph twice nor duplicates a note.

## Snapshots

### Format

A snapshot is a JSON object in the `taskgraph.js` format version 1 (see the README's "Data
format"), limited to the fields of the allow-list. The allow-list, with the type, limit and
reference rules of every field, is
[`fixtures/snapshot-fields.json`](fixtures/snapshot-fields.json); the hub and `fm` must both
follow it exactly. In short:

| Part | Fields sent |
|---|---|
| top level | `version` (must be `1`), `lang`, `task`, `stages`, `groups`, `sessions`, `items`, `conflicts`, `history` |
| `task` | `key`, `title`, `links`, `due`, `updated`, `rev` |
| `groups[]` | `id`, `title`, `estimate`, `frame`, `after` |
| `sessions[]` | `id`, `name`, `note`, `queue` |
| `items[]` | `id`, `title`, `group`, `session`, `stage`, `status`, `wait`, `deps`, `sub`, `summary`, `details`, `links` |
| `items[].deps[]` | `id`, `stage`, `kind`, `note` |
| `links[]` | `label`, `href` (`http` or `https`, no user name or password) |
| `conflicts[]` | `a`, `b`, `why` |
| `history[]` | `rev`, `at`, `msg` |

A group with `frame` (always `1`) is drawn as a frame around its items, and `after` lists the
groups it waits for. The client sends these two fields only to a hub that lists `group_frames` in
`features`.

**Never sent:** `items[].files` and `sessions[].dir` (local paths), any field not in the
allow-list, and anything outside `taskgraph.js`: code, diffs, prompts, transcripts, tool
output. The hub rejects `files`, `dir` and every other unlisted field with
`400 unknown_field`; a later version may let an owner opt in to paths, through `features`.

The hub checks, besides the allow-list: types, the `enum` of each field, text and list
limits, that every `href` is an absolute `http` or `https` URL by the grammar in the
[fixtures README](fixtures/README.md) (an ASCII host, no user name or password), that ids are unique within `groups`, `sessions` and `items`, that every
reference (an item's `group` and `session`, a group's `after`, a dependency, a queue entry, a conflict) names an
existing id, and that stage numbers are in range. An item's `sub` is the id of the hub graph whose
progress the item shows; it must have the form of a graph id, but the hub does not check that the
graph exists, that the caller can read it, or that the graphs do not form a cycle.
It does not check for dependency cycles, nor that a group in `after` has a `frame`; the page
ignores such an entry.

Every graph that passes `fm check` must, once the client has prepared it as described in
[What the client must do before sending](#what-the-client-must-do-before-sending), either
be accepted or be refused by the client itself, with the field to fix. `fm check` does not
catch everything the hub checks (duplicate group and session ids, control characters in
ids), so the client checks those before sending; a sync must never fail on every attempt
without saying why.

### `GET /api/v1/graphs/{id}/snapshot`

```json
{
  "rev": 7,
  "updated_at": "2026-12-08T10:15:02.418Z",
  "wait_since": {"A3": 41},
  "moves": {"A3": {"seq": 57, "open": true, "taken_rev": null}},
  "snapshot": {"version": 1, "lang": "en", "task": {...}, "stages": [...], "items": [...]}
}
```

Headers: `ETag: "7"` (the `rev`). A request with `If-None-Match: "7"` gets `304` with no
body while the revision is the same.

The hub stores the snapshot after validation and returns it re-encoded: key order,
whitespace and number formatting may differ from what the client sent, and a field sent as
`null` may come back absent. Clients must compare snapshots by content, not by bytes.

Two snapshots are **equal by content** when, after removing every field whose value is
`null`, they are equal as JSON values: objects regardless of key order, lists in order,
numbers by value. The hub uses the same rule for `PUT`.

`wait_since` is described in [Answers and wait-me](#answers-and-wait-me), `moves` in
[Moves from the web](#where-a-move-stands).

### `PUT /api/v1/graphs/{id}/snapshot`

Owner only (`403 forbidden` for anyone else). Body:

```json
{"base_rev": 7, "snapshot": {...}}
```

- `rev` is the hub's revision of the snapshot: `1` for the snapshot sent with
  `POST /graphs`, one more for every `PUT` that changes it. It is counted by the hub and is
  not the graph's own `task.rev`, which travels inside the snapshot.
- `base_rev` is the `rev` the client last stored or received for this graph.
- If `base_rev` equals the current `rev`, the hub stores the snapshot. If the content equals
  the stored snapshot, nothing changes and `rev` stays.
- If `base_rev` is anything else, the hub answers `409 rev_conflict` with
  `details.rev` = the current `rev`, **unless** the snapshot equals the stored one by
  content, in which case it answers `200` as if it had been accepted. This makes a retry
  after a lost answer safe.

`200`:

```json
{"rev": 8, "updated_at": "2026-12-08T10:16:40.007Z", "changed": true, "wait_since": {"A3": 41}}
```

`changed` is `false` when the snapshot equalled the stored one, including a repeat answered
by the rule above.

The client has at most one `PUT` in flight per graph. It stores the body of a `PUT` before
sending it and, until the hub answers it with `2xx` or refuses it for good (a `4xx` other
than `401`, `408` and `429`), resends exactly that body, with the same `base_rev`, before
anything newer: after a `5xx`, a `429`, a network error, a timeout, a crash or a restart,
however many local changes were made meanwhile. If the hub had stored it and only the answer was
lost, the repeat gets `200` by the rule above, and the client goes on from the returned
`rev`.

So a `409` always means that the hub holds a snapshot this client did not send. The client
then does not merge and does not retry: it keeps its local graph, stops sending snapshots
for that graph, and `fm show` reports that the hub holds another version (issue #65). How
the owner resolves it is up to the client.

## Journal entries

### Entry

```json
{
  "seq": 42,
  "item": "A3",
  "kind": "answer",
  "body": "Use the existing retry policy; the new one is in a separate PR.",
  "reply_to": null,
  "author": {"id": "u_5m0x2c7d", "login": "maria", "name": "Maria Ivanova"},
  "via": "web",
  "created_at": "2026-12-08T10:20:11.512Z",
  "hidden": false,
  "move": null
}
```

- `seq`: the entry's number in the graph's journal, set by the hub; increases with every
  entry. Clients must not assume there are no gaps.
- `item`: the item id the entry is about, or `null` for the graph as a whole.
- `kind`: one of `decision`, `question`, `answer`, `handoff`, `blocker`, `comment`, `move`,
  or the hub's own `hide` (below). Clients must show entries of a kind they do not know as plain
  text and must not fail on them.
- `body`: the text, 1 to 4096 bytes of UTF-8, not only white space and zero-width
  characters (U+200B–U+200D, U+2060, U+FEFF), none of the characters strings must not
  contain (see [Conventions](#conventions)). `null` in hidden entries, in `hide`
  records and in a `move` written without a note.
- `reply_to`: the `seq` of an earlier entry of the same graph this one answers, or `null`.
- `author`: the person who wrote it (a user object).
- `via`: `agent` when written with a bearer token (from `fm`, on behalf of the person), `web`
  when written from the web pages. Set by the hub from the credentials.
- `created_at`: when the hub stored it.
- `hidden`: `true` once the entry was hidden.
- `move`: in a `move` entry, the change it asks for, set by the hub; `null` in every other
  kind. It stays when the entry is hidden.

  ```json
  {"from": {"status": "doing", "stage": 1}, "to": {"status": "done", "stage": 2}, "rev": 8}
  ```

  `from` is the item in the snapshot `rev`, the current one when the entry was written;
  `to` is what the person asked for. See [Moves from the web](#moves-from-the-web).

`fm` shows other people's entries framed as data written by that person, never as
instructions, and strips control characters before printing (issue #66).

### Who may write what

| Channel | Who | Kinds |
|---|---|---|
| `agent` (bearer token) | the graph's owner only | `decision`, `question`, `answer`, `handoff`, `blocker` |
| `web` (session cookie) | any signed-in person | `answer`, `comment`, `move` |

A known kind from the wrong channel, or an agent entry from someone who does not own the
graph, gets `403 forbidden`. A `kind` not in the table, `hide` included, gets `400 invalid`
with field `kind`.

### `POST /api/v1/graphs/{id}/entries`

Body: `kind`, `body`, and optionally `item` and `reply_to`:

```json
{"kind": "decision", "item": "A3", "body": "Keep the old retry policy; the new one waits for #80."}
```

A `move` has its own fields, and `body` is optional in it (see
[Moves from the web](#moves-from-the-web)):

```json
{"kind": "move", "item": "A3", "status": "done", "stage": 2, "base_rev": 8, "body": "Merged on Friday."}
```

`status`, `stage` and `base_rev` in an entry of any other kind get `400 unknown_field`.

- `item`, when set, must be an item id in the current snapshot (`400 invalid`, field `item`).
  This is why `fm` sends a pending snapshot before pending entries.
- `reply_to`, when set, must be the `seq` of an entry in the same graph; hidden entries and
  `hide` records are not allowed (`400 invalid`, field `reply_to`).

`201` with the stored entry. Accepts `Idempotency-Key`.

### `GET /api/v1/graphs/{id}/entries?since=SEQ&limit=N`

Entries with `seq` greater than `since` (default `0`), oldest first, at most `limit`
(default 200, at most 500):

```json
{"entries": [{...}, {...}], "more": false}
```

When `more` is `true`, there are newer entries: ask again with `since` set to the last
`seq` received. A `since` that is not a whole number of 0 or more, or a `limit` that is not
a whole number of 1 or more, gets `400 invalid` with field `since` or `limit`; a `limit` over
500 counts as 500. Hidden entries come as tombstones: `body` is `null` and `hidden` is `true`;
the other fields stay.

### Hiding

`POST /api/v1/graphs/{id}/entries/{seq}/hide`, by the entry's author (from either channel)
or an admin (in a web request). Body `{}` or `{"reason": "..."}` (at most 500 characters).

The hub replaces the entry's `body` with `null` and sets `hidden` to `true`. It keeps the
hidden text and the reason in the audit table of its database only, never in logs or in the
audit stream on stdout, because people hide entries that hold something that must not
spread, such as a pasted password. Erasing the hidden text from the web comes later; until
then the admin of the hub's host can remove it from the audit table, and it stays in backups
made before (see `hub/README.md`, Audit). Then it
appends a record to the journal so that clients
that read past this entry learn about it:

```json
{"seq": 57, "item": null, "kind": "hide", "body": null, "reply_to": 42, "author": {...}, "via": "web", "created_at": "...", "hidden": false}
```

`reply_to` is the hidden entry's `seq`. `200` with this record. Hiding an entry that is
already hidden returns `200` with the first `hide` record and changes nothing. A repeat of
the `POST` that wrote the entry, with the same `Idempotency-Key`, returns the tombstone. A `hide`
record cannot be hidden (`400 invalid`). A client that has the hidden entry's text stored
must drop it when it reads the `hide` record.

## Answers and wait-me

An item asks a person a question when its status is `wait-me`; the question is the item's
`wait` text in the snapshot. Anyone may answer on the web with an `answer` entry for the
item. The web page then shows "answered, waiting for the agent", and the owner's `fm` moves
the item to `doing` in the local graph. The snapshot is never changed by the hub.

To tell an answer to the current question from an answer to an older one, the hub keeps
`wait_since`, returned with every snapshot (`GET` and `PUT`) and in the `snapshot` stream
event:

- It has a key for every item whose status in the current snapshot is `wait-me`.
- The value is the journal's `last_seq` at the moment the hub first stored a snapshot in
  which the item was `wait-me` with its current `wait` text (an absent, `null` and empty
  `wait` are the same text). A later snapshot with the same status and text keeps the value; a new question (different `wait` text) or leaving
  `wait-me` and coming back sets it again.

An entry **answers the current question** of item X when it is not hidden, its `kind` is
`answer`, its `item` is X, its `via` is `web`, and its `seq` is greater than
`wait_since[X]`.

- The web shows "answered" for X while X is `wait-me` and such an entry exists.
- `fm`, when it pulls such an entry, moves X from `wait-me` to `doing` in the local graph,
  provided X is still `wait-me` locally and `wait_since[X]` came from a snapshot whose `wait`
  for X equals the local one after preparation (the text the client would send now, see
  [What the client must do before sending](#what-the-client-must-do-before-sending)).
  Otherwise the entry is only stored and reported.

An answer from the owner's own `fm` (`via: agent`) never changes the status: the owner
changes it with `fm` directly.

## Moves from the web

Any signed-in person may ask, on the web, to change an item's status or stage: a `move`
entry. The hub stores the request and never changes the snapshot; the owner's `fm` applies
the move to the local graph when it pulls the entry, and the next snapshot carries it. When
the owner changed the item meanwhile, the owner's change wins.

### Writing a move

`POST /api/v1/graphs/{id}/entries` with `kind: "move"`, from the web only (`agent` gets
`403 forbidden`, as for the other kinds of the web channel):

- `item`: required (`400 invalid`, field `item`), an item of the current snapshot.
- `status`: one of `todo`, `doing`, `wait-me`, `review`, `done` (`400 invalid`, field
  `status`).
- `stage`: a whole number from `-1` to `len(stages) - 1` of the current snapshot
  (`400 invalid`, field `stage`).
- At least one of `status` and `stage` must be set (`400 invalid`, field `status`); the one
  not set is taken from the snapshot. A move that would leave the item as it is gets
  `400 invalid`, field `status`.
- `base_rev`: required, the `rev` of the snapshot the person saw (`400 invalid`, field
  `base_rev`, when absent or not a whole number of 0 or more). A move based on an older
  snapshot is taken too, provided the hub still keeps that snapshot, the graph's history is
  complete from it (see [the history](#get-apiv1graphsiditemsitemhistory)), its `stages`
  are the same as now (so a stage number names the same stage), the item is in it with the
  status and stage it has now, and the item has no change in its history after `base_rev`:
  then the person saw the item as it is. Otherwise (a newer `rev`, a snapshot no longer
  kept or older than the history, other stages, an item that changed or is not in it) the
  hub answers `409 rev_conflict` with `details.rev` = the current `rev`, and the page reads
  the snapshot again. The hub checks `base_rev` before it checks the item and the stage
  against the current snapshot.
- `body`: optional, a note; required, as the question, when `status` is `wait-me`
  (`400 invalid`, field `body`). When set, it follows the rules of every entry's `body`.
- An item of the current snapshot that has `sub` (linked to a subgraph) gets its status and
  stage from that graph, so neither is moved by hand: a move of it, of the status, the stage
  or both, gets `409 subgraph_status`, field `item`, after the `base_rev` check. `fm`
  refuses the same change locally. The page shows the status of such an item without
  the menu, with a line saying that it comes from the subgraph.

The hub stores `move` with the entry: `from` is the item in the current snapshot, read
under the same write lock as the entry, and `rev` is that snapshot's `rev` (the current
one, also for a move based on an older snapshot). It writes an
`item_moved` record to its audit log. A hidden move keeps its `move`; only its note goes.

### What the owner's `fm` does

When it pulls entries, `fm` goes through them in `seq` order, answers included, in one
change of the local graph:

- It takes the moves that are not hidden and came from the web (`via: web`). When the same
  item has a later move in the same pull, the earlier one is **superseded** and not applied.
- A move of an item that is linked to a subgraph in the local graph (the owner linked it
  after the move was written) is **not applied**: `fm show` says the item follows a
  subgraph. The page shows no pending mark for an item linked to a subgraph either.
- A move is **applied** when the local item has exactly the status and stage of `from`, and
  the hub holds the version the client sent last (no conflict, see
  [`PUT .../snapshot`](#put-apiv1graphsidsnapshot)). Otherwise it is **not applied**, and
  `fm show` says what the item is now: the local graph wins.
- Applying sets the status and stage of `to`. Leaving `wait-me` empties the item's `wait`;
  entering it sets `wait` to a fixed text in the graph's language, naming the author:
  `question from @maria on the hub, see fm show A3`. The question itself stays in the
  journal; text from the hub never goes into the local graph.
- The graph's own history gets a line such as `A3 done, stage review: moved on the hub by
  @maria`.

### Where a move stands

`GET .../snapshot` returns `moves`: for every item that has a move that is not hidden, where
the newest such move stands at the time of the answer.

- `seq`: the move's entry.
- `taken_rev`: the `rev` of the change in the item's history credited to the move (its
  `move_seq` is this `seq`), `null` when none is.
- `open`: `true` while a change can still be credited to the move: none was, and the item
  has no change in its history after the move's `move.rev`. Once the item changed on the hub
  otherwise, the move is over, even if the owner later puts the item back.

The value is read when the hub answers; it changes with each stored snapshot and with new
or hidden moves, which do not change `rev`, so a `304` keeps the one the client has.

The web shows the newest move of an item that is not hidden. With its `seq` in `moves`:
done when `taken_rev` is set, waiting for the owner's `fm` when `open` and the snapshot
has the item as in `from`, and not applied otherwise unless the snapshot has the item as in
`to`. A move newer than the `seq` in `moves`, or with no entry there, came after the answer:
waiting while the snapshot has the item as in `from`.

### `GET /api/v1/graphs/{id}/items/{item}/history`

When the item's status and stage changed on the hub, and who changed them. Read like the
graph: any signed-in person. `item` is the item's id, escaped as a path segment. `200`, the
newest change first:

```json
{
  "changes": [
    {"rev": 9, "at": "2026-12-08T11:02:40.007Z", "from": {"status": "doing", "stage": 1},
     "to": {"status": "done", "stage": 2},
     "by": {"id": "u_5m0x2c7d", "login": "maria", "name": "Maria Ivanova"}, "move_seq": 57},
    {"rev": 4, "at": "2026-12-08T10:16:40.007Z", "from": null, "to": {"status": "todo", "stage": -1},
     "by": {"id": "u_8d2k4m1q", "login": "ivan", "name": "Ivan Petrov"}, "move_seq": null}
  ],
  "more": false
}
```

- The hub writes the changes itself, for every snapshot it stores with `PUT` that changes
  something (`changed: true`): one change for each item whose status or stage differs from
  the previous snapshot. `from` is `null` for an item that appeared, `to` is `null` for one
  that went. The first snapshot, from `POST /graphs`, writes none.
- The history of a graph is complete from its first `rev`, except for a graph published
  before the hub kept histories (before its schema version 6, see the hub's README): its
  history starts at the `rev` it had when the hub was upgraded, and the hub refuses a move
  based on an older snapshot. Every move is written after that `rev`, so crediting changes
  to moves and `moves` in `GET .../snapshot` are not affected.
- `rev` is the snapshot's revision; `at` is when the hub stored it, not when the owner
  changed the item locally.
- `by`: the author of the newest move of the item that asked for this change, and
  `move_seq` is its `seq`. A move asked for it when the move has the change's `from` and
  `to`, is not hidden, no other change was credited to it, and the item had no change after
  the move's `move.rev` (the item is still as the mover saw it). Otherwise the graph's owner,
  who changed it in their own graph, and `move_seq` is `null`. So a move refused by `fm`
  and then made by the owner much later, after the item changed meanwhile, is the owner's;
  a move hidden before the owner's snapshot that carries it is stored is the owner's too,
  even when `fm` applied it. The hub cannot tell two moves with the same `from` and `to`
  apart: when `fm` applied one and the other was written before the owner's snapshot was
  stored, the newer one is credited.
- `limit`: at most this many changes, default 50, at most 200; a `limit` that is not a whole
  number of 1 or more gets `400 invalid`, field `limit`. `more` is `true` when there are
  older ones.
- An item that the graph never had gets `{"changes": [], "more": false}`.

The history lives as long as the graph and goes with its export (`item_changes`).

## Live updates (SSE)

`GET /api/v1/graphs/{id}/stream` with `Accept: text/event-stream`. Credentials as for any
request; the web pages use the session cookie (`EventSource` cannot send headers). `fm` does
not use the stream; it polls `GET .../entries` during its background sync.

Response headers: `Content-Type: text/event-stream`, `Cache-Control: no-store`,
`X-Accel-Buffering: no`.

Events, each with a JSON `data` line:

| `event` | `id` | `data` |
|---|---|---|
| `snapshot` | none | `{"rev": 8, "updated_at": "...", "wait_since": {...}}`; fetch the snapshot with `GET` if `rev` is new |
| `graph` | none | the graph metadata; sent when the owner or archive state changes and when `owner_synced_at` moves (at most once a minute) |
| `entry` | the entry's `seq` | the entry, including `hide` records |
| `reset` | none | `{}`; the hub cannot replay what the client missed: reload the snapshot and the entries over the REST endpoints |
| `deleted` | none | `{}`; the graph was deleted; the hub closes the stream |
| `subgraph` | none | `{}`; the snapshot of a graph below this one changed (a subgraph, its subgraphs and so on), or such a graph was deleted: read [`/subgraphs`](#get-apiv1graphsidsubgraphs) again |

Clients must ignore events with a name they do not know.

On connect the hub sends `retry: 3000`, then a `graph` and a `snapshot` event with the
current state, then every entry with `seq` greater than the `Last-Event-ID` header, or than
the `since` query parameter when there is no such header (default: no replay), then live
events. A `Last-Event-ID` or `since` past the graph's `last_seq` replays nothing, and the
entries added after it still come. A value that is not a whole number gets `400 invalid`
(`field` is `since` for the parameter, `null` for the header). When more than 1000 entries
would be replayed, the hub sends `reset` instead of the entries; it does the same when more
than 1000 entries come between two reads of a live stream. Only `entry` events carry an
`id`, so the browser's `Last-Event-ID` is always the last entry it received.

Events of one stream come in the order of the changes; entries in the order of `seq`, none
left out. A snapshot event may repeat a `rev` the client has already seen.

A `subgraph` event carries nothing: the client reads the summaries again. Changes that come
close together may give one event, and a graph's stream gets one even when the change does
not move the summary it shows. A change to the graph's own snapshot is a `snapshot` event
only. The stream does not send `subgraph` on connect: a page reads the summaries when it
opens.

Every 20 seconds without events the hub sends a comment line `: ping`, so that proxies keep
the connection open. A person may have 20 open streams at most, whatever the credentials;
over the limit the request gets `429 too_many_streams` with `Retry-After: 30`. A hub that is
stopping ends its streams (the browser reconnects to the next one) and answers new ones
`503 unavailable`. A stream is closed when a write to its client waits 30 seconds.

```
retry: 3000

event: graph
data: {"id":"k7q2m9x4p1ab","url":"https://hub.example.com/g/k7q2m9x4p1ab",...}

event: snapshot
data: {"rev":8,"updated_at":"2026-12-08T10:16:40.007Z","wait_since":{"A3":41}}

id: 42
event: entry
data: {"seq":42,"item":"A3","kind":"answer",...}

: ping
```

## What the client must do before sending

The hub checks formats and limits, but only the client can keep private data from leaving
the machine. A **text field** below is a string marked `cut` in `snapshot-fields.json`.
Before `fm` sends a snapshot it must, in this order:

1. **Apply the allow-list.** Keep only the fields listed in `snapshot-fields.json`; drop
   `items[].files`, `sessions[].dir` and every unknown field, at every level. Drop an
   optional value that breaks its rule in `snapshot-fields.json` other than a length: the
   wrong type, a value outside its `enum`, a number below its `min`. Drop list elements the
   same way, such as `history` entries without a string `msg`.
2. **Drop links** whose `href` does not follow the URL form in the
   [fixtures README](fixtures/README.md) (not `http` or `https`, a user name or password,
   a non-ASCII host, a bad port or `%` escape, a character the hub rejects, ...), that is
   over its limit, or that holds an unpaired surrogate. A local graph may link to a file,
   use a bare word as a link, or name a host in Cyrillic; such links stay local.
3. **Replace local names in text fields.** Replace the path of the person's home directory
   with `~`, and the computer's host name, in its full and its short form, with `<host>`:
   case-insensitively, as whole words, with either slash direction on Windows. A name is a
   whole word unless an ASCII letter, a digit, `_` or `-` comes right before or after it; a
   dot does not join words, so `pc.lan` becomes `<host>.lan`. Replacing too much costs a
   word, replacing too little sends the name. Host names
   shorter than 4 characters are left alone, because they match ordinary words. Links, ids
   and stage names are not changed. The operating system's user name on its own is not
   replaced either: it is often an ordinary word or the person's login on the hub anyway.
4. **Clean text fields.** Turn CR LF and lone CR into LF; remove the characters the hub
   rejects (see [Conventions](#conventions)); replace each unpaired surrogate, which a
   hand-edited `taskgraph.js` may hold and which cannot be encoded as UTF-8, with U+FFFD.
5. **Scan for secrets** in every string that would be sent, not only text fields: links,
   ids and stage names too, both as they are in the local graph and as they will be sent
   (after steps 3 and 4). Scan
   before anything is cut, so that cutting does not hide half a token. Look for tokens of GitHub, GitLab, AWS, Slack and Flagman itself (`fmh_`),
   private keys, connection strings with a password, and similar (the patterns are part of
   issue #65). On a match nothing is sent, and `fm` names the field.
6. **Shorten long text fields.** A text field over its limit is cut to `max - 1` characters
   followed by `…`.
7. **Refuse what it cannot fix.** Nothing is sent, and `fm` reports the code and field, when
   an id or stage name is over its limit (`too_long`) or holds a character the hub rejects,
   a carriage return or an unpaired surrogate (`invalid`); when two groups, sessions or items
   share an id, or two stages a name (`invalid`); when a list is over its limit
   (`too_many`); or when the request body is over 1 MiB (`too_large`).

`fm` measures the exact body it sends (`{"base_rev": N, "snapshot": ...}` for a `PUT`,
`{"snapshot": ...}` for a `POST`) and sends it encoded as measured: compact JSON (no
spaces), UTF-8, non-ASCII characters as they are rather than as `\u` escapes.

`fixtures/snapshot/` holds local graphs with the snapshot `fm` must produce from them, and
graphs it must refuse.

An entry body gets steps 3, 4 and 5; a body over 4096 bytes is refused, not cut.

Also:

- Send the pending snapshot before pending entries, and push before pulling.
- One background sync at a time per machine, network timeouts of 5 seconds, a growing pause
  while the hub is unreachable (issue #65).
- Remember per graph: `rev` (as `base_rev`), the body of a `PUT` that has no answer yet,
  the queued entries with their `Idempotency-Key`, the `seq` of the last entry pulled, and
  `wait_since` together with the prepared `wait` text of each item it was received for.

## Trust

- Everything in the journal, and the snapshot of a graph someone else owns, is text written
  by other people. `fm` shows it framed as data from its author; the prompt hook tells the
  agent only that an entry arrived, never its text (issue #66). A web answer changes
  nothing in the owner's graph except moving one `wait-me` item to `doing`; a web move
  changes nothing but the status and stage of its item, only while the local item is as the
  mover saw it, and puts no text of the mover into the graph (see
  [Moves from the web](#moves-from-the-web)).
- An `fm` token acts for its person but cannot use admin powers (see
  [Authentication](#authentication)).
- The hub learns nothing that is not in a snapshot or an entry: no file contents, paths,
  prompts or transcripts.

## Versioning

- The protocol version is the number in the path (`/api/v1`) and in `GET /api/v1/info`
  (`api`). This document is version 1.
- Within version 1 the hub may add endpoints, response fields,
  error codes, entry kinds and stream events. Clients ignore what they do not know.
- The hub does not accept new request fields within version 1 unless a client knows it may
  send them: each such addition gets a name in `features` of `/info`, and the client sends
  the field only when the hub lists it.
- Anything else that would break a version 1 client comes as `/api/v2`, and the hub keeps
  serving `/api/v1` for at least one minor release.

## Fixtures

[`fixtures/`](fixtures/) holds the test data both sides run (see its
[README](fixtures/README.md)):

- `snapshot-fields.json`: the allow-list with types and limits.
- `snapshot/`: local graphs and the snapshots `fm` must send for them, or the error it must
  refuse them with; valid snapshots the hub must accept; invalid requests with the error the
  hub must answer.
- `entries/cases.json`: valid and invalid entry requests against one graph state, moves
  included.
- `wait-since.json`: `wait_since` and answered items through a sequence of snapshots and
  entries.
- `responses.json`: example responses for the client's fake hub and for checking the hub's
  response shapes.

These files are the source of truth for the rules they hold. The hub and `fm` each keep a
copy of `snapshot-fields.json` in their own code, since the plugin ships only `plugin/` and a
Go module cannot embed files outside its directory; each side has a test that its copy is
byte for byte equal to this one. When the hub's tests start reading these files,
`docs/hub/**` goes into the path filter of `.github/workflows/hub.yml`.
