# Flagman in Codex and other agents

Flagman is made of a command, `fm`, a local page and an optional [team hub](../README.md#team-hub).
None of them depends on the agent. What differs is how the agent learns about them:

| | Skill | Reminders after edits, the hub line on a prompt | `fm` on PATH | Settings |
|---|---|---|---|---|
| Claude Code | plugin | yes | yes | asked for by the plugin |
| Codex | plugin | yes, after you trust the hooks | no, the skill knows the path | `fm config` |
| OpenCode, Gemini CLI and others that read `.agents/skills` | `fm skill` | no | no, the skill knows the path | `fm config` |

All of them need Python 3.9+. Sessions of different agents can work on one graph.

## Codex

```
codex plugin marketplace add makspost5/Flagman
codex plugin add flagman@flagman
```

Start `codex`, open `/hooks` and trust Flagman's three hooks. Codex asks each person to do this,
and again after an update that changes the hooks or their scripts; until then it skips them,
so there are no reminders and no hub line. Then ask:

```
$flagman:graph create a graph for this task
```

On Windows Flagman does not need Git Bash in Codex: the hooks and `fm` run through
`hook.cmd` and `fm.cmd`.

The offer to create a graph comes from plan files (`plan.md` and the like). Codex's own
to-do list counts too when it is turned on (`[tools.update_plan]`, `enabled = true` in
`~/.codex/config.toml`).

### The sandbox

By default Codex runs commands in a sandbox that writes only to the session's folder and has no
network. What this means for Flagman:

- **The graph**: works, when the task folder is inside the folder the session started in.
  Otherwise `fm` says `cannot write in ...`; add the folder in `~/.codex/config.toml`:

  ```toml
  [sandbox_workspace_write]
  writable_roots = ["/home/you/tasks"]
  ```

- **A published graph**: `fm` saves the change and prints a note. The hooks run outside the
  sandbox and send it to the hub when the turn ends.
- **Subgraphs**: an item linked to a task folder next to this one follows it inside the sandbox.
  `fm TASK sub ID TARGET` with a hub graph id or link asks the hub whether it has that graph;
  without the network or `~/.flagman` it links the item anyway and says the graph was not
  checked. Approve it outside the sandbox to have it checked. The status of an item linked to a
  hub graph comes from the hub, so in the sandbox it changes when the hooks next sync the graph
  at the end of a turn.
- **`fm hub ...`, `fm TASK note ...`, `fm config KEY=VALUE`, and `fm TASK extract` of a published
  graph**: need the network or files in your home folder. On Windows so does `fm TASK show` for
  people's notes from the hub: the sandbox cannot read `~/.flagman` there. Codex asks you to
  approve running them outside the sandbox, or run them in your own terminal.

- **`fm hub install` and `fm hub start`** start the local hub, a program that must outlive the
  command, and Codex ends what its commands start, even outside the sandbox: run them in your own
  terminal. `fm hub open` and the rest work in Codex once the hub runs (approve them outside the
  sandbox); inside a command `fm` does not start a stopped local hub, the hooks do.

You need not open the network or `~/.flagman` to the sandbox: that folder holds your hub token.

## OpenCode, Gemini CLI and others

Clone the repository to a place where it can stay, and install the skill from it:

```bash
git clone https://github.com/makspost5/Flagman.git
bash Flagman/plugin/bin/fm skill ~/.agents/skills
```

On Windows: `Flagman\plugin\bin\fm.cmd skill ~/.agents/skills`.

This writes `~/.agents/skills/flagman-graph/SKILL.md` with the full path to this copy of `fm`.
For one project only, give its `.agents/skills` instead of the one in your home folder; the file
holds a path on your machine, so do not commit it. After `git pull` run the command again.

Then ask the agent to create a graph for the task.

There are no hooks here, so nobody reminds the session to update the graph, offers to create one
or tells it about answers on the hub. Put the [recommended lines](../README.md#recommended-add-to-your-claudemd)
into your `AGENTS.md` (name the skill `flagman-graph` there), and ask the session to run
`fm TASK show` when an answer came.

Codex reads `~/.agents/skills` as well: with the plugin installed it then shows two skills that do the
same.

## Settings

Claude Code asks for the [settings](../README.md#configuration) itself. For the other agents:

```
fm config                                  show them
fm config lang=ru tasks_dir=~/work/tasks   change
fm config lang=                            back to the default
```

They are stored in `~/.flagman.json`. Where the plugin's own setting is filled in, as in
Claude Code, it wins.
