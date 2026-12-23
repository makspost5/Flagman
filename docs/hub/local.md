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
4. signs `fm` in to it with the owner's key and turns the hub on in `~/.flagman/config.json`;
5. asks whether the hub should start when you log in to the computer ([below](#start-at-login)).

Then `fm hub open` opens the hub's pages in your browser, signed in. The link it prints works once,
for 2 minutes; run it again for a new one. Bookmark the page: later you need no terminal
([below](#sign-in-in-the-browser)).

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
| `fm hub autostart [on\|off]` | start the hub when you log in to the computer, or stop doing so; without an argument: whether it does |
| `fm hub install --local` | update the hub to the plugin's version: a backup of the database first when the hub runs (when it is stopped, run `fm hub backup` first), then the new binary; the data and the port stay |
| `fm hub install --local --new-key` | make a new owner key; every sign-in made with the old one ends |
| `fm hub uninstall [--purge]` | stop and remove the hub; its data stays unless `--purge` (asks first; `--yes` skips the question) |
| `fm hub backup [PATH]` / `fm hub restore FILE [--from URL]` | copy the database / put a copy back ([below](#backup-and-restore)) |

When `fm` needs the hub (a sync, `publish`, `open`) and finds it stopped, it starts it. Inside a
command in Codex it does not: Codex ends what its commands start, so the hooks start it instead,
and `fm hub install` and `fm hub start` go in your own terminal.

## Start at login

Shutting the computer down stops the hub, and after that a bookmark of its pages opens only once
something started the hub again. With autostart on, the hub starts when you log in.

It is off until you say yes. `fm hub install --local` asks in a terminal (Enter means no);
`--autostart` and `--no-autostart` answer in advance. Without a terminal nothing is turned on, and
`fm` prints the command that does it. While you have not decided, an agent asks you too: once
after each update of the plugin. `fm` remembers a yes or a no and does not ask again; updating the
hub keeps it. `fm hub autostart on` and `off` change it, and `fm hub status` shows it.

It needs no admin rights and opens no window. What `fm` sets, and `off` and `fm hub uninstall`
remove:

| System | Entry |
|---|---|
| Windows | `FlagmanHub` in `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, which runs `~/.flagman/hub/autostart.pyw` with your Python |
| macOS | `~/Library/LaunchAgents/io.github.makspost5.flagman-hub.plist`, which runs `~/.flagman/hub/autostart.sh` |
| Linux | the systemd user service `flagman-hub.service` in `~/.config/systemd/user`, which runs the same script |

If you turn the entry off in the system's own settings (Settings > Apps > Startup on Windows,
`systemctl --user disable flagman-hub` on Linux), `fm hub status` says so and an update leaves it
off. On macOS `fm` asks launchd; it may not know of a switch turned off in Login Items.

On Windows, if you move or remove the Python that `fm` used, `fm hub status` says that autostart is
broken; `fm hub autostart on` sets it again. Python from the Microsoft Store cannot add startup
entries: `fm` says so and changes nothing.

## Sign in in the browser

A browser stays signed in for 90 days after you last used the hub in it. If you signed out, or use
another browser, press **Sign in** on the hub's page: the hub opens a tab in your default browser
that asks whether to sign it in. Say yes there and you get the page you wanted. The tab where you
pressed the button can be closed. If a tab asks and you did not press anything, close it.

The button always opens the default browser. To sign in another one, run `fm hub open --print` and
open the link there. If no browser opens, `fm hub open` in a terminal does the same. On Linux the
hub needs a desktop session and `xdg-open`, and hands the browser a file in `~/.flagman`: a browser
installed as a snap (Firefox on Ubuntu) may refuse it, and if your `.html` files open in an editor,
so does this one. Use `fm hub open` there.

## What is where

```
~/.flagman/hub/
  bin/flagman-hub        the hub (flagman-hub.exe on Windows)
  hub.env                its settings, written by fm hub install
  data/hub.db            the database: graphs, journals, notes, history
  data/local-owner.key   the owner's key
  data/backups/          the backups made before each update
  data/signin-*.html     Linux: leads the browser to a sign-in link, which works once, for 2 minutes
  hub.log, hub.pid       the hub's log and process id
  autostart.pyw          starts the hub when you log in (only with autostart on; autostart.sh on
                         macOS and Linux)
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
`data/hub.db.before-restore-<time>`; remove it once the restored hub works, or restore it to go
back. If the copy is not a hub database, or is of a newer hub, nothing changes and the hub starts
again on what it had.

The graphs this machine published on the local hub that are in the copy are synced with it
afterwards: their sync state starts over from the copy, and changes made to them since the copy
was taken go up with the next sync. A graph published here after the copy was taken is not in
it: `fm hub restore` names it, and its next sync says it is gone from the hub and how to
publish it again.

### Moving from a Docker hub

A backup of a hub you ran in Docker (or of any hub where you published your graphs) goes into
the local hub the same way, with `--from` and that hub's address: the one `fm hub status`
shows for those graphs (`published on ...`).

```
cd FOLDER-OF-compose.yaml
docker compose exec hub /flagman-hub backup /backups/hub-move.db
fm hub install --local --switch
fm hub restore backups/hub-move.db --from https://hub.example.com
```

In Git Bash put `MSYS_NO_PATHCONV=1` before `docker compose exec`. On Linux the copy in
`backups/` belongs to the hub's user in the container (65532) with mode 600: copy it out with
`sudo cp` and `sudo chown $USER` first.

The graphs this machine published on that hub, and that are in the copy, become yours on the
local hub (the local owner is another person to the hub than the one you signed in as there:
`fm` signs in to the hub's pages with the owner's key and hands them over, as an admin does),
and `fm` syncs them with the local hub instead of the old one. Their journals, notes and
history come along, with the old author names. Graphs other people published stay theirs, and
graphs this machine syncs with yet another hub are not touched. If a graph cannot be taken over,
the others still are and `fm hub restore --from URL` without a file tries again. Once the local
hub works, stop the Docker hub. A graph that was published there after the copy was taken is
not in it: `fm hub restore` names it, and `fm hub publish TASK` publishes it on the local hub.

## How it is protected

The hub runs in its [local mode](../../hub/README.md#local-mode):

- it listens on `127.0.0.1` only and refuses to start with any setting that would let another
  machine in;
- it answers only requests addressed to `127.0.0.1:PORT`, so a web page that points its own
  name at your computer gets nothing;
- you are its only person, the owner, and you prove it with the key in `data/local-owner.key`,
  which only your user can read. The key is the owner's password: whoever reads it can do on
  the hub all you can. On Windows, where file modes mean nothing, the hub gives `data` and the
  key their own access list at every start: you, SYSTEM and Administrators, not the entries
  the folders above them pass on (another account or a tool's sandbox account may have one
  on your profile).

The **Sign in** button needs no key, because it signs in nobody by itself: a tab opens in your
default browser and asks, and the answer to the press does not contain its link. Another user of
the computer, or a container, that presses it only opens that tab, at most five times a minute and
20 times an hour; another site cannot press it. On macOS and Linux, where users see each other's
command lines, the link does not go through one.

The browser keeps the sign-in in a cookie of `127.0.0.1`, and browsers send such cookies to every
port of that address. So a program that serves pages on this computer (a container with a published
port too) gets the cookie when your browser opens one of them, even by a redirect from another
page, and can then use the hub as you until you sign out. If you run programs you do not trust that
way, open the hub in a browser or a browser profile of its own, and sign in there with the link of
`fm hub open --print` (the button opens the default browser). **Sign out** ends the sign-in of
that browser; `fm hub install --local --new-key` ends all of them.

The key does not protect the hub from programs that run as your user: they can read the key as
they can read your other files.

## Moving to a team hub

A team hub is a separate server. `fm hub install --team URL` and `! fm hub login URL` move `fm`
to it. The graphs stay published on the local hub, with their journals; moving them to the team
hub is not part of 2.0.
