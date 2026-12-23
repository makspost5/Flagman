# flagman-hub

The Flagman team hub (from 2.0.0): a server your team runs inside its own
network so that everyone can open a task graph by link and see its progress. One static Go
binary holds the API, the web pages and the SQLite database.

This directory is a work in progress. Today the hub starts, creates its database, answers
health checks, signs people in, keeps graphs with their snapshots and journals, serves
metrics, makes backups and restores them; the rest of the API and the pages come in the
issues under #54. The API they will follow is [the hub protocol](../docs/hub/protocol.md). To
run it for a team, install it with [Docker Compose](../docs/hub/install.md),
[systemd](../docs/hub/install-systemd.md) or [Kubernetes](../docs/hub/install-kubernetes.md),
then see [Operating the hub](../docs/hub/operations.md).

## Catalog storage

At startup the hub fills missing catalog rows from current snapshots and journal counts.
This happens once for existing graphs after upgrading. The operation resumes after an
interruption. Later snapshot writes update the summary in the same transaction. New
journal entries update the note count. The catalog reads these rows without loading
snapshots or journal text. The tab validates its last cached first page before reuse.

The active catalog and Archive use separate ranges of the same indexes. The hub
compresses archived revisions individually with gzip when it saves space. Restoring
a graph leaves those revisions compressed. SQLite can reuse the freed pages even if
the database file stays the same size.

## Run

Binary (Go 1.26 or newer; it fetches the Go release `go.mod` names, 1.27.5, which the releases are built with. Without network access, `GOTOOLCHAIN=local` builds with the Go you have):

```
cd hub
go build -o flagman-hub ./cmd/flagman-hub
FLAGMAN_HUB_DATA_DIR=./data ./flagman-hub
```

Container:

```
docker build -t flagman-hub hub
docker run --read-only -p 8080:8080 -v flagman-hub-data:/data flagman-hub
```

The image is distroless, runs as user 65532 and writes only to the `/data` volume. A bind
mount must be writable by that user (`chown 65532:65532 <dir>`). The image sets no settings
in its environment, so a mounted config file is not overridden. The data directory is found
relative to the working directory `/`: if you change the working directory (`docker run -w`,
`workingDir` in Kubernetes), set `FLAGMAN_HUB_DATA_DIR=/data` as well.

Run one hub per database. Two hubs starting on the same volume (a rolling update) both come
up, but SQLite allows one writer at a time, so the hub does not scale by adding replicas.

## Commands

