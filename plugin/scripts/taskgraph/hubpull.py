"""`fm hub pull`: take a graph from the hub into a task folder (issue #100).

`fm hub pull GRAPH FOLDER` writes the hub's snapshot of GRAPH (its id or link) into FOLDER and
makes this machine sync it from then on: the owner on a second machine, or the person a
graph was handed to. `fm hub pull TASK` takes the hub's version of a graph this machine
already syncs: after the other machine sent changes, or to settle a conflict the other way
than `fm hub publish TASK --overwrite`. Only the owner's fm sends snapshots, so a graph of
someone else is refused. Local changes the hub does not have are replaced only with
--overwrite, and then the replaced file is kept as taskgraph.js.bak.
"""
from __future__ import annotations

import copy
import urllib.parse
from pathlib import Path

from . import hubclient, hubprep, hubstate, hubsync, store, subgraphs
from .hubclient import HubError, HubFailure
from .hubsync import HubUsage
from .model import GraphError

valid_id = hubstate.valid_id


def pull(args: list, cwd: str, root: str | None, out, err, user_agent: str) -> int:
    given = [a for a in args if a.startswith("--")]
    unknown = sorted(set(given) - {"--overwrite"})
    if unknown:
        raise HubUsage("pull does not take %s" % ", ".join(unknown))
    pos = [a for a in args if not a.startswith("--")]
    if len(pos) > 2:
        raise HubUsage("pull takes TASK, or GRAPH FOLDER")
    if len(pos) == 2:
        gid, link = graph_id(pos[0])
        folder = _target(pos[1], cwd, root)
    else:
        gid, link = None, None
        folder = hubsync._resolve_folder(pos[0] if pos else None, cwd, root)
    try:
        return hubsync._locked(_pull)(folder, gid, link, "--overwrite" in given, out, err,
                                      user_agent)
    finally:
        hubsync._spawn_if_marked()


def graph_id(text: str) -> tuple:
    """(graph id, the link it came in or None) from a graph id or its hub link .../g/ID."""
    m = subgraphs._HUB_URL.match(text)
    gid = m.group(1) if m else text
    if not valid_id(gid):
        raise HubUsage("'%s' is not a graph id or link (the id is the end of the graph's "
                       "link, /g/ID: a-z, 0-9)" % hubclient.clean(text, 100))
    return gid, (text if m else None)


def _target(arg: str, cwd: str, root: str | None) -> Path:
    """The folder to pull into: an existing task folder found as fm finds one, or a new
    folder at the path given (its parent must exist)."""
    try:
        return store.resolve_task(arg, cwd, root, need_graph=False)
    except GraphError:
        pass
    path = Path(arg) if Path(arg).is_absolute() else Path(cwd) / arg
    if path.exists():
        raise HubUsage("%s is not a folder" % path)
    if not path.parent.is_dir():
        raise HubUsage("no folder %s to create %s in" % (path.parent, path.name))
    return path


def _same_hub(link: str, hub: str) -> bool:
    """The link points into the hub fm is signed in to."""
    a, b = urllib.parse.urlsplit(link), urllib.parse.urlsplit(hub)
    base = a.path[:a.path.rfind("/g/")].rstrip("/")
    return (a.scheme.lower(), a.netloc.lower(), base) == \
        (b.scheme.lower(), b.netloc.lower(), b.path.rstrip("/"))


def to_local(snapshot: dict, old: dict | None) -> dict:
    """The local graph for a snapshot. What never goes to the hub comes from the graph it
    replaces, by id: items' `files`, sessions' `dir`, and the task folder an item's subgraph
    link follows."""
    graph = copy.deepcopy(hubprep.without_nulls(snapshot))
    old = old or {}
    items = {it.get("id"): it for it in old.get("items") or [] if isinstance(it, dict)}
    sessions = {s.get("id"): s for s in old.get("sessions") or [] if isinstance(s, dict)}
    for it in graph.get("items") or []:
        prev = items.get(it.get("id")) or {}
        psub = prev.get("sub") if isinstance(prev.get("sub"), dict) else {}
        hub = it.pop("sub", None)
        if isinstance(hub, str):
            it["sub"] = {"task": psub["task"], "hub": hub} \
                if psub.get("task") and psub.get("hub") == hub else {"hub": hub}
        elif psub.get("task") and not psub.get("hub"):
            it["sub"] = dict(psub)  # a local subgraph not published yet
        it.setdefault("files", list(prev.get("files") or []))
    for s in graph.get("sessions") or []:
        prev = sessions.get(s.get("id")) or {}
        if prev.get("dir"):
            s.setdefault("dir", prev["dir"])
    return graph


