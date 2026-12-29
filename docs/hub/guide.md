# Using the hub

This guide goes through the hub from the first install to everyday work: set it up, move your
1.0 graphs to it, publish a new task, follow it in the browser, and keep the hub's data safe.
In a Claude Code session you can ask for each step in your own words; the commands below are
what the session runs, and you can run them yourself in a terminal.

## 1. Choose a hub

| | A hub for yourself | Your team's hub |
|---|---|---|
| Where it runs | your computer, on `127.0.0.1` only | a server your team runs |
| Who sees the graphs | only you | everyone who signs in to it |
| Sign-in | none: `fm` signs you in with the owner's key | your company's SSO or a sign-in proxy |
| Install | `fm hub install --local` ([details](local.md)) | an admin installs it ([Install the hub](install.md)) |

A hub for yourself is the quickest way to see every graph you have in one place. You can
switch to a team hub later; the graphs you published on the local hub stay there, and moving
them to a team hub is not part of 2.0 (`fm hub migrate` skips them as published elsewhere).

## 2. Set it up

In a Claude Code session:

```
/flagman:setup
```

It asks whether the hub is for you or your team's, then does the rest. The same by hand:

```
fm hub install --local       # a hub for yourself: download, check the signature, start, sign in
fm hub open                  # open its pages in the browser, signed in; bookmark them
```

For a team hub, with the address your admin gave you:

```
fm hub install --team https://hub.example.com
! fm hub login https://hub.example.com
```

`fm hub login` shows a code; open the page it names, check the code and confirm. Type it with
`!` in the session (or run it in your terminal): the agent never signs in for you.

Check the result at any time:

```
fm hub status
```

It shows the hub, who is signed in, and for every published graph its link and when it last
synced.

## 3. Move your 1.0 graphs

Graphs made with 1.0 open in 2.0 as they are. To publish all of them at once:

```
/flagman:migrate
```

The session searches the folders you name, or the tasks folder from the settings and the
current folder (not a whole home folder or drive), shows the
list of what it would publish and publishes after you say yes. By hand:

```
fm hub migrate D:/work --dry-run     # only the list
fm hub migrate D:/work               # publish what the hub does not have yet
```

Run it again whenever you like: it skips what is already on the hub. A graph with a field that
looks like a secret (a token, a password in a link) stays local and is named in the summary;
change that text and run the command again.

## 4. Publish a new task

Create the graph as before (`/flagman:graph create a graph for this task`). While the hub is
on, `fm` publishes it as soon as it is created and prints its link; `fm SHOP-1 open` opens it.
If the hub cannot be reached, or the sign-in needs renewing, the graph waits and goes with the
next sync; after `fm hub logout` it stays on your machine until you publish it. To publish
only on request:

```
fm hub config publish=manual # new graphs stay on this machine until you publish them
fm hub publish SHOP-1        # prints the graph's link
fm hub link SHOP-1           # prints it again
```

