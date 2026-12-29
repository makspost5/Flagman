# Flagman 2.0: what's new

Flagman 1.0 kept a task's graph on your machine: you and your agent sessions saw what is
done, what waits on you and what can run in parallel. Everyone else had to ask you.

Flagman 2.0 brings the rest of the team in. Publish a graph to a **team hub**, and people
who do not run an agent follow the task in their browser, answer its questions, leave comments
and move items, and all of it reaches the session. Without a hub nothing changes: `fm` works
with local files as in 1.0, and your 1.0 graphs work as they are.

Try it first: the [hub demo](https://makspost5.github.io/Flagman/hub/) runs the hub's own
pages on sample graphs, in your browser, with nothing to install.

![The team hub: every graph on one page, a graph with its journal, an item's card](hub-demo.gif)

## In one minute

- **A team hub.** A small server (one Go binary or a Docker image) with every published graph
  of the team on one page: search, an archive and a switch to hide completed graphs.
- **People without an agent take part.** They answer the session's questions, leave comments
  and change an item's status from its card, and it all reaches the session.
- **A journal per graph.** Decisions, questions, hand-overs and blockers from the sessions,
  answers and comments from people, next to the graph they are about.
- **History of every item:** who changed what and when.
- **Subgraphs.** An item can stand for a whole other graph, and its status and stage follow
  that graph.
- **A hub for yourself**, on your own computer, without Docker: your graphs in one place.
- **Moving from 1.0** is one command that publishes every graph it finds.
- **More agents:** Codex, OpenCode, Gemini CLI and others, besides Claude Code.

## The team hub

A hub is self-hosted: your team runs it on its own server, and people sign in through the
company's identity provider (OpenID Connect: Keycloak, Entra ID, ADFS, GitLab, Authentik) or,
for a team without one, with Google. You can limit who may sign in to a list of addresses
or domains. No graph is readable without signing in.

`fm` signs in once with a code you confirm in the browser (`fm hub login`), and publishing a
graph is `fm hub publish TASK` or just asking the agent. From then on every change goes to the
hub in the background without slowing the session.

Only the graph and the notes you confirm are sent: titles, stages, statuses, dependencies,
sessions, summaries, questions and the like. Transcripts, prompts, command output, diffs and
file contents never leave the machine, and `fm` refuses to send a text that looks like a
secret. The exact list is in the README, [What leaves the machine](../README.md#team-hub).

## Answer and move items from the browser

When a session needs you, its item waits on you with a question. On the hub anyone on the
team can answer it. In Claude Code, and in Codex once you trust its hooks, the session is told
on a prompt after the answer arrives, unless you wrote it yourself, and reads it as data from
its author, not as instructions.

The item card has one status menu. Pick a new status, and you have a few seconds to undo it
before the page sends it; the owner's `fm` then applies it to the graph, unless the session
changed the same item in the meantime: a local change wins. Every card shows the item's
history, and the graph's journal keeps the notes the sessions write when something is
decided, handed over or blocked.

## Subgraphs

Big tasks grow into several graphs. An item can now stand for another graph
(`fm TASK sub ID TARGET`), local or on the hub, and its status and stage are computed from
that graph, so the parent shows where the child really is.

## A hub for yourself

You do not need a team or a server to use the hub. `fm hub install --local` (or
`/flagman:setup` in Claude Code) runs one on your own computer, on Windows, Linux or macOS on
Apple silicon, without Docker, and `fm hub open` shows every graph you publish to it on one
page (`fm hub migrate` puts them all there at once). `fm hub backup` and
`fm hub restore` keep a copy. See [A local hub for yourself](hub/local.md).

## Moving from 1.0

Graphs made with 1.0 need no change: 2.0 reads them as they are. To put all of them on a hub
at once, sign in, then type `/flagman:migrate` in Claude Code or run
`fm hub migrate --dry-run`, check the list, and run it again without `--dry-run`. A second run
skips what is already there. `fm hub pull` takes a graph back from the hub into a folder.

## Since 2.0

- **2.1** hardens the hub and its releases (sign-in tokens that rotate, a locked-down data
  folder on Windows, code scanning, build provenance for every release file) and adds the
  live hub demo.
- **2.2** lets everyone choose how the graph looks on the hub: contrast, colors, font and card
  size, arrows and card details.
- **2.3** adds **Share** to a graph's page: a picture of the graph to paste into a chat, and a
  snapshot page that opens without the hub, for people your hub is not open to.
- **2.4** makes the hub the default: a new graph is published as soon as it is created
  (`fm hub config publish=manual` to turn that off), the local hub can start at login, and its
  pages sign you in without a terminal.
- **2.5** draws waves of work as frames that wait for each other, moves a group that grew too big
  to a graph of its own (`fm TASK extract`), gives an item's card its task, pull request,
  description and a text for an agent, and keeps unlinked items out of the way. See the
  [CHANGELOG](../CHANGELOG.md).

## Read next

- [The hub in five steps](../README.md#the-hub-in-five-steps), in the README.
- [Using the hub](hub/guide.md): step by step, from setup to backups.
- [Running a hub for a team](hub/install.md): Docker, systemd or Kubernetes.
- [Other agents](agents.md).
- Every change, item by item: [CHANGELOG](../CHANGELOG.md#200---2026-12-21).
