<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/brand/banner-dark.png">
  <img src="docs/brand/banner-light.png" alt="Flagman. Run big tasks with ease. See everything at a glance.">
</picture>

[![tests](https://github.com/makspost5/Flagman/actions/workflows/tests.yml/badge.svg)](https://github.com/makspost5/Flagman/actions/workflows/tests.yml)
**Demos, no install:**<br>
[The hub](https://makspost5.github.io/Flagman/hub/): all your graphs in one place. Open SHOP-1
and answer the question that waits on you.<br>
[A task's graph page](https://makspost5.github.io/Flagman/): what you see without a hub. It plays by itself.

<img src="docs/brand/mascot.png" width="240" align="right" alt="The Flagman mascot: a robot in a cap with a flag">

**Flagman** is a Claude Code plugin for big tasks that are split into many items and run by
several sessions at once. The sessions keep a dependency graph of the items, and you see it in
the browser: what is done, what can start now, what waits on you, and which items conflict.

A **hub** puts your graphs on one page. Answer a session's question there, change an item's
status or leave a comment, and it comes back to your machine, where the sessions read it. Run
the hub [for yourself](docs/hub/local.md), on your own computer and without Docker, or
[for the team](#team-hub), on a server: then people who do not run an agent can follow a task
and answer too. The hub is optional: without it the graphs are only files on your machine.

Flagman also works in Codex as a plugin, and in OpenCode, Gemini CLI and
[other agents](docs/agents.md) as a skill, without the automatic reminders.

The name: a flagman is the road worker with a flag who decides who goes now and who waits.

[![A task plays out on the Flagman page: items move through stages, a question waits on you, then everything is done](docs/demo.gif)](https://makspost5.github.io/Flagman/)

## Quick start

In Claude Code (for Codex, OpenCode, Gemini CLI and others see
[Other agents](docs/agents.md)):

```
/plugin marketplace add makspost5/Flagman
/plugin install flagman@flagman
/reload-plugins
```

Then ask:

```
/flagman:graph create a graph for this task
```

The session creates `taskgraph.js` in the task folder and opens the page. From then on every
session updates its own items with the `fm` command, and the page refreshes by itself. To see
all your graphs in one place and answer from the browser, [set up a hub](#the-hub-in-five-steps).

To run a task with several parallel sessions from plan to finish, follow the
[workflow guide](docs/workflow.md): the architect session, the worker prompts, answering
questions, finishing.

> Requirements: Python 3.9+ (standard library only), bash (Git Bash on Windows), a browser.
> Tested on Windows, macOS and Linux. The local hub runs on Windows x64, Linux x64 and arm64,
> and macOS on Apple silicon.

## The hub in five steps

Optional. See it first in the [hub demo](https://makspost5.github.io/Flagman/hub/).
In a Claude Code session (or run the `fm` lines in a terminal):

1. **Set up a hub.** `/flagman:setup` asks whether it is for you or your team's. A hub for
   yourself runs on this computer, without Docker:

   ```
   fm hub install --local
   fm hub open
   ```

   For your team's hub: `fm hub install --team URL`, then `! fm hub login URL`.
2. **Bring the graphs you already have.** `/flagman:migrate`, or:

   ```
   fm hub migrate D:/work --dry-run
   fm hub migrate D:/work
   ```

3. **Publish a new task.** A graph created while the hub is on goes to it by itself and
   `fm` prints its link (`fm hub config publish=manual` to publish only on request, with
   `fm hub publish SHOP-1`). Every `fm` change is sent from then on.
4. **Follow it in the browser.** All graphs on one page; in a graph, change an item's status,
   answer its question or leave a comment. The session is told when someone else does.
   **Share** makes a picture or a one-file page for people who have no access to the hub.
5. **Keep it safe.** For a hub for yourself, `fm hub backup` copies its database and
   `fm hub install --local` updates it. `fm hub status` shows what is synced.

The whole way, with what to do when something is off: **[Using the hub](docs/hub/guide.md)**.
Details: [Team hub](#team-hub), [a local hub](docs/hub/local.md),
[installing a team hub](docs/hub/install.md). A tour of the hub and of what
came after it: [What's new in 2.0](docs/whats-new-2.0.md).

## What you get

- **A graph and a list** of the task items, laid out left-to-right or top-to-bottom, RU/EN.
  The graph orders items to keep arrows from crossing and gives each arrow its own track;
  hover or click an item to light up its dependencies, dependents and conflicts.
- **Stages and statuses** for every item. Stages: plan, code, review, PR, merged, done.
  Statuses: `todo`, `doing`, `wait-me`, `review`, `done`.
- **"Waits on you"** — items with `wait-me` and the exact question for you. The count shows
  in the tab title and on the favicon, so a background tab tells you too.
- **Parallel work** — what is ready to start now and what is blocked, and by what.
- **Conflicts** — pairs of items that touch the same thing.
- **Waves of work** — a group of items drawn as a frame. A wave can wait until every item of
  another one is done, and folds into one line.
- **An item's card** — links to its task and pull request, its description, dependencies and
  open question, and **Copy for the agent**: a text that starts a session on that item (on the
  hub, for the graph's owner).
- **Recent changes** — every `fm` change is logged with its time and rev: `fm TASK log` prints
  the last ones, the page lists them in a collapsible block.
- **Auto graph** — when a session splits a task into 6 or more items (a plan file such as
  `plan.md` or `docs/.../plans/*.md`, or its todo list) and there is no graph yet, it
  offers one, once per session. Set `auto_graph` to `on` to create it without asking, or
  `off` to keep graphs on request only.
- **A reminder hook** — when a session edits its `plan.md` or `status.md` (or the files you set), it is reminded
  to update the graph with the exact command.
- **Subgraphs** — an item can stand for a whole other graph, in a folder next to it or on the
  hub; its status and stage follow that graph. A group that grew too big moves to a graph of its
  own with one command.
- **A hub** (optional), for yourself or the team — every published graph on one page, as small
  diagrams or a table, with search, filters and an archive. Anyone signed in opens a graph by its link,
  asks to change an item's status, answers the questions the session asks and leaves
  comments; the session is told about other people's. Each item keeps a history of who changed it and when.
  **Share** gives a picture of a graph and a page that opens from one file, for people without the hub.
  Sign-in goes through your company's SSO or a sign-in proxy; a hub for yourself needs none.
- **Other agents** — Codex as a plugin; OpenCode, Gemini CLI and others through the skill and
  `fm` ([Other agents](docs/agents.md)).

## Try the demo

Open the [live demo](https://makspost5.github.io/Flagman/): the demo task `SHOP-1` plays out by
itself, step by step, as in the [workflow guide](docs/workflow.md). Click an item to see its
details; add `?step=8` to the address to stay on one step.

The [hub demo](https://makspost5.github.io/Flagman/hub/) is the team hub's own pages on sample
graphs: every graph on one page, a graph with its journal, an item's card and history. Answer
the question that waits on you or change an item's status, and a few seconds later the owner's
`fm` "syncs" it, as on a real hub. What you change stays in your browser.

[![The hub demo: every graph on one page, a graph, an item that waits on you, the journal, a subgraph](docs/hub-demo.gif)](https://makspost5.github.io/Flagman/hub/)

Or run it locally, only a clone needed:

```bash
git clone https://github.com/makspost5/Flagman.git
cd Flagman
bash plugin/bin/fm examples/demo open
```

## Recommended: add to your CLAUDE.md

These lines make every session use the graph without being asked:

```
- If the task folder has a `taskgraph.js`, change item stages and statuses only with the command from
  `/flagman:graph`; do not read or edit the file itself.
- For a task with several parallel sessions, the architect creates the graph (`/flagman:graph`) and puts each
  session's items and the update command into that session's prompt.
```

<details>
<summary>The same in Russian</summary>

```
- Если в папке задачи есть `taskgraph.js`, стадии и статусы пунктов меняй только командой из `/flagman:graph`;
  сам файл не читай и не правь.
- Для задачи с несколькими параллельными сессиями архитектор заводит граф (`/flagman:graph`) и вписывает в
  промпт каждой сессии её пункты и команду обновления.
```

</details>

## Configuration

Optional settings, asked for when the plugin is enabled in Claude Code; in other agents set them
with [`fm config`](docs/agents.md#settings). All can stay empty.

| Setting | Meaning |
|---|---|
| `tasks_dir` | Folder where task folders live. Empty: `fm` finds the task from the current folder. |
| `lang` | Language of new graphs: `en` or `ru` (stage names, the page's default language). Empty: `en`. |
| `watch_files` | Files whose edits remind a session to update the graph: comma-separated names or globs, matched against the file name without case, e.g. `PROGRESS.md,*.status.md`. Default and empty: `status.md,plan.md`. |
| `auto_graph` | What to do when a task is split into many items and has no graph: `ask` (offer one), `on` (create it), `off` (only on request). Default and empty: `ask`. |
| `auto_graph_min` | How many items make a task big enough: top-level list items or numbered task headings (`### Task 3:`) in a plan file, or entries in the todo list. Default and empty: `6`. |

Install the plugin at user level to have it in every session.

## Team hub

A team hub is a small server your team runs
([`hub/`](hub/README.md)). You publish a graph to it, and people who do not run an agent
follow the task in the browser, answer its questions and leave comments. Without a hub,
`fm` works only with local files, and nothing leaves your machine.

**A hub for yourself** runs on your own computer, without Docker: type `/flagman:setup` in a
Claude Code session or run `fm hub install --local`, then `fm hub open`. Later a bookmark is
enough: the browser stays signed in, and **Sign in** on the hub's page needs no terminal. See
[A local hub for yourself](docs/hub/local.md). A hub for the team is a server: see
**Running a hub** below. Step by step, from setup to backups: [Using the hub](docs/hub/guide.md).

**What leaves the machine.** A published graph is sent as a snapshot after each change:

- task title and links;
- stages and groups;
- sessions (name, note, queue);
- items (title, stage, status, question, summary, details, links, dependencies);
- conflicts;
- the list of recent changes.

`files`, session folders and anything else outside the
[allow-list](docs/hub/fixtures/snapshot-fields.json) stay local. In the text fields it sends,
`fm` replaces your home folder with `~` and your machine's name with `<host>`; links, ids,
stage names and your user name on its own stay as they are, so read what you write in them
([the exact rules](docs/hub/protocol.md#what-the-client-must-do-before-sending)). Before sending a
snapshot or a note, `fm` checks every text for things that look like secrets (tokens, private
keys, passwords in URLs) and refuses with the field's name if it finds one. Transcripts,
prompts, command output, diffs and file contents are never sent.

**Sign in and publish.** In a Claude Code session, type (in other agents run it
in your terminal, see [Other agents](docs/agents.md)):

```
! fm hub login https://hub.example.com
```

`fm` shows a code; open the page it names, check the code and confirm. The token is stored in
`~/.flagman/credentials.json` (encrypted with DPAPI on Windows, mode 0600 elsewhere) and is
never printed. From then on a new graph is published by itself as soon as it is created
(`fm hub config publish=manual` turns that off; then ask the agent to publish the task, or run
`fm hub publish TASK`). `fm` prints the graph's link, `fm TASK open` opens it, and from then on
every `fm` change is sent in the background without slowing the session. Answers and
comments come back the same way. On a prompt after they arrive the session (in Claude Code, and in
Codex once you trust its hooks) is told which items got them from other people; what you write on the hub yourself comes back without a notice.
`fm TASK show ID` shows the text, framed as data from its author, not instructions. On the
hub, choose a status in the item card. In the default workflow, starting work marks the plan
complete and sending an item for review marks the plan and code complete. Waiting for an answer
keeps the current progress. Returning to the plan clears it and finishing completes every
stage. For custom workflows the page looks for the corresponding stage by name. When there is
no match it keeps the last completed stage, except that reopening a completed item leaves at
least its final stage unfinished. You have a few seconds to undo the change before the page
sends it. The graph shows the confirmed state until the owner's `fm` syncs. A local change to
the same item takes precedence. `fm TASK show ID` reports the result.

**Moving from 1.0.** Graphs made with 1.0 need no change: 2.0 reads them as they are. To put
all of them on the hub at once, sign in, then type `/flagman:migrate` in a Claude Code session,
or run `fm hub migrate DIR... --dry-run` and, if the list is right, the same without
`--dry-run`. It finds every graph under the folders (the tasks folder from the settings and the
current folder when none are given, but not a whole home folder or drive), including nested
ones, and publishes the ones the hub does not have yet. A graph the secret check refuses stays
local and is named in the summary; a second run skips what is already on the hub.

**Find a graph.** The hub opens in Overview with small dependency diagrams. Switch to
Table to compare progress, owners and notes. The browser remembers the layout per account.
Filter by ownership or by items waiting for an answer, or search by key, title or owner.
Select the note count to open the journal directly. The catalog loads 24 graphs at a time.
Search covers the selected section. Clear **Show completed** to hide graphs where every
item is done. Empty graphs stay visible. This setting is saved per account in this browser.

**Archive a graph.** In Overview or Table, select the archive icon beside the note count.
The graph moves to **Archive** for everyone. Its owner or a web admin can undo the move or
restore it from Archive at any time. Search, filters and both layouts work there too.
Direct links, notes, history and sync keep working. New updates leave the graph in Archive.
The hub compresses snapshots when this saves space. SQLite can reuse freed pages within the
database file, so the file on disk may stay the same size.

**Notes.** The agent writes short notes to the hub journal: decisions, questions, answers,
handoffs and blockers (`fm TASK note`). The `notes` setting decides what happens to them:

| `notes` | What happens |
|---|---|
| `agent-confirm` (default) | each note is a draft; the agent shows you its text and sends it only after you say yes (`fm TASK note confirm N`) |
| `agent` | notes go out right away, after the secret check |
| `manual` | the agent writes a note only when you ask for one, and it goes out right away |

Change it with `fm hub config notes=agent`. Under `agent-confirm` the agent could still run
`confirm` on its own: the skill forbids that, and it would show in the transcript.

What needs you, and what the hub keeps a record of:

- **You, in this session:** saying yes to a draft note (or `! fm TASK note confirm N`);
  `fm hub login`, which you confirm in the browser; anything that replaces or removes what the
  hub holds (`--overwrite`, `unpublish`, `--delete`), which the skill runs only when you ask.
- **The hub:** every note that arrives, with its author and the channel it came by (`agent`
  for `fm`, `web` for the page); publishing, archiving, hand-over, deletion and hiding go to
  its audit log. The `notes` setting is local to your `fm`: changing it sends nothing to the
  hub, and drafts written before the change stay drafts.

| Command | Meaning |
|---|---|
| `fm hub install --local` / `--team URL` | a hub for yourself on this machine ([local hub](docs/hub/local.md)) / set `fm` up for the team's hub |
| `fm hub open [--print]` / `fm hub start` / `fm hub stop` / `fm hub uninstall [--purge]` | the local hub: open its pages signed in / start / stop / remove it |
| `fm hub autostart [on\|off]` | the local hub: start it when you log in to the computer; off until you say yes ([local hub](docs/hub/local.md#start-at-login)) |
| `fm hub backup [PATH]` / `fm hub restore FILE [--from URL]` | the local hub: copy its database / put a copy back, also one from a Docker hub ([local hub](docs/hub/local.md#backup-and-restore)) |
| `fm hub login [URL]` / `fm hub logout` | sign in with the device flow / revoke the token and forget it |
| `fm hub config [notes=manual\|agent\|agent-confirm] [publish=auto\|manual] [ca_file=PATH]` | show or change the hub settings; `publish=auto` (default) publishes a new graph by itself, `manual` only with `fm hub publish`; `ca_file` for a hub with a private CA |
| `fm hub publish [TASK] [--overwrite]` | publish the graph and print its link; `--overwrite` replaces another version the hub holds with yours |
| `fm hub migrate [DIR...] [--dry-run]` | publish every graph found under the folders that the hub does not have yet; `--dry-run` only lists them |
| `fm hub link [TASK]` / `fm hub status [TASK]` | the graph's link / the hub, who is signed in, sync state, drafts and notes not sent |
| `fm hub unpublish [TASK] [--delete]` | stop sending the graph; `--delete` also deletes it on the hub |
| `fm hub pull GRAPH FOLDER` / `fm hub pull [TASK]` `[--overwrite]` | take your graph from the hub (its id or link) into a folder on another machine, which syncs it from then on / take the hub's version of a graph this machine syncs; `--overwrite` replaces changes the hub does not have; a file that changes is kept as `taskgraph.js.bak` |

All hub state is in `~/.flagman`: the settings, the token, which graphs are published and what
is waiting to be sent. The graph file gets nothing about the hub, so a task folder kept in git
does not carry it; only the page copy `taskgraph.html` that `fm open` writes carries the hub's
address (`<meta name="flagman-hub">`), so that an item linked to a hub graph links to its page. Deleting `~/.flagman/config.json` turns the hub off again. The API is in
[docs/hub/protocol.md](docs/hub/protocol.md).

**Running a hub.** For yourself: [a local hub](docs/hub/local.md). For a team: install it with [Docker Compose](docs/hub/install.md),
[systemd](docs/hub/install-systemd.md) or [Kubernetes](docs/hub/install-kubernetes.md); then
[Operating the hub](docs/hub/operations.md) and [Security of the hub](docs/hub/security.md).
Teams without access to GitHub install the plugin from
[an internal mirror](docs/hub/plugin-mirror.md).

## Update and uninstall

```
/plugin marketplace update flagman
/reload-plugins
```

What changed: [CHANGELOG.md](CHANGELOG.md). Graphs made with 1.x open in 2.x unchanged, and
the hub is optional. To stay on 1.0 anyway, pin the marketplace to its tag:

```
/plugin marketplace remove flagman
/plugin marketplace add makspost5/Flagman#v1.0.0
/plugin install flagman@flagman
```

```
/plugin uninstall flagman@flagman
```

## Commands

The agent runs these for you through the `/flagman:graph` skill; you rarely need them by hand.

```
fm [--root DIR] TASK COMMAND [key=value ...]
fm --version
```

`TASK` is a task folder path, or a folder name looked up in the current folder, its parents,
their `.tasks/` folders, and `--root`. When no folder has that name, `fm` looks in the same
`.tasks/` folders for a graph with that key (`SHOP-1`, upper or lower case); two graphs with the
same key are an error that names both folders.

| Command | Meaning |
|---|---|
| `init TITLE [lang=en\|ru] [due=YYYY-MM-DD] [link=LABEL\|HREF]` | create `taskgraph.js`; `lang` sets the stage names, default `en` |
| `import FILE.json` | replace the graph from a JSON file |
| `add ID TITLE [group= session= stage= status= after=A,B summary= wait= detail= file= link=]` | add an item |
| `start ID` | status `doing`; `start`, `next`, `done` and `ask` also take `summary=` |
| `next ID [status=]` | the next stage is finished; status `doing`, or `done` after the last stage |
| `done ID` | status `done`, last stage |
| `ask ID QUESTION` | status `wait-me` with the question for you |
| `set ID [stage= status= wait= summary= title= group= session= link= detail=]` | change an item, full control; `link=[LABEL\|]URL` adds a link (the task, the pull request), `link=-URL` removes it, `detail=` replaces the description |
| `rm ID` | remove an item (refused while something refers to it) |
| `dep ID +DEP -DEPID [note=]` | add or remove dependencies; `DEP` is `ID[@STAGE][:part]` |
| `sub ID TARGET` / `sub ID -` | link an item to a subgraph (a task folder next to this one, a hub graph URL or id) or unlink it; while linked, the item's status and stage are not set by hand |
| `group ID [title= estimate= frame=on\|off after=ID,ID]` | create or update a group; `frame=on` draws its items inside a frame (a wave of work), `after=` makes the wave wait until every item of those groups is done, `after=` with nothing waits for nobody |
| `extract GROUP [FOLDER] [--dry-run]` | move the items of a group to a graph of their own in a new folder next to this one (`TASK-GROUP` by default); one item linked to it stays. `--dry-run` only shows what changes: links to and from those items become links of the whole subgraph |
| `session ID [name= dir= note= queue=a,b]` | create or update a session; its state comes from its items |
| `conflict A B WHY` / `conflict A B -` | mark or clear a conflict between two items |
| `show [ID...]` | short summary: done, waiting on you, in progress, ready, blocked, sessions; with ids, those items (and their team hub journal entries) |
| `note ID KIND TEXT` | with a [team hub](#team-hub): a note to the hub journal about item `ID` (`-`: the whole graph); `KIND` is `decision`, `question`, `answer`, `handoff` or `blocker`. With the default `notes=agent-confirm` it is a draft until `note confirm N` (`note drop N` throws it away); `note` alone lists drafts and notes not sent |
| `log [n=20]` | the last `n` changes, oldest first: rev, time and the `ok:` message of each |
| `check` | validate the file (`ok` or a list of problems) |
| `open [--no-browser] [--local]` | open the graph: its hub page once it is published, else the page copied next to `taskgraph.js` (`--local`: always that page) |
| `config [KEY=VALUE]...` (without `TASK`) | show or change the [settings](docs/agents.md#settings) outside Claude Code |
| `skill DIR` (without `TASK`) | install the skill for [another agent](docs/agents.md), e.g. into `~/.agents/skills` |
| `--version` (or `version`, without `TASK`) | print the plugin version, `flagman X.Y.Z`; include it in bug reports |

Example:

```
fm SHOP-1 start P2
fm SHOP-1 next P2 summary="cart and checkout written"
fm SHOP-1 ask P2 "pick the payment provider"
```

`fm` is on PATH only inside Claude Code while the plugin is enabled. From your own terminal
run `bash <plugin>/bin/fm`, or `<plugin>\bin\fm.cmd` on Windows.

## How it works

<details>
<summary>The page</summary>

`fm open` writes `taskgraph.html` next to `taskgraph.js` and opens it from `file://`. The page
re-reads the data every few seconds, so it follows `fm` updates. After a plugin update the
next `fm` change also replaces that `taskgraph.html` with the new page; reload the tab to
pick it up.

The progress bar shows how many items are done and how many remain, and the row above it counts
the items by status (on a phone and in a window up to 500 px high the counts are only in the
panel that opens from the bar). Select the graph title
or the bar to see the breakdown by status, sessions and **Recent changes**
(the last 15, newest first). Select a conflict to see which items overlap and why.
Items with no frame, no dependencies and no active conflicts sit together under the graph, in
**Not linked**; the finished ones are folded there. A group with a frame (`fm TASK group W1 frame=on`)
is drawn around its items: the outline closes as they get done, and a frame that waits for another
one (`after=`) is dashed. The arrow in its corner folds it into one line; the browser remembers
that. An item's card shows its task and pull request
(links added with `fm TASK set ID link=URL`), its description, and **Copy for the agent**: a
text to start a session on that item with. A pull request on GitHub, GitLab, Bitbucket, Gitea or
Azure is told by its address, on another host by the label: `link=PR|URL`.
Cards open over the graph and keep your zoom and position. Press **Esc** to close a card.
Use the arrow buttons to switch direction. Press **F** for full screen, **+** or **−** to
zoom, and **0** or **Fit** to fit the graph (no smaller than 60%).

Query parameters:
`?lang=ru|en`, `?dir=lr|tb`, `?tab=graph|list`, `?poll=MS` (refresh interval, at least 200).

Open **User settings** in the toolbar to switch between Russian and English or manage
notifications. The standalone page remembers these choices in your browser.

While items wait on you, the tab title starts with their count, `(2) Task map SHOP-1 · Flagman`,
and the favicon gets a red badge. The **Notifications** button (off by default, remembered in the
browser) also shows a browser notification when an item starts waiting on you while the page is
not focused.

</details>

<details>
<summary>The reminder hook</summary>

The hook watches edits (`Edit`, `Write`, `MultiEdit`, Codex's `apply_patch`) of files named `status.md` or `plan.md`
(change the list with the `watch_files` setting).
When a session edits one inside a folder that has a `taskgraph.js` (found by walking up from
the file), the hook adds a short reminder to that session's context, once per user prompt.
If the edited path belongs to a session's `dir` in the graph, the reminder lists that
session's items and the exact commands; otherwise it is a neutral reminder:

```
Task graph SHOP-1, session 01 items: P2 code/doing, P3 -/todo. If a stage or status
changed, run: fm "<task folder>" start|next|done <id>, or ask <id> "<what you need from
the user>" (next = the next stage is finished; add status=review when it now waits on others;
anything else: set <id> stage= status=).
Otherwise ignore this.
```

A missing or broken graph makes the hook silent. Errors go to `hook-errors.log` in the plugin
data folder (`~/.flagman` if unset).

</details>

<details>
<summary>Data format</summary>

`taskgraph.js` assigns one JSON object to `window.TASKGRAPH`, so the page can load it with
`<script src>` from `file://`. Only `fm` writes it, atomically.

```
{ "version": 1, "lang": "en",
  "task": { "key", "title", "links": [{label, href}], "due", "updated", "rev" },
  "stages": ["plan", "code", ...],
  "groups": [{ "id", "title", "estimate", "frame"?: 1, "after"?: ["group id"] }],
  "sessions": [{ "id", "name", "dir", "note", "queue": [item ids] }],
  "items": [{ "id", "title", "group", "session", "stage", "status", "wait",
              "deps": [{ "id", "stage"?, "kind"?, "note" }],
              "summary", "details", "links", "files" }],
  "conflicts": [{ "a", "b", "why" }],
  "history": [{ "rev", "at", "msg" }] }
```

A group with `frame` is drawn as a frame around its items. With `after` it waits: its items
that are not started become `ready` only when every item of the frames it names is done (an
empty frame holds nobody).

`stage` is an index into `stages` (`-1` = not started); the last stage means done.
A session has no stored state: `fm show` and the page derive it from the session's items
(its `session` items and its `queue`): any waiting on you → `wait-me`, any in progress →
`doing`, all done → `done`, any in review → `review`, otherwise `todo`. A `state` field
written by older versions is ignored. `stages`
must hold at least 2 unique, non-empty names. Ids are strings; `import` converts numeric ids
to strings and stage names (in `items[].stage` and `deps[].stage`) to indexes, drops a
session `state`, and sets a missing `version` to 1. Run `fm TASK check` after importing a
hand-made file.

`history` holds the last 100 changes, oldest first: the rev a change made, its local time
(`YYYY-MM-DDTHH:MM:SS`) and its `ok:` message, cut to 200 characters. `fm` appends to it on
every change and keeps it across `import`; a graph from an older `fm` starts its history
with the next change.

</details>

## Compatibility

Graphs outlive plugin updates. 2.0 keeps what 1.x promised: a graph made with 1.x needs no
change. Within 2.x:

- **Data:** `taskgraph.js` with `"version": 1` stays readable and writable by every 2.x
  release, as it was by every 1.x one. New fields may appear, and they are optional: an older
  graph needs no change.
- **Commands:** the `fm` commands and `key=value` arguments listed under [Commands](#commands),
  and the settings under [Configuration](#configuration), keep working. New ones may be added.
- **The hub:** a 2.x `fm` works with a 2.x hub, whichever of the two is newer; a graph that
  uses something an older hub does not take is refused by it, and `fm` then stops sending that
  graph and says to update the hub. The protocol between them changes only by the rules in
  [its Versioning section](docs/hub/protocol.md#versioning).
- **Breaking changes** come only in 3.0, with a migration path. `fm TASK check` names what to
  change; a graph in a newer format than your `fm` reads is reported and left untouched
  (`format version 2 is newer than this fm reads (1); update the plugin`).

Not covered: the page's HTML, CSS and layout, the wording of the hook reminder, of `fm show`
and `fm log` output and of the `history` messages, and anything under `plugin/scripts/` used
directly rather than through `fm`.

## Contributing

Run the tests with `python -m unittest discover -s tests -t . -v`. How to try the plugin from
a local checkout, the code style and the Windows notes are in [CONTRIBUTING.md](CONTRIBUTING.md).
Report vulnerabilities privately: see [SECURITY.md](SECURITY.md). What changed in each release
is in [CHANGELOG.md](CHANGELOG.md).

## Brand

The mark: `docs/brand/flagman-mark.svg` for light backgrounds and
`docs/brand/flagman-mark-sticker.svg` (with a white outline) for dark ones. The banner and
the mascot are in the same folder.

## License

[MIT](LICENSE)