From then on every `fm` change is sent to the hub in the background. Nothing else in your work
changes: sessions update their items with `fm` as before. What is sent and what stays on your
machine is under [What leaves the machine](../../README.md#team-hub).

## 5. In the browser

`fm hub open` (a hub for yourself) or the hub's address (a team hub) opens **Overview**: every
graph as a small dependency diagram. **Table** compares progress, owners and notes. Filter by
yours or by items waiting for an answer, or search by key, title or owner.

Click your initial in the top right and open **Appearance**. Choose a light or dark theme.
Under **Graph view**, choose contrast, palette, font size, card size, arrow width and card
details. The sample stays visible as you scroll through the choices. Both the sample and
the open graph update immediately.

Changing card size or details fits the graph again. **Fit** reserves space for large cards
so you can see the size difference. It keeps the scale at 60% or higher. Pan or zoom out
to see the rest of a large graph.

- **Brief** shows the item ID and title. The border color indicates status.
- **Normal** adds the group, session, stage markers and status label.
- **Full** allows two title lines by default and shows how long the item has been in progress,
  in review, waiting for an answer or done, when a recent snapshot history entry records it.
  If the time does not fit, point at the card to see it. Items that wait for others or are
  ready to start, answered questions and linked subgraphs have no time. The owner's timestamps
  have no time zone, so the browser reads them as local time. Estimates can differ across
  time zones, and come out short when the entry that started the status is no longer in the history.

**Large** cards use larger text at every font setting. They fit two title lines in **Brief**
and **Normal**, or three in **Full**. In **Normal** and **Full**, spare lines show the
item summary when available. Cards grow taller when a larger font needs the room.

Your choices apply to this account in this browser. If browser storage is disabled, they
last until you reload. **Reset** restores the graph defaults and leaves language and theme
alone.

A wave of work (a group with a frame, `fm SHOP-1 group w1 frame=on`) is drawn around its items.
Dashed means that it waits for another wave. Fold it into one line with the arrow in its corner.
On your own graph the button next to it shows what changes when the wave moves to a subgraph, and
copies a text for an agent to do it with. Notes and history of the moved items stay with the old graph.

Click an item. Its card has:

- **Status.** Choose a status, say when you merged a PR yourself. You have a
  few seconds to undo it; the owner's `fm` applies it at its next sync, unless the item changed
  there meanwhile.
- **Answer.** An item that waits on you shows its question; your answer clears "waiting on you".
- **Task, PR and description.** The page tells a task and a pull request by the address of the
  item's links; the owner's session adds one with `fm SHOP-1 set P2 link=URL`. For a pull request
  on a host the page does not know, give the label: `link=PR|URL`.
- **Copy for the agent.** Only the owner sees it: a text to start a session on this item with,
  the `fm` commands to report with included. Notes of other people do not go into it.
- **Comment.** Leave a comment for the session on the item. For a comment on the whole graph,
  open the notes panel and set **Attach note** to **Whole graph**.
- **History.** Who changed the item and when.

Items with no dependencies and no active conflicts sit together under the graph, in **Not
linked**. Click **Done** there to see the finished ones.

Its owner (or a web admin) moves a finished graph to **Archive** with the icon next to its note
count; it keeps working there, and they can bring it back at any time. Clear **Show completed**
to hide graphs where every item is done.

### Share a graph with people outside the hub

Your team may not have a hub yet, or a colleague may not have access to yours: a hub for
yourself runs only on your computer. To show them a graph, open it and click **Share** (the
arrow next to the theme button). Anyone signed in can share any graph they can open.

- **Copy picture** puts a picture of the whole graph on the clipboard, with its title, progress
  and the time. Paste it into a chat message; chats show it inline, on phones too. The button
  appears where the browser allows it: on `https://` and on a hub for yourself.
- **Download picture** saves the same picture as `KEY-YYYY-MM-DD.png`.
- **Download page** saves `KEY-YYYY-MM-DD.html`: one file with the hub's own graph page and the
  graph inside. It opens from disk in a browser, without the hub, a sign-in or a network. People
  can click items, switch to the list and read notes and history, but they cannot change
  anything. Times are as of the snapshot. A banner says when the snapshot was taken and links to
  what Flagman is and how to set up a hub.

Choose what goes into the page: **Notes** (the journal), **Item history** and **Item details**.
Without notes, answered questions still show as answered, but their text stays out. Hidden notes
and e-mail addresses never go into the file. A linked subgraph appears with its title and
progress only. The hub records every download of a page in its audit log, like any export.

## 6. Back in the session

Answers and comments from the hub come back to your machine. On a prompt after they arrive the
session is told which items got them from other people, and `fm SHOP-1 show C1` shows the text.
What you write on the hub yourself comes back without a notice: after you answer your own
session's question there, tell the session that the answer is on the hub. `fm SHOP-1 show C1`
shows what the last sync brought. The session writes short notes back to the
hub journal: decisions, questions, handoffs, blockers. By default each note is a draft that the
session shows you first and sends only after you say yes; `fm hub config notes=agent` sends them
right away. See [Notes](../../README.md#team-hub).

## 7. Another computer

On a second computer, sign in to the same hub (a team hub), then take the graph from it:

```
fm hub pull https://hub.example.com/g/abc123 D:/work/.tasks/SHOP-1
```

That folder syncs with the hub from then on. Let one computer write a graph at a time: before
you go on with it on the other one, run `fm hub pull SHOP-1`.

A hub for yourself lives only on its own computer: open it there; another computer cannot reach it.

## 8. Keep the data safe

For a hub for yourself:

```
fm hub backup                    # a copy of the database into ~/.flagman/hub/data/backups
fm hub backup D:/backups         # or into a folder of yours
fm hub restore D:/backups/hub-20261218-101500.db
fm hub install --local           # update the hub to the plugin's version
fm hub stop
fm hub start
```

`fm hub install --local` backs the database up before an update when the hub runs; when it is
stopped, run `fm hub backup` first.

Moving from a hub you ran in Docker: back it up there and restore the copy with `--from` and
that hub's address, see [Moving from a Docker hub](local.md#moving-from-a-docker-hub). A team
hub is backed up by its admin ([Operating the hub](operations.md)).

## When something is off

- `fm hub status` first: the hub, who is signed in, whether a local hub runs, and which graphs
  did not sync and why.
- You signed in again and only that one session works: sessions opened before a plugin
  update keep running the old copy of `fm` and its hooks until they restart, and copies older
  than 2.1 can end the sign-in again. After an update, restart every open session (`/exit`,
  then `claude --resume`). Copies newer than 2.2.0 say so themselves (in `fm hub status`, and on
  the next prompt when the hub is set up); sessions on 2.2.0 or older do not.
- A graph says the hub holds another version: someone (or another computer) changed it there.
  `fm hub pull SHOP-1 --overwrite` takes the hub's version (yours stays in `taskgraph.js.bak`),
  `fm hub publish SHOP-1 --overwrite` sends yours.
- Stop publishing a graph: `fm hub unpublish SHOP-1`; with `--delete` it is also deleted on
  the hub.
- Turn the hub off for `fm` completely: delete `~/.flagman/config.json`. Your graphs stay where
  they are.

All commands are in the [command table](../../README.md#team-hub).
