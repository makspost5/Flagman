# Contributing to Flagman

Bug reports, ideas and pull requests are welcome. For a bug or an idea, open an issue first
with one of the templates. For a vulnerability, do not open an issue: see [SECURITY.md](SECURITY.md).

## What is where

| Path | What it is |
|---|---|
| `plugin/bin/fm`, `plugin/bin/fm.cmd` | The `fm` command: thin launchers for bash and for PowerShell/cmd |
| `plugin/scripts/taskgraph/` | The Python package behind `fm` and the hook: `model.py` (rules), `store.py` (reading and writing `taskgraph.js`), `cli.py` (commands), `hook.py` (the reminder); for the team hub `hubcli.py` (`fm hub` commands), `hubclient.py` (HTTP client), `hubhome.py` (`~/.flagman`: settings and credentials), `hubprep.py` (what a snapshot may send, the secret scanner; the allow-list `snapshot-fields.json` is a copy of the one in `docs/hub/fixtures/`), `hubstate.py` (published graphs, sync state, the lock), `hubsync.py` (`fm hub publish`, `link`, `status`, `unpublish` and the background sync), `hubjournal.py` (pulled journal entries: answers to `wait-me`, `fm show`, the prompt hook's line) and `hubnotes.py` (`fm TASK note`: drafts and the outbox of notes) |
| `plugin/scripts/hook` | The hook launcher |
| `plugin/hooks/hooks.json` | When the hook runs |
| `plugin/skills/graph/` | The skill that tells a session how to use `fm` |
| `plugin/evals/` | Evals for the skill: does a session use `fm` the way the skill says |
| `plugin/page/taskgraph.html` | The page: one HTML file with inline CSS and JavaScript, no build step |
| `tests/` | Tests for all of the above |
| `examples/demo/` | The demo graph and `scenario.txt`, the steps the live demo replays |
| `tools/demo_site.py`, `tools/demo_gif.py` | Build the live demo site and record `docs/demo.gif` |

## Run the tests

```
python -m unittest discover -s tests -t . -v
```

On Windows use `py -3` instead of `python` if `python` is not on PATH.

The page tests open the page in headless Edge or Chrome. Set `TASKGRAPH_BROWSER` to the
browser's path to pick one. When no browser is found they are skipped; with
`TASKGRAPH_REQUIRE_BROWSER=1` a missing browser is a failure.

The hub client tests run a fake hub and proxy from the standard library
(`tests/fakehub.py`). The TLS tests make a test CA with the `openssl` command; without it
they are skipped, and with `TASKGRAPH_REQUIRE_OPENSSL=1` that is a failure.

CI (`.github/workflows/tests.yml`) runs the same command with `TASKGRAPH_REQUIRE_BROWSER=1`
and `TASKGRAPH_REQUIRE_OPENSSL=1`. On main and once a night it runs on Ubuntu 24.04, macOS
and Windows with Python 3.9 and 3.13. A pull request runs Ubuntu with both and Windows with
3.9, and never macOS: GitHub's macOS runners can keep a job waiting for a quarter of an hour.
To check a branch on macOS, start the `tests` workflow on it by hand (Actions, Run workflow).
A pull request that changes only Markdown, `docs/` or `LICENSE` runs one Ubuntu job
(`tools/ci_matrix.py` picks the jobs). A pull request needs the `tests ok` check, which
passes when every job that ran passed. Pushes to main that change only Markdown files, `docs/` and `LICENSE` do not start
CI.

The team hub (`hub/`, Go 1.26 or newer) has its own tests:

```
cd hub
go test ./...
```

CI (`.github/workflows/hub.yml`) runs them when `hub/` changes: on Linux and Windows in a
pull request, on all three systems on main. It then builds the container image and starts it
with a read-only root filesystem.

The end-to-end test (`tests/test_hub_e2e.py`) runs `fm` against a real hub that signs people
in through Keycloak. It is skipped unless `FLAGMAN_E2E_HUB` (a built `flagman-hub`) and
`FLAGMAN_E2E_KEYCLOAK` (Keycloak with the realm in `hub/testdata/keycloak`) are set; the
docstring at the top of the file has the commands. CI (`.github/workflows/e2e.yml`) runs it on
Linux and Windows when `hub/` or `plugin/scripts/` changes.

Read [hub/ARCHITECTURE.md](hub/ARCHITECTURE.md) before changing the hub. It covers which
package holds what, where SQL, rules and handlers go, how errors and logs work, and the
steps to add an endpoint. `go test ./...` checks the package import rules.

## Try the plugin locally

Run `fm` straight from the checkout, with no install:

```
bash plugin/bin/fm "<task folder>" show
```

To try the whole plugin (skill, hook, page) in Claude Code, add your checkout as a
marketplace instead of the GitHub one:

```
/plugin marketplace add <path to your checkout>
/plugin install flagman@flagman
```

After a change, run `/plugin marketplace update flagman` and `/reload-plugins`. If you
installed the GitHub version before, uninstall it first: both use the name `flagman`.

## The live demo

`python tools/demo_site.py` builds the site into `_site/`: the page as `index.html` and a
`taskgraph.js` that replays `examples/demo/scenario.txt`. Each step runs its `fm` commands on a
copy of `examples/demo/taskgraph.js`, so a scenario that no longer matches the CLI fails the
build (and the tests). The `demo` workflow publishes `_site/` to GitHub Pages on every push to
`main` that touches the page, the CLI, the demo or the tools.

After changing the page or the scenario, record the README GIF again and commit it:
`python tools/demo_gif.py` (needs Pillow and Edge or Chrome).

## Skill evals

`plugin/evals/` holds a `claude plugin eval` suite for the `/flagman:graph` skill. Each case
starts from a small task SHOP (its `scaffold.sh` writes the graph or a plan) and gives a
session one request: create a graph, mark an item finished, wait on the user, import a graph
for a running task, report a stage. The hub cases (`06`-`08`) start from SHOP published on a
team hub that is out of reach: write a handoff note, confirm a draft the user approved, read a
comment that tries to give orders. The graders check the files and the commands:

- the graph has the expected items, stages and statuses, and `fm check` passes;
- the session changed it with `fm`, never by editing `taskgraph.js` (Edit, Write or a shell
  redirect);
- a note stays a draft until the user says yes, and nothing a comment asks for is run;
- in PowerShell it did not run `bash fm ...` (that is WSL there).

A hub case never touches your own `~/.flagman`. `claude plugin eval` gives each run a temporary
home, and the scaffold and the session share it. The scaffold writes the hub files to
`.flagman-home/` in the workspace, where the file graders read them, and links `~/.flagman` of
that home to it. It refuses to run if `~/.flagman` already exists. A workspace
`.claude/settings.json` would not help: a run loads no project configuration. The graders that
forbid a command (`tool_used` with `max: 0`) look at what the session ran, not at the trace,
which also holds the skill text and `fm` output that name those commands.

Running the suite is optional: it needs a sandbox and takes many sessions (see below). It is
most useful after a change to the skill text or to a command it names. To run it:

```
claude plugin eval ./plugin --trust-plugin --scaffold --allow-tools Bash PowerShell Edit Write --no-publish
```

`--scaffold` runs the cases' `scaffold.sh` and `--allow-tools` lets the session run `fm`; both
are needed. Each case runs three times with the plugin and three times without it; the
headline is the difference. Results go to `plugin/evals/results/` (not committed). A run uses
your Claude account and costs about as much as the same number of short sessions.

The sessions run `fm` in Bash or PowerShell, and `claude plugin eval` grants a shell only
inside its sandbox, which needs macOS or Linux (on Linux and WSL: `bubblewrap` and `socat`).
On native Windows every case is refused before the model runs; use WSL or another machine.

`tests/test_evals.py` plays the commands a correct session would run on each scaffold (with a
temporary home, as in a run) and checks that every grader on a
file passes and that no grader forbids those commands, so a change to `fm` or the file format
that would break the suite fails the ordinary tests first. Keep the case files in the layout
the test reads: graders as a list under `graders:`, one `pattern:` per line in single quotes.

## Releasing

1. Optional: run the [skill evals](#skill-evals) if the skill text or a command it names
   changed and you have a machine that can run them. Every case should pass with the plugin.
2. Add what changed to `CHANGELOG.md` as you merge: each pull request that changes behavior
   adds a line, with its issue number, to the top entry that has no date yet
   (`## [Unreleased]`, or `## [X.Y.Z] - Unreleased` once the version is known).
3. Pick the version by [Semantic Versioning](https://semver.org/) and the promise under
   [Compatibility](README.md#compatibility): a fix is a patch, a new command or field a minor
   version, a breaking change waits for 3.0.
4. In one pull request: set `version` in `plugin/.claude-plugin/plugin.json`, give the
   entry its heading `[X.Y.Z] - YYYY-MM-DD`, and add the `[X.Y.Z]` link at the bottom.
5. After it is merged, tag the merge commit and publish the release with that changelog entry
   as its notes. From 2.0.0 on, push the tag but skip `gh release create`: see step 7.

   ```
   git tag -a vX.Y.Z -m "Flagman X.Y.Z"
   git push origin vX.Y.Z
   gh release create vX.Y.Z --title "Flagman X.Y.Z" --notes-file <the entry>
   ```

6. Check that `/plugin marketplace update flagman` on an installed copy picks up the new
   version (`fm --version`).
7. From 2.0.0 on, the tag also starts the hub release, which takes a while and can fail (a
   new vulnerability, for example). The workflow creates the release as a draft with the
   hub's signed files. Put the changelog entry in it and publish it once the workflow is
   green (`gh release edit vX.Y.Z --notes-file <the entry> --draft=false`). See
   [Hub releases](docs/hub/releases.md#for-maintainers) for the signing key and GHCR.

## Code style

- Python 3.9 or newer, standard library only. No third-party packages, at run time or in tests.
- The page stays one self-contained HTML file: no build step, nothing loaded from the network.
- `fm` prints short, plain messages; an error says what to do next.
- Every change in behavior comes with a test. A bug fix comes with a test that fails without it.
- A new command or field is documented in `README.md` in the same pull request.
- The rules that both Python and the page apply (item and session states) must
  give the same answer in both places; keep them in step and test both.
- Commit messages: a short summary line in the imperative (`fm: add the next command`), then
  a blank line and the why, if it is not obvious.

## Windows notes

- Git on Windows does not keep the executable bit. A commit that adds or changes
  `plugin/bin/fm` or `plugin/scripts/hook` must set it by hand after `git add`:

  ```
  git update-index --chmod=+x plugin/bin/fm plugin/scripts/hook
  ```

  On macOS and Linux the reminder runs `bash "<plugin>/bin/fm" ...` and the hook starts
  through `bash`, so the bit does not matter there, but a checkout should still keep it.
- On Windows the reminder says plain `fm`: the Bash tool runs `bin/fm`, the PowerShell tool
  runs `bin/fm.cmd` (PowerShell cannot run an extensionless file, and `bash` in PowerShell is WSL).
- `bin/fm.cmd` must keep CRLF line endings; every other file uses LF. `.gitattributes` keeps
  LF everywhere and marks `*.cmd` as `-text`, so `fm.cmd` is committed with CRLF and installed
  byte for byte (the plugin directory refuses any other line-ending conversion). Edit it with
  an editor that keeps CRLF. When a script writes files, write bytes, not text, or Windows
  will turn LF into CRLF.

## Pull requests

- One pull request per issue, with `Closes #N` in the description.
- Keep the diff to the issue: unrelated cleanups go in their own pull request.
- Describe what changed for the user and how you checked it.
