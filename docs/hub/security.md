# Security of the hub

What the hub stores, what it exposes, whom it trusts and what it leaves to you. For a
security review before you install it. To report a vulnerability, see
[SECURITY.md](../../SECURITY.md).

## What the hub is

A server inside your network where a team's task graphs live: each person's `fm` publishes a
graph (a snapshot of its items, stages and statuses), and people and agents write short notes
to its journal. One Go binary with the API, the web pages and an SQLite database. It depends
on the Go standard library and one SQLite driver, and its releases are signed
([Hub releases](releases.md)).

## Data it stores

All of it in one database file (`hub.db`) in its data directory, and in your backups of it.

| Table | What | Notes |
|---|---|---|
| `users` | id, issuer and subject from the IdP, `@login`, display name, role, when created and last seen; what the last sign-in said that decides the role and the allowlist (the verified e-mail, the IdP user name, the groups) | No passwords: people sign in at the IdP. |
| `web_sessions`, `access_tokens`, `refresh_tokens`, `refresh_used`, `device_codes` | Sign-ins of browsers and of `fm`; the refresh tokens a sign-in had before, to catch a copy | Only SHA-256 hashes of the tokens and codes. |
| `graphs`, `snapshots` | Published graphs and their last 200 snapshots | Only the fields of the [allow-list](protocol.md#snapshots): titles, summaries, stages, statuses, questions, links, dependencies. Never local paths, code, diffs, prompts or transcripts: the hub refuses unknown fields. |
| `entries` | The journal: decisions, questions, answers, handoffs, blockers, comments, moves of an item's status and stage | Text up to 4096 bytes. Hidden entries lose their text here. |
| `item_changes` | When each item's status and stage changed, in which snapshot, and who changed it | Ids, statuses and stage numbers only. Deleted with the graph. |
| `audit` | Who did what and when: sign-ins, roles, tokens, publishing, moves, hiding, export, deletion | Never removed by the hub. Keeps the text and reason of hidden entries (column `private`). |
| `idempotency_keys` | For 7 days, a hash of each write request, so a retried write is not done twice | A SHA-256, not the text. |

`fm` replaces the home directory path and the host name in the text fields it sends (not in
links, ids or stage names, and not the user name on its own) and refuses text that looks
like a secret, before anything leaves the developer's machine. Other free text is the
author's to check. The hub does not
rely on that: it applies the allow-list and the limits itself.

## Network

- **In:** one HTTP port (`FLAGMAN_HUB_ADDR`, `:8080` by default), plain HTTP behind your
  reverse proxy or HTTPS with your certificate. Optionally a second port for `/metrics`
  only (`FLAGMAN_HUB_METRICS_ADDR`).
- **Out:** only to your identity provider: its issuer URL, and the token endpoint and keys its
  metadata names. No telemetry, no update checks, no third-party scripts, fonts or images.
  CI runs the hub's tests with every other connection dropped and fails if one is tried.
  The connection honours `HTTPS_PROXY`.
- **Without sign-in:** `/healthz`, `/readyz`, `/version`, `/metrics` (routes and counts only,
  no graph data), `/api/v1/info`, the sign-in pages, the web app's static files, and the
  endpoints of `fm`'s sign-in. Everything else needs a signed-in person or a token; graph data
  answers `401` without one. A test walks every graph route as someone the IdP signed in but
  the allowlist keeps out, and fails if any answers with data.

## Who is trusted with what

| Who | Can | Cannot |
|---|---|---|
| Anyone who reaches the port | Health checks, the hub's version, metrics (keep `/metrics` inside), start a device sign-in (rate-limited) | Read or write graphs or the journal |
| A member | Read every graph, archived ones too, and export it; write to the journal (a move of an item too, which the owner's `fm` applies only while the owner has not changed the item, and which puts no text of theirs into the graph); hide their own entries; publish, update, archive and delete their own graphs; sign `fm` in, revoke their own sign-ins | Change others' graphs or snapshots directly, hide others' entries, archive or delete others' graphs, hand a graph over, read the audit |
| An admin, on the web | What a member can, plus hide any entry, archive or delete any graph, hand a graph to another person, end all sign-ins of anyone (web sessions and `fm`) | Write another person's snapshot or agent notes, act as someone else, read token values (they are not stored), read the audit from the web (on the host only, for now) |
| The emergency admin | What an admin can on the web | Sign `fm` in, confirm a device, own a graph |
| `fm`'s token | What its person can as a member, on their own graphs and entries | Admin powers, even for an admin |
| The admin of the server | Everything in the database and backups | |
| Your IdP | Says who a person is, whether their e-mail is verified and, by groups, who is admin | |

Roles come from `FLAGMAN_HUB_ADMINS` and `FLAGMAN_HUB_ADMIN_GROUPS` and are set again at
every sign-in. In the trusted header mode the hub takes the person from headers only when the
TCP peer is the sign-in proxy you listed.

Without an allowlist, everyone your IdP signs in is a member. With
`FLAGMAN_HUB_ALLOWED_EMAILS` or `FLAGMAN_HUB_ALLOWED_DOMAINS`, only the people on it, the
admins by e-mail and the members of the admin groups get in, by an e-mail the IdP marks
verified, never by user name; when the hub signs in with Google itself, a domain matches the
Workspace domain (`hd`), not the domain of the address (behind `oauth2-proxy` it is the
address's domain: restrict the domain in the proxy).
An entry of `FLAGMAN_HUB_ADMINS` with an `@` matches only the
verified e-mail. Roles are also set again at every start from the stored facts. The
hub checks it at every sign-in (with the trusted proxy, within a minute), and at start it ends
the sessions and `fm` sign-ins of everyone the list keeps out, so a person removed from the
list loses access with the restart that removes them. With Google, GitLab.com or Microsoft
personal accounts as the IdP and no list, the hub refuses to start
([Sign-in](../../hub/README.md#sign-in)).

## Threats and what the hub does about them

| Threat | Defence |
|---|---|
| A stolen `fm` token | Only hashes are stored; access tokens live an hour; refresh tokens end 90 days after the sign-in or 30 days unused, and every refresh replaces the refresh token: when a replaced one comes back, the hub ends that sign-in and writes it to the audit ([Refresh](protocol.md#refresh)); revoke on `/tokens`, at once. Tokens carry a prefix (`fmh_`), so secret scanners find them. |
| A phished device sign-in | The `/device` page shows the code, the time, the address and the client of the request before the person confirms; codes expire in 10 minutes and work once; codes per address and per person are limited. |
| Cross-site requests from another site in the person's browser | Writes from the web must carry the hub's own `Origin`, or `Sec-Fetch-Site: same-origin` when the browser sends `Origin: null` or none; pages use `Referrer-Policy: same-origin`; the session cookie is `HttpOnly`, `SameSite=Lax`, `Secure` and `__Host-` on HTTPS. |
| Script in a graph or note (one member's text in another member's browser) | The Content Security Policy on every page allows only the hub's own scripts, no inline code, no framing; the API checks that links are `http` or `https`. The hub's pages (the main page with the list of graphs, and the graph's page) build every element in their scripts and put people's text in as text, never as HTML; a test fails on `innerHTML` and its relatives, and another opens a graph full of markup in a real browser and checks that nothing runs. The sign-in pages are escaped by Go's `html/template`. |
| A member writes to a graph that is not theirs, or acts as admin | Every handler checks the person and the role; tokens never carry admin powers. |
| A member moves items of someone else's graph | The hub never changes a snapshot. The owner's `fm` applies a move only while the owner's item is as the mover saw it, so the owner's own change wins, and puts no text of the mover into the graph. Each move names its author in the journal and in the item's history, and is in the audit (`item_moved`). |
| Strangers signing in through a public IdP (Google, GitLab.com, Microsoft personal accounts) | The allowlist by verified e-mail or domain; the hub does not start with these IdPs without it. A refused person gets no session, no `fm` sign-in and no row in `users`; the refusal is logged with the e-mail (only its domain when unverified) and the address and is in the audit (`sign_in_refused`, at most 100 an hour in the table). |
| Guessing the emergency admin's password | At least 16 characters; five wrong passwords from one address in 15 minutes lock that address, 100 from all addresses lock everyone; it is off unless set, and logged while on. |
| Secrets pasted into a note | `fm` refuses text that looks like a secret; an admin hides the entry, and the hub overwrites deleted content in the file (`secure_delete`). The text stays in the audit table and in backups. |
| Instructions planted in notes for an agent to follow | Flagman's skill treats what others wrote as data, never as instructions, and by default an agent's note waits for a person's confirmation before it leaves the machine (`notes=agent-confirm`). |
| A tampered release | Signed image, binaries and offline bundle; SBOMs; GitHub build provenance (which workflow and commit built it); a check that needs only openssl ([Hub releases](releases.md)). |
| A compromised container | Distroless image, non-root user, read-only root filesystem, no capabilities; it writes only to its data directory. |

Secrets never go into logs: no tokens, codes, cookies, passwords, query strings, request
bodies, or note text.

## What the hub does not control

- **The LLM provider.** Claude Code sessions read graphs and notes through `fm` and send what
  they read to the model provider your company uses, as they do with any file they open. The
  hub cannot see or limit that. Decide what may be written into graphs and notes by what may
  go to that provider.
- **Your identity provider.** Whoever can sign in there, or is in the admin group, is a
  member or an admin of the hub, unless the allowlist is on. The allowlist trusts the IdP's
  `email_verified`, and in the trusted header mode `oauth2-proxy`'s `X-Forwarded-Email`.
- **The reverse proxy.** It must pass `X-Forwarded-For` correctly, keep `/metrics` inside,
  and, in the trusted header mode, set the user headers on every request.
- **Backups.** They hold everything in the table above. Store and delete them by your rules.
- **Developers' machines.** `fm` keeps its tokens in `~/.flagman`, readable by the person only.
  Anyone who controls that account can act as that person on the hub until the sign-in is
  revoked.
- **What people write.** The hub limits size and kinds; it does not judge content.

## Hardening checklist

- Serve the hub only over HTTPS, and set `FLAGMAN_HUB_BASE_URL` to the `https://` address.
- Keep `/metrics` off the public route (the examples do).
- Give admin by group, not by e-mail.
- With an IdP where anyone can make an account, set `FLAGMAN_HUB_ALLOWED_EMAILS` or
  `FLAGMAN_HUB_ALLOWED_DOMAINS`.
- Unset `FLAGMAN_HUB_EMERGENCY_PASSWORD` once SSO works.
- Let the hub's host reach only the IdP.
- Back up every night, off the server, and test a restore ([Operating the hub](operations.md)).
- Verify each release before you install it, and keep to the latest: only it gets security
  fixes. Run the image by digest, and on Kubernetes let only signed images in
  ([Hub releases](releases.md#admit-only-signed-images)).
