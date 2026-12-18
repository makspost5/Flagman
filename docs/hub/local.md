# A local hub for yourself

The hub can run on your own computer for you alone: no Docker, no identity provider, no admin
rights. `fm` installs it, starts it when it needs it, and signs you in to it. For a hub your
team shares, see [Install the hub](install.md).

## Install

In a Claude Code session type `/flagman:setup`, or run:

```
fm hub install --local
```

`fm`:

1. downloads the hub of the plugin's version from the
   [GitHub release](https://github.com/makspost5/Flagman/releases) for your machine
   (`windows_amd64`, `linux_amd64`, `linux_arm64`, `darwin_arm64`);
2. checks the signature of the release's `SHA256SUMS` with the Flagman release key that ships
   with the plugin, and the archive against `SHA256SUMS`. If either does not match, it installs
   nothing ([Hub releases](releases.md) has the same check with openssl);
3. puts the hub in `~/.flagman/hub` and starts it on `127.0.0.1:8780` (or the next free port;
   `--port N` picks one);
4. signs `fm` in to it with the owner's key and turns the hub on in `~/.flagman/config.json`.

Then `fm hub open` opens the hub's pages in your browser, signed in. The link it prints works once,
for 2 minutes; run it again for a new one.

Without network access, download the archive for your machine with `SHA256SUMS` and
`SHA256SUMS.sig` of the same release (or the offline bundle), put them in one folder and run
`fm hub install --local --from PATH/TO/ARCHIVE`. `--release X.Y.Z` installs another release
than the plugin's version.

If `fm` is already set up for another hub, `install --local` stops and says so: the graphs you
published there stay there. `--switch` moves `fm` to the local hub anyway.

Intel Macs have no hub binary in the release: build the hub from source
([hub/README.md](../../hub/README.md#run)) or run it in Docker.

## Every day

| Command | Does |
|---|---|
| `fm hub open [--print]` | open the hub's pages signed in (`--print`: only print the link) |
| `fm hub status` | whether the local hub runs, its address, version and data folder, and the sync state |
| `fm hub start` / `fm hub stop` | start or stop the hub |
| `fm hub install --local` | update the hub to the plugin's version: a backup of the database first, then the new binary; the data and the port stay |
| `fm hub install --local --new-key` | make a new owner key; every sign-in made with the old one ends |
| `fm hub uninstall [--purge]` | stop and remove the hub; its data stays unless `--purge` (asks first; `--yes` skips the question) |
| `fm hub backup [PATH]` / `fm hub restore FILE` | copy the database / put a copy back ([below](#backup-and-restore)) |

Nothing starts the hub with the computer. When `fm` needs the hub (a sync, `publish`, `open`)
and finds it stopped, it starts it. Inside a command in Codex it does not: Codex ends what its
commands start, so the hooks start it instead, and `fm hub install` and `fm hub start` go in
your own terminal.

## What is where

```
~/.flagman/hub/
  bin/flagman-hub        the hub (flagman-hub.exe on Windows)
  hub.env                its settings, written by fm hub install
  data/hub.db            the database: graphs, journals, notes, history
  data/local-owner.key   the owner's key
  data/backups/          the backups made before each update
  hub.log, hub.pid       the hub's log and process id
```

## Backup and restore

```
fm hub backup                      # into ~/.flagman/hub/data/backups, as hub-<UTC time>.db
fm hub backup D:/backups           # into an existing folder, or to a file name
fm hub restore D:/backups/hub-20261218-101500.db
```

`fm hub backup` copies the database whether the hub runs or not. The copy is checked and is
whole once it has its name; it never overwrites a file. It holds everything the hub knows,
including the notes and the journal, so keep it as you keep your other files, and keep one
off this disk.

`fm hub restore FILE` asks first (`--yes` skips the question), stops the hub, puts the copy in
place of the database and starts the hub again. The database it replaced stays next to it as
`data/hub.db.before-restore-<time>`; remove it once the restored hub works. If the copy is not
a hub database, or is of a newer hub, nothing changes and the hub starts again on what it had.

The graphs of this machine that are in the copy are synced with the local hub afterwards, and
changes made to them since the copy was taken go up with the next sync. A graph published here
after the copy was taken is not in it: `fm hub restore` names it, and `fm hub publish TASK`
publishes it again.

### Moving from a Docker hub

A backup of a hub you ran in Docker (or of any hub where you published your graphs) goes into
the local hub the same way:

```
docker compose exec hub /flagman-hub backup /backups/hub-move.db
fm hub install --local --switch
fm hub restore backups/hub-move.db
```

In Git Bash put `MSYS_NO_PATHCONV=1` before `docker compose exec`. The graphs of this machine
that are in the copy become yours on the local hub (the local owner is another person to the
hub than the one you signed in as there), and `fm` syncs them with the local hub instead of the
old one; their journals, notes and history come along, with the old author names. Graphs other
people published stay theirs. Once the local hub works, stop the Docker hub.

## How it is protected

The hub runs in its [local mode](../../hub/README.md#local-mode):

- it listens on `127.0.0.1` only and refuses to start with any setting that would let another
  machine in;
- it answers only requests addressed to `127.0.0.1:PORT`, so a web page that points its own
  name at your computer gets nothing;
- you are its only person, the owner, and you prove it with the key in `data/local-owner.key`,
  which only your user can read.

The key does not protect the hub from programs that run as your user: they can read the key as
they can read your other files.

## Moving to a team hub

A team hub is a separate server. `fm hub install --team URL` and `! fm hub login URL` move `fm`
to it. The graphs stay published on the local hub, with their journals; moving them to the team
hub is not part of 2.0.
