---
name: setup
description: "Хаб Flagman: настрой хаб, локальный хаб, поставь хаб, подключись к хабу команды, открой хаб в браузере. Flagman hub: set up the hub, install a local hub for yourself on this machine (no Docker) or connect to your team's hub."
---

Command: `fm` (on PATH in Bash and PowerShell; on Windows PowerShell runs `bin/fm.cmd`). Never prefix it with `bash` in PowerShell (that is WSL there). If `fm` is not found: Bash `bash "${CLAUDE_PLUGIN_ROOT}/bin/fm"`, PowerShell `& "${CLAUDE_PLUGIN_ROOT}/bin/fm.cmd"`; if the path here starts with a `$` variable instead of a folder, the plugin folder is two levels above the folder of this SKILL.md (`../../bin/fm`). Use that form everywhere below. In Codex on Windows always use `fm.cmd`: Git Bash does not start in its sandbox.

`fm hub install --local` downloads the Flagman hub of the plugin's version, checks the release's signature, and runs it on this machine only (127.0.0.1), with no Docker and no admin rights; `fm` signs in to it by itself. `fm hub install --team URL` sets `fm` up for the team's hub instead.

1. Run `fm hub status`. If it shows a hub that answers and someone signed in, tell the person and stop, unless they want to change it.
2. Ask the person, in one short question, whether the hub is for themselves on this machine or is their team's server. Do not decide for them.
3. For themselves: run `fm hub install --local`. If it says `fm` is set up for another hub, tell the person that the graphs published there stay there, and add `--switch` only after they say yes. If port 8780 is taken it picks the next free one; use `--port N` only when the person names a port. If the signature check fails, tell the person what it printed and stop: never install a binary any other way.
4. Then run `fm hub open --print` and give the person the link: it signs their browser in once, within 2 minutes. Later they get a new one the same way; `fm` starts a stopped hub by itself when it needs it, or with `fm hub start`.
5. For the team's server: ask for its URL, run `fm hub install --team URL`, then ask the person to sign in themselves by typing `! fm hub login URL` here (with the full path to `fm` where `fm` alone is not found, or in their own terminal). Never run `fm hub login` yourself for a team hub, and never ask for, print or pass a token.
6. If there are task graphs on this machine from Flagman 1.0, offer `/flagman:migrate` to publish them.
7. In Codex, do not run `fm hub install` or `fm hub start`: Codex ends what its commands start, even outside the sandbox, and `fm` refuses there. Ask the person to run `fm hub install --local` (or `fm hub start`) in their own terminal; once the hub runs, run `fm hub open --print` and `fm hub status` with approval to leave the sandbox (they need the network and `~/.flagman`).

`fm hub stop` stops the local hub; `fm hub uninstall` removes it and keeps its data. `fm hub backup [PATH]` copies the hub's database; `fm hub restore FILE` puts a copy back (for a copy of a Docker hub add `--from` and that hub's URL from `fm hub status`) and replaces what the hub holds now: run it only when the person asked for that restore in this conversation, and then with `--yes`. Never run `fm hub uninstall --purge` (it deletes the hub's data: graphs' journals and notes) unless the person asked for exactly that in this conversation. Never start the hub on another address, and never edit `hub.env` or the files in `~/.flagman/hub` by hand: run `fm hub install --local` again to change the port or update the hub.