| Command | What it does |
|---|---|
| `flagman-hub` or `flagman-hub serve` | Run the hub. Stops cleanly on SIGTERM or Ctrl+C; a second signal stops it at once. |
| `flagman-hub healthcheck` | Ask the hub on this machine for `/healthz`; exit 0 if it answers. The image uses it as its `HEALTHCHECK`, since it has no shell or curl. |
| `flagman-hub backup [FILE \| DIR \| -]` | Copy the database while the hub runs, check the copy and print where it is: to `FILE`, into the directory `DIR` as `hub-<UTC time>.db`, to stdout with `-`, or without an argument into `backups/` in the data directory. Never overwrites a file. See [Backup](../docs/hub/operations.md#backup). |
| `flagman-hub restore FILE` | With the hub stopped, check the backup `FILE` and put it in place of the database; the replaced database is kept as `hub.db.before-restore-<UTC time>`. See [Restore](../docs/hub/operations.md#restore). |
| `flagman-hub version` | Print the version. |

## Configuration

Settings are environment variables. The same names can go in a file of `KEY=VALUE` lines
whose path is in `FLAGMAN_HUB_CONFIG`; environment variables win over the file. Blank lines
and lines starting with `#` are skipped; there are no comments after a value (a `#` there is
part of the value). An unknown name in the file is an error.

To read a setting from a file (Docker or Kubernetes secrets), set `NAME_FILE` to the file's
path instead of `NAME`. Setting both is an error.

| Setting | Default | Meaning |
|---|---|---|
| `FLAGMAN_HUB_ADDR` | `:8080` | Address to listen on. |
| `FLAGMAN_HUB_METRICS_ADDR` | empty | A second address that serves only `/metrics`, such as `:9090`. Then the main address answers `404` for `/metrics`. Empty: `/metrics` is on the main address. |
| `FLAGMAN_HUB_DATA_DIR` | `data`, relative to the working directory (`/data` in the image) | Directory with the database `hub.db`. The only place the hub writes to. |
| `FLAGMAN_HUB_BASE_URL` | empty | Public URL of the hub, such as `https://flagman.example.com`. Required for web sign-in: the hub builds the sign-in redirect from it and checks the `Origin` of web requests against it (or `Sec-Fetch-Site` when the browser sends no real `Origin`). |
| `FLAGMAN_HUB_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `FLAGMAN_HUB_TLS_CERT_FILE`, `FLAGMAN_HUB_TLS_KEY_FILE` | empty | Serve HTTPS with this certificate. Leave empty when TLS ends at a reverse proxy. |
| `FLAGMAN_HUB_OIDC_ISSUER` | empty | Issuer URL of the identity provider, exactly as it names itself (Keycloak: `https://sso.example.com/realms/<realm>`). Turns on sign-in through SSO. |
| `FLAGMAN_HUB_OIDC_CLIENT_ID` | empty | Client id registered for the hub. |
| `FLAGMAN_HUB_OIDC_CLIENT_SECRET` | empty | Client secret; leave empty for a public client. Prefer `FLAGMAN_HUB_OIDC_CLIENT_SECRET_FILE`. |
| `FLAGMAN_HUB_OIDC_SCOPES` | `openid profile email` | Scopes to ask for; `openid` is always added. |
| `FLAGMAN_HUB_OIDC_GROUPS_CLAIM` | `groups` | ID token claim with the person's groups, for `FLAGMAN_HUB_ADMIN_GROUPS`. |
| `FLAGMAN_HUB_TRUSTED_PROXIES` | empty | Addresses or CIDR ranges of the sign-in proxy (`oauth2-proxy`), comma-separated. Turns on the trusted header mode. Never list a plain reverse proxy here: the hub would take people from its headers. |
| `FLAGMAN_HUB_REVERSE_PROXIES` | empty | Addresses or CIDR ranges of other reverse proxies in front of the hub (nginx, Traefik), comma-separated. The hub takes the client's address from the `X-Forwarded-For` they append, for limits, `/device` and the audit; it never takes people from their headers. List only the proxies' own addresses, and each must append the address it got the request from (nginx `$proxy_add_x_forwarded_for`); otherwise clients can make up their address. |
| `FLAGMAN_HUB_ADMINS` | empty | IdP user names or e-mails, comma-separated, that get the `admin` role. An entry with an `@` matches only an e-mail the IdP verified, never a user name. |
| `FLAGMAN_HUB_ADMIN_GROUPS` | empty | Groups, comma-separated, whose members get the `admin` role. |
| `FLAGMAN_HUB_ALLOWED_EMAILS` | empty | E-mails in ASCII, comma-separated (or one per line in a `_FILE`), of the people who may sign in. With this or the next setting set, nobody else gets in: [Sign-in](#sign-in), "Who may sign in". |
| `FLAGMAN_HUB_ALLOWED_DOMAINS` | empty | E-mail domains, comma-separated, such as `example.com`, whose people may sign in. Matches the part after `@` exactly: `example.com` does not let in `dev.example.com`. When the hub signs in with Google itself, matches the account's Workspace domain instead (the `hd` claim); behind `oauth2-proxy` it matches the domain of `X-Forwarded-Email`. |
| `FLAGMAN_HUB_LOCAL` | empty | `1`: the local mode, a hub for one person on their own machine; see [Local mode](#local-mode). Needs `FLAGMAN_HUB_ADDR` to be `127.0.0.1:PORT` or `[::1]:PORT`, and refuses every other sign-in, proxy and TLS setting. |
| `FLAGMAN_HUB_EMERGENCY_PASSWORD` | empty | Password of the emergency admin, at least 16 characters. Empty: the emergency admin is off. Prefer `FLAGMAN_HUB_EMERGENCY_PASSWORD_FILE`. |

## Local mode

`FLAGMAN_HUB_LOCAL=1` runs the hub for one person on their own machine, without an identity
provider. `fm hub install --local` sets it up and starts it ([Local hub](../docs/hub/local.md));
this section is what the hub does.

- It starts only when `FLAGMAN_HUB_ADDR` is a literal loopback address (`127.0.0.1:PORT` or
  `[::1]:PORT`), and only without OIDC, proxies, the emergency admin, an allowlist, admins
  by name or group, TLS or metrics on another machine's reach. The base URL is
  `http://ADDR`; any other value is an error.
- It answers `421` to every request whose `Host` is not that address, before anything else, so
  a web page that makes its own name resolve to 127.0.0.1 gets nothing.
- At its first start it makes the owner (login: the person's user name on the machine, role
  `admin`) and the key file `local-owner.key` in the data directory, mode `0600`. On Windows,
  where the mode means nothing, the hub replaces the access list of the data directory (at
  every start, in any mode) and of the key with its own: the hub's user, SYSTEM and
  Administrators, nothing inherited from the folders above (a backup account outside
  Administrators reads it through the Backup Operators privilege). The key stays
  across restarts. Removing the file and starting the hub makes a new key and ends every
  sign-in made with the old one.
- `fm` reads the key and signs in with it (`/api/v1/local/token`), gets a one-time link that
  signs the browser in (`fm hub open`), and stops the hub (`fm hub stop`); see
  [protocol](../docs/hub/protocol.md#local-owner).
- **Sign in** on its pages (`POST /auth/local`, only from the hub's own pages, five times a minute
  and 20 times an hour) opens a one-time link in the default browser of the user the hub runs as.
  The answer does not contain the link, and the opened page asks before it signs that browser in, so
  a press by someone else on the machine signs in nobody. In the audit such a sign-in has the
  method `local_button`, one by `fm hub open` has `local`.
- A browser stays signed in for 90 days after its last use, not 12 hours: there is no SSO to sign
  in again with, and the one person's role does not change.

The key protects the hub from other users of the machine and from web pages, not from programs
that run as the same user: they can read the key, as they can read the person's files.

## Endpoints

| Path | Meaning |
|---|---|
| `/healthz` | Liveness: the process serves HTTP. Does not touch the database. |
| `/readyz` | Readiness: the database answers. `503` otherwise. |
| `/version` | The hub version. |
| `/metrics` | Prometheus metrics, no sign-in. Keep it inside your network, or serve it on its own address (`FLAGMAN_HUB_METRICS_ADDR`): [Metrics](../docs/hub/operations.md#metrics). |
| `/signin` | The sign-in page; shows who is signed in and with which role. |
| `/auth/oidc`, `/auth/callback` | Start and finish the sign-in through SSO. |
| `/auth/emergency` | Sign in as the emergency admin (`POST`). |
| `/auth/signout` | End the browser's session (`POST`). |
| `/device` | The person confirms a sign-in of `fm` (device flow). |
| `/tokens` | The person's sign-ins of `fm`, to revoke; admins also revoke everyone's. |
| `/` | The main page. Switch between Overview and Table, search by key, title or owner, filter by ownership or pending answers and open notes directly. |
| `/g/{id}` | The graph and list update live. Open an item to answer a question, change its status or see its history. The status menu sets completed stages automatically. An item linked to another graph shows that graph's progress and a link to it instead of the status menu, and the graph lists the graphs it is a subgraph of. Use the Notes button beside the zoom controls to read or write notes on the graph or an item. Someone not signed in goes to `/signin` first and comes back. |
| `/api/v1/info` | Hub and protocol version, limits. No credentials. |
| `/api/v1/device/code`, `/api/v1/token`, `/api/v1/token/revoke` | Sign-in of `fm` (`POST`), see [protocol](../docs/hub/protocol.md#authentication). |
| `/api/v1/local/token`, `/api/v1/local/signin-link`, `/api/v1/local/shutdown`, `/auth/local` | Only in the [local mode](#local-mode): `fm` signs in with the owner's key, gets a one-time sign-in link for the browser, and stops the hub; the **Sign in** button opens such a link in the default browser (`POST /auth/local`), see [protocol](../docs/hub/protocol.md#local-owner). `404` on other hubs. |
| `/api/v1/me` | The signed-in person: id, login, name and role. |
| `/api/v1/graphs`, `/api/v1/graphs/{id}`, `/api/v1/graphs/{id}/snapshot` | List the graphs, publish a graph, its metadata and delete, read and replace its snapshot, see [protocol](../docs/hub/protocol.md#snapshots). The hub keeps the last 200 snapshots of each graph. Links to graphs are built from `FLAGMAN_HUB_BASE_URL`; set it behind a proxy, or they use the address and scheme the request came with. |
| `/api/v1/graphs/{id}/archive` | Owners and web admins can [archive or restore](../docs/hub/protocol.md#put-apiv1graphsidarchive) a graph for the whole team. |
| `/api/v1/graphs/{id}/entries`, `/api/v1/graphs/{id}/entries/{seq}/hide` | The graph's journal: read and add entries, hide one, see [protocol](../docs/hub/protocol.md#journal-entries). |
| `/api/v1/graphs/{id}/items/{item}/history` | When the item's status and stage changed and who changed them, see [protocol](../docs/hub/protocol.md#moves-from-the-web). |
| `/api/v1/graphs/{id}/export` | The graph, its snapshot, its whole journal and the history of its items in one JSON document. Each export is in the [audit](#audit). |
| `/api/v1/graphs/{id}/subgraphs`, `/api/v1/graphs/{id}/parents` | Subgraphs: the graph's items linked to other graphs with their progress and status, and the items of other graphs that link to this one, see [protocol](../docs/hub/protocol.md#get-apiv1graphsidsubgraphs). The status follows subgraphs of subgraphs up to 8 levels down; a cycle is shown, never refused. |
| `/api/v1/graphs/{id}/stream` | Live updates of the graph for open pages (server-sent events), see [protocol](../docs/hub/protocol.md#live-updates-sse); a change in a subgraph sends the `subgraph` event. At most 20 open streams per person. |

**User settings.** Select your initial in the upper right to change the interface language
and theme, manage fm sign-ins or connect a device. Language and theme are saved per account
in the current browser. The hub uses the browser language and system theme until you choose.
On the home page and in Archive, switch between your graphs and all graphs or search by
title, key or owner. Clear **Show completed** to hide finished graphs in both sections.
The browser remembers this setting per account.

**The live stream behind a proxy.** A stream is a response that stays open; the hub sends a
`: ping` every 20 seconds and `X-Accel-Buffering: no`, so nginx passes events on at once.
Keep the proxy's read timeout above 20 seconds (nginx `proxy_read_timeout`, 60 seconds by
default, is enough) and do not let it buffer or compress `text/event-stream`. Over HTTP/1.1
a browser opens at most 6 connections to one host, and each open graph page holds one of
them; serve the hub over HTTP/2 when people keep many graphs open. Behind `oauth2-proxy` the hub
cannot see a sign-out, so a stream ends after 10 minutes and the browser reconnects through
the proxy.

## Sign-in

People sign in to the web pages through the company's identity provider; the hub never
stores passwords. There are three ways, and they can be combined. A hub for one person on
their own machine uses none of them: see [Local mode](#local-mode). All of them need
`FLAGMAN_HUB_BASE_URL`.

**OIDC (recommended).** Authorization Code with PKCE. Register a confidential client
(or a public one, without a secret) with the redirect URL `<FLAGMAN_HUB_BASE_URL>/auth/callback`,
then set `FLAGMAN_HUB_OIDC_ISSUER`, `FLAGMAN_HUB_OIDC_CLIENT_ID` and the secret. Tested with
Keycloak; any provider that follows OpenID Connect works (ADFS, Entra ID, GitLab, Authentik).
SAML and LDAP go through the company's broker (Keycloak, Dex), not through the hub. The hub
reads the provider's metadata and keys when the first person signs in and checks the ID
token itself: signature (RS, PS or ES algorithms), issuer, audience, expiry and nonce. A
Keycloak test realm is in `testdata/keycloak`. To give admin by group in Keycloak, add a
"Group Membership" mapper with the claim name `groups` to the client.

**Trusted header.** Put `oauth2-proxy` in front of the hub and list its address in
`FLAGMAN_HUB_TRUSTED_PROXIES`. The hub then takes the person from `X-Forwarded-User`,
`X-Forwarded-Preferred-Username`, `X-Forwarded-Email` and `X-Forwarded-Groups`
(`--pass-user-headers`, on by default), but only from requests whose TCP peer is in that list;
from anyone else these headers are ignored. The proxy must overwrite these headers on every
request, and nothing else may reach the hub through that address. Sign-out happens at the proxy.

**Emergency admin.** For the first setup, or when SSO is down: set
`FLAGMAN_HUB_EMERGENCY_PASSWORD` and sign in on `/signin`. The hub shows this person as `@admin` (`@admin2` if someone from SSO already has that login) with the `admin` role.
After five wrong passwords from one address within 15 minutes the hub refuses that address
until the oldest of them is 15 minutes old; after 100 wrong passwords from all addresses
together it refuses everyone the same way. Behind a reverse proxy, list it in
`FLAGMAN_HUB_REVERSE_PROXIES`; otherwise every request comes from the proxy's address and the
per-address limit applies to everyone at once. Failed sign-ins
are logged with the client's address.
The hub warns in its log while the emergency admin is on. Unset the setting once SSO works.
Every start of the hub ends the emergency admin's sessions, so after unsetting or changing the
password nobody stays signed in with the old one.

**Who may sign in.** Without a list, everyone the identity provider signs in gets in: with a
company's IdP, only staff have accounts. With `FLAGMAN_HUB_ALLOWED_EMAILS` or
`FLAGMAN_HUB_ALLOWED_DOMAINS` set, only these people get in, plus the admins by e-mail of
`FLAGMAN_HUB_ADMINS` and the members of `FLAGMAN_HUB_ADMIN_GROUPS`; the emergency admin is not
affected. Only e-mails count, compared without case (ASCII only; an e-mail with other letters
matches nothing), and only when the IdP marks them verified (the `email_verified` claim), the
same as for `FLAGMAN_HUB_ADMINS`; never user names, which people choose themselves on a public
IdP. So an admin named by user name in `FLAGMAN_HUB_ADMINS` gets the `admin` role only once the
list lets them in by their e-mail. With Google, a domain entry matches only accounts of that
Google Workspace domain (the `hd` claim of the ID token): anyone can make a personal Google
account with an address at your domain, and Google marks it verified. A team on personal Gmail
accounts lists them in `FLAGMAN_HUB_ALLOWED_EMAILS`. The `hd` check applies only when the hub
signs in with Google itself (OIDC): behind `oauth2-proxy` the hub sees no `hd`, and a domain
entry matches the domain of `X-Forwarded-Email`; restrict the domain in `oauth2-proxy` instead
(`--email-domain`, and for Google Workspace its Google provider's group or domain options) or
use `FLAGMAN_HUB_ALLOWED_EMAILS`. In the trusted header mode the hub takes
`X-Forwarded-Email` as verified, since `oauth2-proxy` passes only verified e-mails (unless it
runs with `--insecure-oidc-allow-unverified-email`), and when there is no e-mail header, a user
header that is an e-mail. Someone not on the list sees a page that says so (`403`), without
anything about the list, and gets no session; the hub adds no person for them. Since `/device`
needs a web session, they cannot sign `fm` in either. The check runs at every sign-in, and in
the trusted header mode within a minute, like the role. The list changes only with a restart:
at start, when the list is on, the hub ends the web sessions and `fm` sign-ins of everyone it
keeps out, decided from what their last sign-in said (stored with the person). People who have
not signed in since the hub began to store it (migration 0009) are signed out once and sign in
again. A refused sign-in also ends any sign-ins the hub still holds for that person.
Refusals are logged with the e-mail (only its domain when the IdP did not verify it) and the
client's address and are in the [audit](#audit).

**Public identity providers.** With Google, GitLab.com or Microsoft personal accounts anyone
can make an account. When `FLAGMAN_HUB_OIDC_ISSUER` is `https://accounts.google.com`,
`https://gitlab.com` or `https://login.microsoftonline.com/9188040d-6c67-4c5b-b112-36a304b66dad/v2.0`
and neither list is set, the hub refuses to start and names the two settings. Other public
providers are not on this list; set the allowlist for them too. Microsoft's ID tokens for
personal accounts may carry no `email_verified` claim; then the hub counts no e-mail as
verified and the list lets nobody in but admins by group (Microsoft personal accounts have
none), so that issuer is of little use with the hub.
[The install guide](../docs/hub/install.md#sign-in-with-google) shows Google.

**Open without sign-in.** Graph data needs a session or a token, and anything else answers
`401`. These stay open: `/healthz`, `/readyz`, `/version`, `/api/v1/info` (versions and
limits), the sign-in pages (`/signin`, `/auth/*`, `/device`, the device flow endpoints of
`fm`), the web app's static files, and `/metrics` (routes and counts only, no graph data; move
it off the public address with `FLAGMAN_HUB_METRICS_ADDR`).

**Roles.** Everyone who signs in is a `member`: reads every graph, comments, answers, moves
items of any graph and publishes their own graphs. A move from the web never changes the
snapshot: the owner's `fm` applies it to the owner's graph, unless the owner changed the item
meanwhile. People named in `FLAGMAN_HUB_ADMINS` (by IdP user name, or by an e-mail the IdP marks
verified: an entry with an `@` never matches a user name; groups are the safer choice) or in a
group from `FLAGMAN_HUB_ADMIN_GROUPS` are `admin`: on the web they also hide anyone's entries,
archive, delete and hand over anyone's graphs, and end anyone's sign-ins. Reading the
[audit](#audit) from the web comes later; until then the admin of the hub's host reads it. The role is set again at every sign-in (with the
trusted proxy, within a minute), so a person removed from the group is a member from their next
sign-in, and at every start from what the person's last sign-in said, so a person removed from
`FLAGMAN_HUB_ADMINS` is a member from the restart (`role_changed` in the audit), or from their
next sign-in if they have not signed in since migration 0009.
Group names match with or without Keycloak's leading `/`.

**Logins.** A person's `@login` comes from the IdP user name, or the part of the e-mail before
`@`, in lower case. It is given once and kept; if it is taken, the hub adds a number (`ivan2`).
People who sign in through OIDC and through the trusted proxy are different people to the hub.

**Sessions.** A browser stays signed in for 12 hours (on a [local hub](#local-mode) for 90 days
after its last use). The session cookie is `HttpOnly`,
`SameSite=Lax`, and `Secure` with the `__Host-` prefix when the base URL is `https`; the hub
stores only a hash of its token. Requests that change something from the web must carry the
hub's own `Origin`. When the browser sends `Origin: null` or none (an extension can make it),
`Sec-Fetch-Site: same-origin` stands in for it; browsers send that header only to HTTPS and
`localhost`. The hub's pages use `Referrer-Policy: same-origin`. Each sign-in and sign-out is
in the [audit](#audit); failed sign-ins are on stdout only.

**Sign-in of fm.** `fm hub login URL` uses the device flow: `fm` shows a code, the person opens
`/device`, signs in through SSO (OIDC or the trusted proxy), checks the code, the time, the
address and the client of the request, and confirms. This needs `FLAGMAN_HUB_BASE_URL` and SSO;
without them `/api/v1/device/code` answers `404`. The emergency admin cannot sign `fm` in.
The hub then gives `fm` an access token for an hour and a refresh token that ends 90 days after
the sign-in or after 30 days without use; it stores only their SHA-256. A code expires after 10
minutes and works once. One address (for IPv6, one /64) may ask for 10 codes in 10 minutes,
and a person may enter 20 codes in 15 minutes; at most 1000 codes wait at once. Behind a reverse
proxy, list it in `FLAGMAN_HUB_REVERSE_PROXIES`, so that `/device` shows the real address of the
request and the limits are per client, not shared by everyone behind the proxy.
In the trusted header mode `fm` must reach `/api/` without the proxy's sign-in page, which
answers it with a redirect; [the install guide](../docs/hub/install.md#sign-in-through-oauth2-proxy-instead) shows the routes. On `/tokens` a person sees
each computer signed in as them and revokes one or all; an admin sees everyone with a live
sign-in and ends all of a person's at once: web sessions, `fm`'s sign-ins and device codes
`fm` has not collected. `fm hub logout` revokes its own. A revoked sign-in stops working at
once, and a live stream opened with it ends within a minute. A token acts for
its person but never with admin powers. Approvals, issued and revoked tokens are in the audit log;
tokens never are.

## Logs

JSON lines on stdout, one per request: method, path, status, duration; audit events as lines
with `"msg":"audit"`. Query strings and request bodies are never logged; paths are cut at 256
bytes. Health checks and scrapes of `/metrics` are logged at `debug` level. The start line
gives the schema version, how many migrations were applied and whether the allowlist is on.

## Audit

The hub records these actions in the `audit` table of its database and as `"msg":"audit"`
lines on stdout: `sign_in`, `sign_out`, `role_changed`, `device_approved`, `device_denied`,
`token_issued`, `token_revoked`, `emergency_sessions_ended`, `sign_in_refused`,
`access_removed`, `graph_published`, `graph_archived`, `graph_restored`,
`graph_owner_changed`, `item_moved`,
`entry_hidden`, `graph_exported` and
`graph_deleted`. A record names the person and the
graph by id, and may include the login and the client's address; it stays when they are
deleted, and the hub never removes records: keep or trim the table by your data-protection
rules. `sign_in_failed` goes to stdout only: anyone can cause it, and the table must not
grow with it. `sign_in_refused` (the allowlist turned someone away) has the e-mail (only
`@domain` when the IdP did not verify it), whether the IdP verified it, the client's address, and the person if the hub knew them; it needs an
account at the IdP, so the table keeps it, but at most 100 an hour (more go to stdout only),
and in the trusted header mode at most one a minute per person. `access_removed` is written at
start for each person whose sessions and `fm` sign-ins the allowlist ended, and with
`"reason":"refresh_reused"` when a refresh token that was already replaced came back and the
hub ended that `fm` sign-in (see [Refresh](../docs/hub/protocol.md#refresh)).

When an entry is hidden, its text and the reason are kept in the audit table only (column
`private`), never on stdout, so that a secret pasted into the journal does not spread into
the log collector. The hub overwrites deleted content in its database file
(`secure_delete`); a hidden text may still be in the WAL file until it is overwritten, it is
in every backup (in the audit table), and in backups made before the entry was hidden it is
also the entry itself. For 7 days the `idempotency_keys` table also
keeps a SHA-256 of the request that wrote the entry: not the text, but a short secret could
be guessed from it by someone who has the database file. Reading the audit and erasing
hidden text from the web come later; until then an admin of the hub's host reads the table
with `sqlite3`.

## Database

SQLite in WAL mode through a pure Go driver (no CGO). Schema migrations are built into the
binary and applied at start. A hub refuses to start on a database written by a newer hub;
run the newer version or restore a backup made for this one. `flagman-hub backup` makes
backups while the hub runs; `flagman-hub restore` puts one back ([Restore](../docs/hub/operations.md#restore)).

Upgrading to schema 9 (who may sign in): an entry of `FLAGMAN_HUB_ADMINS` with an `@` now
matches only an e-mail the IdP marks verified, never a user name, and every start sets the
roles again. Entra ID and ADFS send user names with an `@` (UPNs), and Entra ID often sends no
`email_verified`: an admin named by UPN loses the role. Before you upgrade, give admin by
`FLAGMAN_HUB_ADMIN_GROUPS`, or have the IdP send a verified `email` claim. The log warns about an
entry that matches a user name but no verified e-mail when that person signs in and at every later
start (not at the first one: the hub knows nobody's e-mail yet), and at start when nobody known to
the hub is admin. The emergency admin gets you in meanwhile if `FLAGMAN_HUB_EMERGENCY_PASSWORD` is set.

Upgrading to schema 6 (moves from the web): the hub starts the history of items of each
graph already there at the `rev` the graph has at the upgrade, and nothing before it is
recorded. A move from the web based on an older snapshot of such a graph gets `409
rev_conflict`, and the page reads the graph again ([protocol](../docs/hub/protocol.md#get-apiv1graphsiditemsitemhistory)).

On Linux and macOS the database files are readable by the hub's user only: the hub creates
them with mode 0600, runs with umask 077, and sets files left by a restore or an older version
to 0600 when they have group or other bits or lack owner read and write. If it cannot change
a file's mode but can still write the file, it logs a warning and starts. On Windows the data
directory's access list applies; a read-only attribute on a database file is cleared.

On every system the hub refuses to start when it cannot write a database file, rather than
run on a read-only database.

## Releases

From 2.0.0 on, each release has signed binaries, a signed multi-arch image on
`ghcr.io/makspost5/flagman-hub`, CycloneDX SBOMs and an offline bundle for networks without
internet access. [Hub releases](../docs/hub/releases.md) lists the files and shows how to
verify them, with cosign or with openssl alone.

## Tests

```
cd hub
go test ./...
```

`TestGraphPageInBrowser` opens a graph's page in headless Edge or Chrome: graph text full of
markup must stay text, and nothing in it may run. It finds the browser under Program Files,
in `/Applications` or on the PATH, or takes `FLAGMAN_HUB_TEST_BROWSER`; without one it is
skipped, unless `FLAGMAN_HUB_TEST_BROWSER_REQUIRED` is set (CI on Linux sets it).
