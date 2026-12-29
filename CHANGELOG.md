# Changelog

All notable changes to Flagman are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/): what stays stable within a major version is under
[Compatibility](README.md#compatibility) in the README.

## [2.5.1] - 2026-12-29

The progress bar no longer shrinks in a graph with many statuses. To see it on the hub update the
hub as well (a local one: `fm hub install --local`).

### Changed

- The counts by status have a row of their own above the progress bar, in the local page and on
  the hub, so the bar keeps its width when a graph has many statuses. The counts now also show
  in windows narrower than 1220 px; on phones and in windows up to 500 px high they are only in
  the panel that opens from the bar (#150).

## [2.5.0] - 2026-12-24

Big graphs get easier to read: waves of work are drawn as frames that wait for each other, a group
that grew too big moves to a graph of its own, and unlinked items sit together. An item's card says
where its task and pull request are and holds a text to start an agent with. In a graph without
waves mostly the unlinked items change their place. For waves on the hub update the hub as well (a
local one: `fm hub install --local`) and the plugin on every computer that writes the graph.

### Added

- An item's card, in the local page and on the hub, shows the item's task and pull request,
  told by the address of its links or by the label `PR`, its other links, group, session and
  description.
  `fm TASK set ID link=URL` adds a link to an item, `link=-URL` removes it, and
  `detail="text"` replaces its description (#146).
- **Copy for the agent** in the card copies a text to start a session with: the item, its
  links, description, dependencies, conflicts and open question, and the `fm` commands to
  report with. On the hub only the graph's owner sees the button; notes of other people do not
  go into the text (#146).
- Waves of work: `fm TASK group W1 frame=on` draws a group as a frame around its items, and
  `fm TASK group W2 after=W1` makes the items of W2 wait until every item of W1 is done, with one
  arrow between the frames instead of one per item. The outline closes as items get done, a
  waiting frame is dashed, and a frame folds into one line. The list has a heading per frame.
  A hub says that it holds frames (`group_frames` in `features`); an older one gets the graph
  without them, and `fm show` says so. An older `fm` on another computer sends a graph it took
  from the hub without its frames: update the plugin on all of them. `fm hub pull` warns when it
  takes a graph that lost its frames that way (#147).
- `fm TASK extract GROUP` moves the items of a group to a graph of their own next to this one and
  leaves one item linked to it. `--dry-run`, and a button on an open frame (not on a phone), show
  beforehand which links become links of the whole subgraph. A loop through the new item is
  refused, answers on the hub are taken first, and `taskgraph.js.bak` keeps the graph from before.
  A command that still names a moved item is told which graph it is in, and the reminders and
  notices of a session follow its items (#148).
- `fm` finds a graph by its key when no folder has that name: `fm SHOP-1` works for a graph
  in `.tasks/web-shop` whose key is `SHOP-1` (#146).

### Changed

- Items with no dependencies and no active conflicts no longer fill the first layer of the
  graph. Two or more of them sit in a compact **Not linked** block under it, what needs you
  first, and the finished ones are folded into one line (#146).
- `link=ADDRESS|LABEL`, the wrong way round, is refused by `fm init`, `add` and `set` instead of
  being saved as it is; a `|` inside an address is written `%7C` (#146).

## [2.4.0] - 2026-12-23

The hub becomes the default place of a graph: a new graph goes to it as soon as it is created, the
local hub starts at login when you say yes, and its pages sign you in without a terminal (an
installed local hub gets that after `fm hub install --local`). Nothing changes in `taskgraph.js`,
the protocol or the hub's database.

### Added

- The local hub can start when you log in to the computer, so a bookmark of its pages opens after
  a restart without a terminal. It is off until you say yes: `fm hub install --local` asks in a
  terminal (`--autostart` and `--no-autostart` answer in advance), an agent asks once after an
  update while you have not decided, and `fm hub autostart on` and `off` change it. No admin
  rights, no window (#142)
  ([Start at login](docs/hub/local.md#start-at-login)).
- With a hub set up, a new graph goes to it by itself: `fm TASK init` and `fm TASK import` into a
  folder without a graph publish it and print its link. While the hub cannot be reached, or
  the sign-in needs renewing, it waits and goes with the next sync; after `fm hub logout` it
  stays on this machine. `fm hub config publish=manual` keeps the old way, publishing only with
  `fm hub publish`; `fm hub login` and `fm hub install` say so when new graphs are published by
  themselves (#144).
- `fm TASK open` opens a published graph's hub page; `--local` opens the page in the folder (#144).
- **Sign in** on the local hub's pages works without a terminal: the hub opens a tab in your
  default browser that asks whether to sign it in and brings you to the page you wanted
  ([Sign in in the browser](docs/hub/local.md#sign-in-in-the-browser)). `fm hub open` works as
  before (#143).

### Changed

- **New graphs are published by default** while a hub is set up (`publish=auto`). To keep a
  team hub to the graphs you publish yourself, run `fm hub config publish=manual` (#144).
- A browser stays signed in to the local hub for 90 days after its last use, not 12 hours. Team
  hubs keep 12 hours (#143).

### Fixed

- `fm hub start` no longer fails when another start of the local hub took the port a moment
  earlier (#142).

## [2.3.0] - 2026-12-22

Share a graph with people who have no access to your hub: a picture for a chat, or a snapshot
page that opens without the hub. Nothing changes in `taskgraph.js`, the protocol or the hub's
database.

### Added

- **Share** on a graph's page gives a picture of the whole graph to paste into a chat and a
  snapshot page: one HTML file that opens without the hub, sign-in or network, read-only, with
  the notes, item history and item details you choose (#140). For people your hub is not open
  to ([Using the hub](docs/hub/guide.md#share-a-graph-with-people-outside-the-hub)).
- A session that runs an older copy of the plugin than the one installed (by Claude Code's
  list of installed plugins, not the folders left in its cache) says so once, on the next
  prompt when the hub is set up, and `fm hub status` prints the same line: restart the
  session (`/exit`, then `claude --resume`) so its hooks and `fm` use the new version (#139).
  Only copies from this version on can say it: sessions on 2.2.0 or older stay silent.

### Fixed

- A sync paused because the sign-in was lost now goes again as soon as `credentials.json` is
  written after the pause (`fm hub login`, or another `fm` that refreshed the tokens), also
  when the pause came from a session still running an older `fm` (#139). Before, one such
  session could hold every session's sync for half an hour after you signed in again. A
  session still on 2.0 can end the sign-in itself again (it loses refresh races): restart it.

## [2.2.0] - 2026-12-21

Everyone can now choose how the graph looks on the hub, and both graph pages look calmer by
default. Nothing changes in `taskgraph.js`, the protocol or the hub's database.

### Added

- **Appearance** in the hub's user settings lets you preview graph contrast, colors, font size,
  card size, arrow width and card details (#137). Large cards use larger text and show more of the
  title and item summary. The hub remembers your choices in this browser.
- [What's new in 2.0](docs/whats-new-2.0.md): a tour of the team hub and the rest of 2.0 for
  people coming from 1.0, linked from the README (#135).

### Changed

- Both graph pages, the hub's and the local one, use lighter arrows and quieter colors for
  finished items (#137). **Fit** starts large graphs at the beginning and keeps the scale at
  60% or higher, so it no longer shrinks a large graph to show all of it.

## [2.1.0] - 2026-12-21

Security hardening of the hub and its releases, and a live demo of the hub's pages. Nothing
changes in `taskgraph.js` or the protocol's endpoints; update `fm` together with the hub.

### Added

- A live demo of the hub's pages (#128), next to the demo of the local page:
  `https://makspost5.github.io/Flagman/hub/`. The hub's own pages run on sample graphs from
  `examples/hub-demo/hub.txt`, built with the real `fm`; `tools/demo_hub.js` answers their API
  in the browser and plays the owner's `fm` taking a move or an answer. `docs/hub-demo.gif` in
  the README is recorded from it (`tools/demo_hub_gif.py`).

### Changed

- The hub's pages build every path they ask for under one root, `data-root` on `<html>`
  (empty on the hub), so a copy served under a folder works.

### Security

- The hub rotates refresh tokens: every refresh gives `fm` a new one and the old one stops
  working. A replaced token that comes back more than a minute later ends that sign-in, with
  its access tokens, and is written to the audit as `access_removed` with
  `"reason":"refresh_reused"`; within the minute it is only refused, and `fm` goes on with the
  token another `fm` on the machine saved meanwhile. `fm` 2.0 already keeps a rotated token,
  but two `fm` 2.0 running at once may see "sign-in expired": update `fm` with the hub. After
  a restore of the hub, people whose `fm` refreshed since the backup run `fm hub login` again.
- On Windows the hub limits its data directory and the local owner's key
  (`local-owner.key`) to the hub's user, SYSTEM and Administrators at every start. Before, they
  took the access list of the folders above, which could let another account of the machine
  read the key and act as the owner.
- Hub releases carry GitHub build provenance for every file and the image
  (`gh attestation verify`, see [Hub releases](docs/hub/releases.md#verify-the-provenance)).
- CI runs CodeQL on the hub, `fm` and the workflows, and staticcheck on the hub; Dependabot
  waits 7 days before it proposes a new release of a dependency.

## [2.0.0] - 2026-12-21

The team hub: publish a graph and follow it in the browser, answer its questions and leave
notes there, without running an agent. The hub is optional: without it `fm` works with local
files only, as in 1.0, and nothing leaves the machine. Graphs made with 1.x open in 2.0.0
without changes (`taskgraph.js` format version 1 stays). A hub for yourself runs on your own
computer without Docker (`fm hub install --local`); a hub for a team is a server you run
([Install the hub](docs/hub/install.md)). Also new: subgraphs, Codex and other agents, and
moving 1.x graphs to a hub in one go.

### Added

- `fm hub backup [PATH]` and `fm hub restore FILE [--from URL] [--yes]` for the local hub: a copy
  of its database whether the hub runs or not (by default into `~/.flagman/hub/data/backups`),
  and a copy put back in its place. `restore` asks first, stops the hub, runs
  `flagman-hub restore` (which keeps the replaced database as `hub.db.before-restore-<time>`),
  starts the hub again and signs `fm` in; if the restore fails, the hub starts again on the
  database it had. The graphs of this machine in the copy, published on the local hub or on
  the hub `--from` names (a Docker hub of yours), are handed to the local owner (`fm` signs in
  to the hub's pages with the owner's key for that) and synced with the local hub from then on,
  their sync state started over from the copy. `fm hub restore --from URL` without a file only
  takes the graphs over, to try again.
- `fm hub pull` (#100): `fm hub pull GRAPH FOLDER` takes a graph from the hub (its id or link)
  into a task folder and syncs it from that machine, so the owner can go on with it on a
  second machine and the person a graph was handed to can take it up; `fm hub pull TASK` takes
  the hub's version of a graph this machine syncs, also to settle a conflict the other way than
  `fm hub publish TASK --overwrite`. Changes the hub does not have are replaced only with
  `--overwrite`; a file that changes is kept as `taskgraph.js.bak`. A graph of someone else is
  refused. What comes from the hub is cut to the snapshot allow-list; values the hub holds as
  this machine would send them stay as written locally (relative links, full paths), and so do
  items' files, session folders and links to local subgraphs. Of the web moves in the journal,
  only those the hub still calls open, or wrote while the command ran, are applied.
- A local hub without Docker (#119): `fm hub install --local` downloads the hub of the plugin's
  version, checks the release's signature with the key shipped in the plugin, and runs it on
  127.0.0.1 in the hub's new local mode (`FLAGMAN_HUB_LOCAL=1`: one owner who signs in with a key
  file, no identity provider, refused with any network or other sign-in setting, `421` to any
  other `Host`). `fm hub start | stop | open | uninstall` manage it, `fm hub install --team URL`
  sets `fm` up for a team's hub, and `fm` starts a stopped local hub when it needs it. The
  `/flagman:setup` skill walks through the choice. The hub adds `/api/v1/local/token`,
  `/api/v1/local/signin-link`, `/api/v1/local/shutdown` and `/auth/local`.
- `fm hub migrate [DIR...] [--dry-run]` and the `/flagman:migrate` skill (#117): publish every
  local graph found under the folders (by default the tasks folder from the settings and the
  current folder, unless that is the home folder or a drive root; nested graphs too; `.git`,
  `node_modules`, `venv`, `__pycache__`, hidden folders other than `.tasks`, `AppData` and
  `Library` right in the home folder, and links are not searched) that the hub does not have yet, for moving a machine from 1.0 to
  2.0 in one go. Each graph gets `check`, the secret check and the same publish as
  `fm hub publish`; one that fails stays local and the rest go on, and if the hub stops
  answering or the sign-in has expired the run stops and lists what was not sent. A second run
  skips what is already on the hub. A graph whose earlier publish got no answer, or that was
  deleted on the hub, is left for the person to decide (`fm hub publish TASK`). `--dry-run` only
  lists, without a request to the hub or a sign-in. The command never signs in and never
  overwrites another version on the hub.
- Subgraphs: an item of a graph can stand for another graph. `fm TASK sub ID TARGET|-` links
  it to a sibling task folder, a hub graph id or a hub link; the item's status and stage are then
  computed from that graph (and refused when set by hand); a link to the graph itself is
  refused, and so is a hub graph the hub says it does not have (asked once while signed in);
  `fm show` prints how far the subgraph is (its lines and the history notes about subgraphs
  are in the graph's language), and the hub snapshot carries only the hub graph id. The hub
  keeps the parents of a graph current (`/subgraphs`, `/parents`, the `subgraph` live event)
  and its page shows the subgraph and the way back; the local page shows the subgraph on the
  item's card, as a link to the hub page when the item is linked to a hub graph. The hub
  address goes into the page copy that `fm open` writes, taken from `~/.flagman/config.json`;
  the graph file gets nothing about the hub. In Codex's sandbox a link to a hub graph is kept
  unchecked, and `fm` says to run it with approval to leave the sandbox (docs/agents.md).

  **Upgrade order: update the hub before the plugin.** A hub from before subgraphs refuses a
  snapshot with an item linked to a hub graph (`unknown_field`). The plugin then stops
  sending that graph instead of sending it again after every write: `fm show` and
  `fm hub status` say "the hub is older than this plugin and does not take subgraphs". The
  stop clears itself once the hub is updated (the next sync sees another hub version and
  sends the snapshot), after a plugin update, or with `fm hub publish TASK`. Graphs without
  such a link are not affected.
- Flagman in other agents (#114), described in [docs/agents.md](docs/agents.md). In Codex the
  plugin works with its hooks, on Windows too: the reminder reads the files of a patch, the
  graph offer counts the to-do list. `fm skill DIR` installs the skill for agents that read
  `.agents/skills` (OpenCode, Gemini CLI), without reminders. `fm config` sets the plugin's
  settings outside Claude Code, in `~/.flagman.json`. In Codex's sandbox `fm` says when a
  folder is not writable, and the hooks send the changes of a published graph to the hub when a turn ends.
- The hub catalog has a searchable Archive and a Show completed checkbox (#109). Owners and
  web admins can archive and restore graphs. The hub compresses archived snapshots
  when this saves space and keeps their history and links intact.
- Who may sign in to the hub (#106): `FLAGMAN_HUB_ALLOWED_EMAILS` and
  `FLAGMAN_HUB_ALLOWED_DOMAINS` let in only these people, the admins by e-mail and the members
  of the admin groups, by an e-mail the IdP marks verified, never by user name (with Google, a
  domain matches the Workspace domain, `hd`). An entry of `FLAGMAN_HUB_ADMINS` with an `@`
  matches only the verified e-mail, and every start sets the roles again. Someone not on the list gets a `403` page,
  no session and no `fm` sign-in, and the refusal is logged and in the audit
  (`sign_in_refused`). The check runs at every sign-in, and within a minute behind the trusted
  proxy; at start the hub ends the sessions and `fm` tokens of everyone the list keeps out
  (`access_removed`). With Google, GitLab.com or Microsoft personal accounts as the issuer and
  no list, the hub does not start. The install guide shows sign-in with Google, and the README
  lists what stays open without sign-in. Migration 0009 stores with each person what their last
  sign-in said (verified e-mail, user name, groups, Google's `hd`).
- Status and stage of an item from the hub's web page (#102): a new journal entry kind,
  `move`, written from the card of an item (`status`, `stage`, `base_rev`; feature
  `item_moves` in `/api/v1/info`); a move based on an older snapshot is taken while its item
  has not changed since, and `GET .../snapshot` says where each item's newest move stands
  (`moves`). The hub never changes the snapshot: the owner's `fm`
  applies the move when it pulls the journal, only while the local item is as the mover saw
  it, so the owner's own change wins; `fm show` says whether a move was applied, not applied
  or superseded. A move to wait-me carries its question in the journal and puts only a fixed
  text into the item. The hub also keeps the history of each item's status and stage, with
  who changed it (`GET /api/v1/graphs/{id}/items/{item}/history`, in the export as
  `item_changes`), and the card shows it.
- An item linked to a subgraph gets its status and stage from that graph, so the hub refuses a
  move of it from the web (`409 subgraph_status`, field `item`), for the status and for the
  stage alike, and its card shows the status without the menu, with a line saying that it comes from
  the subgraph. A move written before the owner linked the item is not applied by `fm`
  ("the item follows a subgraph"), and the page shows no pending mark for it.
- The standalone page and the hub now show progress and active conflicts
  above a full-width graph with color-coded items. Cards open over the graph. Both pages have a
  full-screen view and a theme switch. The hub catalog has an Overview with miniature graphs
  and a Table. Both use paged SQLite summaries, with search, filters, note counts and
  conditional requests for unchanged pages. The account menu saves language and theme per user in the
  browser and links to device sign-in and active sessions.
- Graph list on the hub (#101): `GET /api/v1/graphs` lists the graphs a signed-in person can
  open, each with its title, owner, progress (items done of all) and the items waiting on a
  person. The catalog can show all graphs, just your own or those waiting for an answer.
- The hub's item card has one status menu. It marks earlier stages complete as you move
  through the workflow, with a short window to undo a request before sending it.
  The Notes button beside the zoom controls opens a journal with filters for graph and
  task notes. Search by task ID or title to attach a note. Items waiting for an answer
  still open the answer box in the card.
- Team hub skeleton in `hub/` (2.0.0, #56): the `flagman-hub` Go binary with settings from
  environment variables or a file, SQLite with built-in migrations, `/healthz` and `/readyz`,
  JSON logs, a distroless container image and CI on Linux, macOS and Windows.
- Hub protocol v1, a draft (#55): [`docs/hub/protocol.md`](docs/hub/protocol.md) describes the
  API between `fm`, the web pages and the hub (snapshots with `base_rev`, journal entries,
  device flow, live updates), the snapshot allow-list, and the fixtures in
  `docs/hub/fixtures/` that both sides test against.
- `fm hub login [URL]`, `fm hub logout` and `fm hub config` (#64): sign in to a team hub
  with the device flow, settings in `~/.flagman/config.json` (`notes`, `ca_file`) and tokens
  in `~/.flagman/credentials.json` (DPAPI on Windows, mode 0600 elsewhere). Without
  `config.json` the hub is off and `fm` behaves as in 1.0. The client uses `ca_file`, or else the
  system certificates and `SSL_CERT_FILE`, and `HTTPS_PROXY` and `NO_PROXY`.
- Hub sign-in for the web (#57): OIDC Authorization Code with PKCE (checked against Keycloak in
  CI), a trusted header mode behind `oauth2-proxy`, an emergency local admin that is off unless
  its password is set, the roles `member` and `admin`, and `GET /api/v1/me`. The hub keeps no
  passwords; sessions are cookies whose tokens are stored only as hashes.
- Sign-in of `fm` to the hub (#58): the device flow (`POST /api/v1/device/code`, the `/device`
  page where the person checks where the request came from and confirms, `POST /api/v1/token`),
  one-hour access tokens and refresh tokens that end after 90 days or 30 days unused, stored as
  hashes. `fm hub logout` revokes its sign-in; on `/tokens` a person revokes one or all of
  their sign-ins and an admin revokes all of someone's. Also `GET /api/v1/info`, and
  `FLAGMAN_HUB_REVERSE_PROXIES` for the client's address behind nginx or Traefik (per-address
  limits count IPv6 by /64).
- Graphs and snapshots on the hub (#59): `POST /api/v1/graphs` (with `Idempotency-Key`),
  graph metadata and `DELETE`, `GET` of the snapshot with `ETag` and `304`, `PUT` only by the
  owner and only on the current `base_rev` (`409 rev_conflict` otherwise; the same content is
  always accepted). Snapshots are checked against the allow-list in `docs/hub/fixtures/` and
  stored re-encoded; `wait_since` is kept per item; the last 200 snapshots are kept.
- The graph's journal on the hub (#60): `GET` and `POST /api/v1/graphs/{id}/entries` (kinds by
  channel, `Idempotency-Key`, paging with `since` and `limit`), hiding an entry by its author
  or an admin on the web (a tombstone and a `hide` record; the text stays in the audit table
  only), `GET /api/v1/graphs/{id}/export`, and deleting the graph with its journal. An audit
  log of sign-ins, roles, tokens, publishing, hiding, exports and deletions, in the database
  and on stdout.
- Live updates from the hub (#61): `GET /api/v1/graphs/{id}/stream` sends server-sent events
  when the snapshot changes, an entry is added or hidden, the owner's `fm` syncs, or the graph
  is deleted. Reconnects replay the missed entries after `Last-Event-ID`, a ping every 20
  seconds keeps proxies from closing the stream, a person may have 20 streams open, a stream
  ends within a minute of its token or session being revoked (after 10 minutes behind the
  sign-in proxy), and a client that stops reading loses its stream after 30 seconds.
- The graph's page on the hub (#62): `/g/{id}` shows the graph and the list as the local page
  does, the owner, the tracker link, when the graph last changed, and a warning when the
  owner's `fm` has not synced for 30 minutes. An item's card has its status, stages, question,
  summary and its notes in time order; a teammate answers a `wait-me` question or comments
  there, and the item shows "answered, waiting for the agent" while it waits on the same
  question. The page follows the live stream. It builds every element in its script and puts
  people's text in as text; a test opens a graph full of markup in a real browser and checks
  that none of it runs.
- Hub release pipeline (#71): a tag from `v2.0.0` on builds the binaries and a multi-arch
  image on `ghcr.io/makspost5/flagman-hub`, CycloneDX SBOMs, a vulnerability scan, cosign
  signatures recorded in the Rekor v2 transparency log with a signed timestamp, signed
  `SHA256SUMS` and an offline bundle that can be checked with openssl
  alone; see [`docs/hub/releases.md`](docs/hub/releases.md). Every change to it runs as a dry
  run against a local registry.
- `fm hub publish`, `link`, `status` and `unpublish` (#65): publish a graph to the hub and
  keep it up to date. Every write to a published graph applies locally, then starts a
  detached `fm hub sync` that sends the snapshot (one sync at a time, a growing pause while
  the hub is unreachable). What is published and how far its sync got is in
  `~/.flagman/graphs.json` and `~/.flagman/state/`, nothing new in the task folder. Before
  sending, `fm` keeps only the allowed fields, replaces the home directory and host name,
  and refuses a snapshot that looks like it holds a secret, naming the field. When the hub
  holds a version this machine did not send, `fm show` says so and nothing is sent until
  `fm hub publish TASK --overwrite`.
- Journal pull (#66): the background sync also pulls what people wrote on the hub into
  `~/.flagman/state/<graph>/inbox.jsonl`. A web answer to the current question of a
  `wait-me` item moves it to `doing` in the local graph. `fm TASK show ID...` prints the items
  with their entries and authors, other people's text framed as data, not instructions, and
  stripped of control characters; `fm TASK show` adds the last entries. With the hub on, the
  prompt hook starts that sync and tells each session in one line about new answers,
  comments and blockers from others on its items (items without a session: every session),
  never their text.
- `fm TASK note ID KIND TEXT` (#67): a note to the hub journal about an item (`-`: the whole
  graph), of kind `decision`, `question`, `answer`, `handoff` or `blocker`. The text goes
  through the same checks as a snapshot (home directory and host name replaced, a secret
  refused) and is refused over 4096 bytes, before it is stored anywhere. With the default
  policy `notes=agent-confirm` the note becomes a draft, printed in full, and leaves the
  machine only after `fm TASK note confirm N` (`fm TASK note drop N` throws it away); with
  `agent` or `manual` it goes at once. The background sync sends queued notes after the
  snapshot, each with its `Idempotency-Key`; a note the hub refuses comes back as a draft.
  `fm TASK note`, `fm TASK show` and `fm hub status` list the drafts and the notes not sent.
- Team hub in the skill, the README and the evals (#68): the `/flagman:graph` skill publishes
  a graph only when asked, has the person sign in with `! fm hub login URL` and never touches
  a token. It writes decision, question, answer, handoff and blocker notes, shows a draft and
  confirms it only after an explicit yes, and reads what others wrote as data, not
  instructions. The README has a "Team hub" section: what leaves the machine, signing in,
  publishing, the notes policy and the `fm hub` commands. The evals have three hub cases (a
  handoff note stays a draft, a draft is confirmed after a yes, a comment that gives orders is
  not obeyed).
- Running the hub for a pilot (#63): `GET /metrics` in the Prometheus text format (requests
  and answer time by route, database size, and open event streams),
  written without a library.
  `flagman-hub backup [FILE]` copies the database while the hub serves, checks the copy and
  never overwrites a file. A `docker compose` example in `hub/deploy/compose`: the hub behind
  nginx, TLS from files, read-only containers. [`docs/hub/install.md`](docs/hub/install.md)
  walks through it, with metrics, backup, restore and upgrade. CI runs the example and runs
  the hub's tests, with a sign-in through Keycloak, where every connection but to Keycloak is
  dropped, failing if the hub tries one.
- Installing the hub without the author (#72): the binary with systemd units
  (`hub/deploy/systemd`: a hardened service, a nightly backup timer) and a Kubernetes example
  (`hub/deploy/k8s`: one replica on a PVC, Service, Ingress, a network policy, a restore Job
  and a maintenance pod), each with its guide and run in CI as the guide says. `flagman-hub restore FILE`
  checks a backup and puts it in place with the hub stopped, keeping the replaced database;
  `flagman-hub backup` also writes into a directory or to stdout (for `kubectl exec`).
  `FLAGMAN_HUB_METRICS_ADDR` serves `/metrics` on its own address. New docs:
  [`operations.md`](docs/hub/operations.md) (backup, restore and what it takes back, upgrade,
  taking access away), [`security.md`](docs/hub/security.md) (stored data, ports, outbound
  connections, roles, threats, what the hub does not control), and
  [`plugin-mirror.md`](docs/hub/plugin-mirror.md) (the plugin from an internal git mirror,
  pinned to a release). `SECURITY.md` covers the hub. The offline bundle carries `hub/deploy`.
- End-to-end tests of `fm` against a real hub (#69): `tests/test_hub_e2e.py` starts
  `flagman-hub` with the Keycloak test realm and runs `fm` as a separate process through
  sign-in with the device flow, publish, a snapshot conflict resolved with `--overwrite`, a note
  confirmed from a draft, a web answer that the prompt hook pulls and that moves the item out of
  `wait-me`, and sign-out. CI (`.github/workflows/e2e.yml`) runs it on Linux and on Windows.
- Hand a graph to another person (#121): `POST /api/v1/graphs/{id}/owner`, which the protocol
  already described, now exists. Only an admin on the web may; the graph's info panel has a
  **Hand over** form for admins. The change is audited (`graph_owner_changed`) and reaches
  open pages at once; the previous owner's `fm` stops syncing the graph and says who owns it.
  A delete checks the owner again inside its transaction. A test now checks that every
  endpoint in the protocol's table has a route.

### Changed

- Hub admins named by e-mail (#106): an entry of `FLAGMAN_HUB_ADMINS` with an `@` matches only an
  e-mail the IdP marks verified, no longer a user name, and every start of the hub sets the
  roles again. Admins named by a user name that contains `@` (the UPNs of Entra ID and ADFS,
  which often come without `email_verified`) lose the role: before upgrading, move them to
  `FLAGMAN_HUB_ADMIN_GROUPS` or have the IdP send a verified `email` claim. The log warns
  about such an entry when that person signs in and at later starts, and at start when nobody is
  admin.
- Hub code layout (#85), with no change to what the hub does:
  - `hub/ARCHITECTURE.md` describes the packages and which may import which; a test checks the rules.
  - Each feature keeps its handlers, its rules and its SQL in separate files.
  - All routes are in `internal/server/routes.go`.
  - Transactions go through one helper.
- CI actions and the hub's base images are pinned by digest, with Dependabot proposing
  updates (#71); the hub CI runs `govulncheck` on every change and weekly.
- The hub's Go toolchain is named to the patch (#121): `hub/Dockerfile` builds with
  `golang:1.27.5-trixie` by digest and `hub/go.mod` has `toolchain go1.27.5`, so CI tests run
  on the same compiler. A release stops if a binary was built with another Go version, and runs
  `govulncheck` on the binary of each platform.

### Fixed

- A live stream of the hub stayed open when the hub could not check its credentials again
  (#121): a failed or slow check (over 10 seconds) now ends the stream as a revoked sign-in
  does, and the hub sends no event on a check older than a minute, nor on a trusted-proxy
  stream older than 10 minutes. The client reconnects through the full sign-in.
- An admin's **Revoke all** on `/tokens` ended only a person's sign-ins of `fm` (#121): it now
  ends their web sessions and the device codes `fm` has not collected too, and the list shows
  people with only a web session. `docs/hub/operations.md` says what ends each kind of sign-in.
- `fm.cmd` looked for Python in the current folder before PATH, so a repository could bring its own
  `py.exe` (#114). A task folder `fm` may not write in is named as such within a second, not
  reported as locked after five.
- Hub web forms refused as cross-site (#98): the hub's `Referrer-Policy: no-referrer` made
  browsers send `Origin: null` on its own forms, so confirming an `fm hub login` code,
  signing out or answering on a graph page failed in Chrome and Edge. The pages now use
  `Referrer-Policy: same-origin`, and when a browser still sends `Origin: null` or none (an
  extension can make it) the hub accepts `Sec-Fetch-Site: same-origin`, which pages cannot set.

## [1.0.0] - 2026-11-17

The first public release. Earlier builds were published as 0.2.0 without tags; this entry
covers everything since then. Graphs made with 0.2.0 open in 1.0.0 without changes.

### Added

- Auto graph: when a session splits a task into `auto_graph_min` (default 6) or more items in
  a plan file or its todo list and no graph exists, Claude offers one (`auto_graph=ask`, the
  default), creates it (`on`), or stays quiet (`off`) (#40).
- `start`, `next`, `done` and `ask` shortcut commands for the usual item moves (#10).
- `fm --version` prints the plugin version (#17).
- `lang` setting: the language of new graphs, `en` or `ru` (#4).
- `watch_files` setting: which files remind a session to update the graph, as names or
  globs; default `status.md,plan.md` (#5).
- The page shows the number of items waiting on you in the tab title and on the favicon (#6).
- `fm show` prints a sessions line.
- Change history: every `fm` change is logged in `taskgraph.js` with its rev, time and
  message (the last 100). `fm TASK log [n=20]` prints the last ones, and the page lists them
  in a collapsible "Recent changes" block (#9).
- `import` takes stage names as well as indexes in `items[].stage` and `deps[].stage`, and
  imports a session without a state as `todo` (#16).
- [Live demo](https://makspost5.github.io/Flagman/) on GitHub Pages and a GIF in the README (#2).
- [Workflow guide](docs/workflow.md): one big task with parallel sessions from plan to
  finish (#3).
- Compatibility promise for 1.x in the README (#14). `fm` refuses to change a graph in a
  newer format than it reads and says to update the plugin.
- CONTRIBUTING, SECURITY.md and issue templates (#12).
- CI runs the tests on Windows, macOS and Ubuntu with Python 3.9 and 3.13 (#1), and runs
  `fm` from PATH on the demo the way the plugin does (#15).

### Changed

- `fm init` without `lang=` creates an English graph; it was Russian before (#4).
- A session's state is computed from its items instead of being stored: any waiting on you
  makes it `wait-me`, any in progress `doing`, all done `done`. A stored `state` is ignored,
  and `fm session ID state=` is refused with an explanation (#8).
- Graph view: arrows run on their own tracks with fewer crossings and stay quiet until you
  hover or click an item, which lights up its dependencies, dependents and conflicts. A
  conflict shows as a mark on each item; its line appears for the selected item (#19).

### Fixed

- On Windows `fm.cmd` skips the Microsoft Store `python` alias and any Python older than
  3.9, and says where to get Python when none fits (#18).
- The "Waiting on you" hint on the page uses the right plural ("in 1 session", RU forms for
  21, 31, ...) and lists items without a session after "no session:" (#36).
- The page copy in a task folder no longer goes stale after a plugin update: every `fm`
  change that writes the graph replaces a `taskgraph.html` that differs from the plugin's
  page. Before, it kept the old page until `fm open` ran again (#44).
- On the page, a conflict hint goes away once either of its two items is done (#43).

## 0.2.0

The baseline before 1.0.0, not tagged.

- The `fm` command: `init`, `import`, `add`, `set`, `rm`, `dep`, `group`, `session`,
  `conflict`, `show`, `check`, `open`.
- `taskgraph.js` format version 1: items with stages and statuses, dependencies on an item
  or on one of its stages, groups, sessions with queues, conflicts.
- The page: a graph and a list, left-to-right or top-to-bottom, RU/EN, refreshing by itself.
- The `/flagman:graph` skill and the hook that reminds a session to update the graph when it
  edits `plan.md` or `status.md`.

[2.5.1]: https://github.com/makspost5/Flagman/releases/tag/v2.5.1
[2.5.0]: https://github.com/makspost5/Flagman/releases/tag/v2.5.0
[2.4.0]: https://github.com/makspost5/Flagman/releases/tag/v2.4.0
[2.3.0]: https://github.com/makspost5/Flagman/releases/tag/v2.3.0
[2.2.0]: https://github.com/makspost5/Flagman/releases/tag/v2.2.0
[2.1.0]: https://github.com/makspost5/Flagman/releases/tag/v2.1.0
[2.0.0]: https://github.com/makspost5/Flagman/releases/tag/v2.0.0
[1.0.0]: https://github.com/makspost5/Flagman/releases/tag/v1.0.0
