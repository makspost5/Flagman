---
name: migrate
description: "Перенос графов в хаб: перенеси графы, переезд с 1.0 на 2.0, опубликуй все графы. Move local task graphs to the team hub: publish every graph found on this machine in one go (moving from Flagman 1.0 to 2.0)."
---

Command: `fm` (on PATH in Bash and PowerShell; on Windows PowerShell runs `bin/fm.cmd`). Never prefix it with `bash` in PowerShell (that is WSL there). If `fm` is not found: Bash `bash "${CLAUDE_PLUGIN_ROOT}/bin/fm"`, PowerShell `& "${CLAUDE_PLUGIN_ROOT}/bin/fm.cmd"`; if the path here starts with a `$` variable instead of a folder, the plugin folder is two levels above the folder of this SKILL.md (`../../bin/fm`). Use that form everywhere below. In Codex on Windows always use `fm.cmd`: Git Bash does not start in its sandbox.

`fm hub migrate [DIR...] [--dry-run]` finds every task graph (a folder with `taskgraph.js`, nested ones too) under the folders given, or under the tasks folder from the settings and the current folder (not when that is the home folder or a drive root), and publishes the ones the hub does not have yet. A second run skips what is already there, so it continues where an earlier run stopped.

1. Run `fm hub status`. If the hub is off and the person has no hub yet, offer `/flagman:setup` (a hub for themselves on this machine, or their team's). If nobody is signed in to a team hub, ask the person to sign in themselves by typing `! fm hub login URL` here (their hub's URL; with the full path to `fm` where `fm` alone is not found, or in their own terminal). Never run `fm hub login` yourself, and never ask for, print or pass a token.
2. Find out where their tasks live: if the settings have no tasks folder (`fm config`) and the current folder is not where they keep their repositories, ask which folders to search. Then run `fm hub migrate DIR... --dry-run` and show the person the list it prints: what would be published, what is already on the hub, what is skipped and why.
3. Run `fm hub migrate DIR...` without `--dry-run` only after the person says yes to that list in this conversation.
4. Show the result with the links. For a graph skipped because a field looks like a secret, name the field and offer to change that text, then run the command again; never work around the check. For `published on` another hub, a version conflict, an earlier publish that got no answer, or a graph gone from the hub, tell the person and leave it: never unpublish. Never use `--overwrite` on their behalf. For `not sent`, run the same command again once the hub answers.
5. In an agent with a sandbox (Codex), run `fm hub status` and `fm hub migrate` with approval to leave the sandbox: they need the network and `~/.flagman`.