def _pull(folder: Path, gid: str | None, link: str | None, overwrite: bool, out, err,
          user_agent: str) -> int:
    config = hubsync._config()
    hub = config["hub"]
    name = folder.name
    graphs = hubstate.load_registry()
    entry = hubstate.find(graphs, folder) if folder.exists() else None
    if entry is not None and entry.get("hub") != hub:
        raise HubFailure("%s is published on %s, not on %s; first run: fm hub unpublish %s"
                         % (name, entry.get("hub"), hub, name))
    if gid is None:
        if entry is None or not valid_id(entry.get("id")):
            err.write("error: %s is not published; to take a graph from the hub into a "
                      "folder: fm hub pull GRAPH FOLDER\n" % name)
            return 1
        gid = entry["id"]
    else:
        if link is not None and not _same_hub(link, hub):
            raise HubFailure("the link is not on %s, the hub fm is signed in to" % hub)
        if entry is not None and entry.get("id") != gid:
            raise HubFailure("%s is published as another graph%s; first run: fm hub unpublish %s"
                             % (name, " (%s)" % entry["url"] if entry.get("url") else "", name))
        other = [g for g in graphs if g.get("id") == gid and g is not entry]
        if other:
            there = Path(other[0]["folder"]).name
            raise HubFailure("this machine already syncs that graph from %s; take the hub's "
                             "version there: fm hub pull %s" % (other[0]["folder"], there))

    sess = hubsync._session(config, user_agent, hubsync.COMMAND_TIMEOUT)
    try:
        meta = sess.request("GET", "/api/v1/graphs/%s" % gid)[1]
        got = sess.request("GET", "/api/v1/graphs/%s/snapshot" % gid)[1]
    except HubError as exc:
        if exc.status == 404:
            raise HubFailure("the hub has no graph %s" % gid) from None
        raise
    if not isinstance(meta, dict) or not isinstance(got, dict) \
            or not isinstance(got.get("snapshot"), dict) or not hubsync._is_int(got.get("rev")):
        raise HubFailure("the hub sent the graph in a form fm does not know")
    owner = meta.get("owner") if isinstance(meta.get("owner"), dict) else {}
    me = (sess.creds.get("user") or {}).get("id")
    if me and owner.get("id") and owner["id"] != me:
        who = hubclient.clean(owner.get("login") or "", 100)
        raise HubFailure("the graph belongs to %s, and only the owner's fm sends it; a hub "
                         "admin can hand it to you on its page" % ("@" + who if who else
                                                                  "someone else"))
    url = meta.get("url")
    if not isinstance(url, str) or not url.lower().startswith(("https://", "http://")):
        url = "%s/g/%s" % (hub.rstrip("/"), gid)
    url = hubclient.clean(url, 500)
    snapshot, rev = got["snapshot"], got["rev"]
    theirs = hubprep.content_hash(snapshot)
    context = hubsync._context()

    old, mine = None, None
    had = (folder / store.FILE).is_file()
    if had:
        try:
            old = store.load(folder)
            mine = hubprep.content_hash(hubprep.prepare(old, context))
        except (GraphError, hubprep.PrepareError):
            pass  # unreadable or not sendable: it is the hub's version only with --overwrite
    state = hubstate.load_state(gid) if entry is not None else {}
    unchanged = entry is not None and mine is not None and mine == state.get("sent") \
        and not state.get("put")  # nothing written here since the last snapshot sent
    ahead = had and mine != theirs and not unchanged  # the hub lacks something of ours
    if ahead and not overwrite:
        err.write("error: %s has changes the hub does not have (rev %d there). Take the "
                  "hub's version, keeping yours in taskgraph.js.bak: fm hub pull %s --overwrite"
                  % (name, rev, " ".join(([gid] if entry is None else []) + [str(folder)])))
        if entry is not None:
            err.write("; or replace the hub's with yours: fm hub publish %s --overwrite" % name)
        err.write("\n")
        return 1

    up_to_date = entry is not None and mine == theirs and state.get("rev") == rev \
        and not state.get("problem") and not state.get("put")
    if not folder.exists():
        try:
            folder.mkdir()
        except OSError as exc:
            raise HubFailure("cannot create %s: %s" % (folder, exc)) from None
    try:
        kept = store.replace(folder, to_local(snapshot, old), backup=ahead)
    except GraphError as exc:
        raise HubFailure("the hub's version cannot be written as a graph: %s" % exc) from None

    if entry is None:
        entry = {"folder": str(folder.resolve()), "hub": hub, "id": gid, "url": url,
                 "published_at": hubstate.now_iso(), "problem": None, "create": None}
        graphs.append(entry)
    else:
        entry.update(url=url, problem=None)
    state = hubstate.load_state(gid)
    state.update(rev=rev, sent=theirs, put=None, problem=None, synced_at=hubstate.now_iso(),
                 wait_since=hubsync._wait_since(got.get("wait_since"), snapshot),
                 read_mtime=hubstate.graph_mtime(folder))
    hubstate.save_state(gid, state)
    hubstate.save_registry(graphs)
    hubstate.unmark(folder)  # what was written here before is replaced
    hubstate.save_backoff(None)  # the hub answers: paused syncs may go

    moves = got.get("moves") if isinstance(got.get("moves"), dict) else {}
    open_moves = {m["seq"] for m in moves.values() if isinstance(m, dict)
                  and m.get("open") is True and hubsync._is_int(m.get("seq"))}
    later = None
    try:
        hubsync._pull(sess, entry, context, open_moves=open_moves)
    except hubsync._Later as exc:
        later = str(exc)

    if up_to_date:
        hubsync._say(out, "ok: %s is up to date with the hub (rev %d): %s" % (name, rev, url))
    else:
        hubsync._say(out, "ok: %s holds the hub's version (rev %d) and is synced from this "
                          "machine now: %s" % (name, rev, url))
    if kept:
        hubsync._say(out, "the graph it replaced is in %s" % (folder / (store.FILE + ".bak")))
    if later:
        hubsync._say(out, "the journal comes with the next sync (%s)" % later)
    return 0
