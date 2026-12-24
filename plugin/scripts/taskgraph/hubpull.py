"""`fm hub pull`: take a graph from the hub into a task folder (issue #100).

`fm hub pull GRAPH FOLDER` writes the hub's snapshot of GRAPH (its id or link) into FOLDER and
makes this machine sync it from then on: the owner on a second machine, or the person a
graph was handed to. `fm hub pull TASK` takes the hub's version of a graph this machine
already syncs: after the other machine sent changes, or to settle a conflict the other way
than `fm hub publish TASK --overwrite`. Only the owner's fm sends snapshots, so a graph of
someone else is refused. Local changes the hub does not have are replaced only with
--overwrite; a file that changes is kept as taskgraph.js.bak. What comes from the hub is cut to
the snapshot allow-list first.
"""
from __future__ import annotations

import copy
import urllib.parse
from pathlib import Path

from . import hubclient, hubprep, hubstate, hubsync, model, store, subgraphs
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
    ports = {"http": 80, "https": 443}

    def place(u, path: str) -> tuple:
        try:
            port = u.port or ports.get(u.scheme.lower())
        except ValueError:
            port = None
        return u.scheme.lower(), (u.hostname or "").lower(), port, path.rstrip("/")
    return place(a, a.path[:a.path.rfind("/g/")]) == place(b, b.path)


def _arg(text: str) -> str:
    """A command line argument as it can be pasted back."""
    plain = text and all(c.isalnum() or c in "-_./:\\~+@," for c in text)
    return text if plain else '"%s"' % text.replace('"', '\\"')


def received(snapshot: dict) -> dict:
    """The hub's snapshot cut to the allow-list the way fm checks a snapshot it sends (types,
    enums, limits, http(s) links only, unknown fields dropped), without replacing any text: what
    a broken hub sends beyond the protocol, such as `files`, `dir` or a file: link, never
    reaches the local file."""
    snap = copy.deepcopy(snapshot)
    for it in snap.get("items") if isinstance(snap.get("items"), list) else []:
        if isinstance(it, dict) and "sub" in it:
            sub = it.pop("sub")
            if isinstance(sub, str):
                it["sub"] = {"hub": sub}  # back to the local form prepare() reads
    try:
        return hubprep.without_nulls(hubprep.prepare(snap, {}, scan=False))
    except hubprep.PrepareError as exc:
        raise HubFailure("the hub sent a snapshot fm does not take (%s)" % exc) from None


_BY_ID = ("items", "sessions", "groups")


def _keep(new: dict, sent: dict, old: dict) -> None:
    """In `new` (from the hub), each value the local graph sends unchanged is taken from the
    local graph as it is: so a relative link, a full path in a text or a subgraph link's
    stage_before stay when the hub holds the same as this machine would send."""
    for key, value in list(new.items()):
        if key not in old or key not in sent:
            continue
        if sent[key] == value:
            new[key] = copy.deepcopy(old[key])
        elif key == "task" and isinstance(value, dict) and isinstance(sent[key], dict) \
                and isinstance(old[key], dict):
            _keep(value, sent[key], old[key])
        elif key in _BY_ID and isinstance(value, list) and isinstance(sent[key], list) \
                and isinstance(old[key], list):
            sent_rows = {r.get("id"): r for r in sent[key] if isinstance(r, dict)}
            old_rows = {r.get("id"): r for r in old[key] if isinstance(r, dict)}
            for row in value:
                rid = row.get("id")
                if rid in sent_rows and rid in old_rows:
                    _keep(row, sent_rows[rid], old_rows[rid])


def to_local(snapshot: dict, old: dict | None, sent: dict | None = None) -> dict:
    """The local graph for a snapshot that went through received() (an item's `sub` is the
    hub graph id there, an object in the local file). From the graph it
    replaces (`old`, which this machine would send as `sent`): every value the hub holds
    unchanged (_keep), and by id what never goes to the hub: items' `files`, sessions' `dir`,
    and a link to a local subgraph not published yet."""
    graph = copy.deepcopy(snapshot)
    old = old or {}
    if sent is not None:
        _keep(graph, without_nulls(sent), old)
    items = {it.get("id"): it for it in old.get("items") or [] if isinstance(it, dict)}
    sessions = {s.get("id"): s for s in old.get("sessions") or [] if isinstance(s, dict)}
    for it in graph.get("items") or []:
        prev = items.get(it.get("id")) or {}
        psub = prev.get("sub") if isinstance(prev.get("sub"), dict) else {}
        sub = it.get("sub")
        if isinstance(sub, str):  # the snapshot's form: the hub graph id
            it["sub"] = copy.deepcopy(psub) if psub.get("hub") == sub else {"hub": sub}
        elif sub is None and psub.get("task") and not psub.get("hub"):
            it["sub"] = copy.deepcopy(psub)  # a local subgraph not published yet
        if "files" in prev:
            it["files"] = copy.deepcopy(prev["files"])
    for s in graph.get("sessions") or []:
        prev = sessions.get(s.get("id")) or {}
        if "dir" in prev:
            s["dir"] = prev["dir"]
    return graph


def keep_frames(graph: dict, old: dict | None) -> None:
    """The frames of `old` for the groups `graph` still has."""
    framed = model.frames(old or {})
    groups = [g for g in graph.get("groups") or [] if g.get("id") in framed]
    ids = {g["id"] for g in groups}
    for g in groups:
        g["frame"] = 1
        after = [a for a in framed[g["id"]].get("after") or [] if a in ids]
        if after:
            g["after"] = after


without_nulls = hubprep.without_nulls


def _read(folder: Path) -> str | None:
    try:
        with open(folder / store.FILE, "r", encoding="utf-8", newline="") as fh:
            return fh.read()
    except FileNotFoundError:
        return None
    except OSError as exc:
        raise HubFailure("cannot read %s: %s" % (folder / store.FILE, exc)) from None


def _pull(folder: Path, gid: str | None, link: str | None, overwrite: bool, out, err,
          user_agent: str) -> int:
    config = hubsync._config()
    hub = config["hub"]
    name = folder.name
    graphs = hubstate.load_registry()
    entry = hubstate.find(graphs, folder) if folder.exists() else None
    if entry is not None and entry.get("hub") != hub:
        raise HubFailure("%s is published on %s, not on %s; first run: fm hub unpublish %s"
                         % (name, entry.get("hub"), hub, _arg(str(folder))))
    if entry is not None and not entry.get("id") and entry.get("create"):
        raise HubFailure("%s is being published as a new graph and the hub has not answered "
                         "yet; to drop that and pull instead, first run: fm hub unpublish %s"
                         % (name, _arg(str(folder))))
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
                             % (name, " (%s)" % entry["url"] if entry.get("url") else "",
                                _arg(str(folder))))
        other = [g for g in graphs if g.get("id") == gid and g is not entry]
        if other:
            raise HubFailure("this machine already syncs that graph from %s; take the hub's "
                             "version there: fm hub pull %s" % (other[0]["folder"],
                                                                _arg(other[0]["folder"])))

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
    if not isinstance(owner.get("id"), str) or not owner["id"]:
        raise HubFailure("the hub did not say who owns the graph")
    if not isinstance(me, str) or not me:
        raise HubFailure("fm does not know who it is signed in as; sign in again: fm hub login")
    if owner["id"] != me:
        who = hubclient.clean(owner.get("login") or "", 100)
        raise HubFailure("the graph belongs to %s, and only the owner's fm sends it; a hub "
                         "admin can hand it to you on its page" % ("@" + who if who else
                                                                  "someone else"))
    url = meta.get("url")
    if not isinstance(url, str) or not url.lower().startswith(("https://", "http://")):
        url = "%s/g/%s" % (hub.rstrip("/"), gid)
    url = hubclient.clean(url, 500)
    snapshot, rev = got["snapshot"], got["rev"]
    clean = received(snapshot)
    theirs = hubprep.content_hash(clean)  # what the file gets; equal for a hub that keeps
    # to the protocol, and no PUT right after the pull for one that sends more
    context = hubsync._context()

    text = _read(folder) if folder.is_dir() else None
    state = hubstate.load_state(gid) if entry is not None else {}
    # an older hub got this graph without frames: compared without them, and they stay here
    hidden = bool(state.get("frames_hidden")) and not hubprep.has_frames(clean)
    old, sent, mine = None, None, None
    if text is not None:
        try:
            old = model.parse(text)
            sent = hubprep.prepare(hubprep.without_frames(old) if hidden else old, context,
                                   scan=False)  # compared, never sent
            mine = hubprep.content_hash(sent)
        except (GraphError, hubprep.PrepareError):
            pass  # unreadable or not sendable: it is the hub's version only with --overwrite
    unchanged = entry is not None and mine is not None and mine == state.get("sent") \
        and not state.get("put")  # nothing written here since the last snapshot sent
    ahead = text is not None and mine != theirs and not unchanged  # the hub lacks some of ours
    if ahead and not overwrite:
        again = ([gid] if entry is None else []) + [_arg(str(folder))]
        err.write("error: %s has changes the hub does not have (rev %d there). Take the "
                  "hub's version, keeping yours in taskgraph.js.bak: fm hub pull %s --overwrite"
                  % (name, rev, " ".join(again)))
        if entry is not None:
            err.write("; or replace the hub's with yours: fm hub publish %s --overwrite"
                      % _arg(str(folder)))
        err.write("\n")
        return 1

    up_to_date = entry is not None and mine == theirs and state.get("rev") == rev \
        and not state.get("problem") and not state.get("put")
    graph = to_local(clean, old, sent)
    if hidden:
        keep_frames(graph, old)
    problems = model.validate(graph)
    if problems and hidden and not model.validate(hubprep.without_frames(graph)):
        raise HubFailure("the hub's version does not go with the frames of the groups here, which "
                         "the hub does not hold: %s; change the frames (fm %s group ID after= or "
                         "frame=off) and pull again with --overwrite" % ("; ".join(problems), _arg(str(folder))))
    if problems:
        raise HubFailure("the hub's version cannot be written as a graph: %s"
                         % "; ".join(problems))
    left = {g.get("id") for g in graph.get("groups") or []} - set(model.frames(graph))
    lost = [i for i in model.frames(old or {}) if i in left]
    if not folder.exists():
        try:
            folder.mkdir()
        except OSError as exc:
            raise HubFailure("cannot create %s: %s" % (folder, exc)) from None
    try:
        kept = store.replace(folder, graph, expect=text)
    except GraphError as exc:
        raise HubFailure(str(exc)) from None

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

    # of the web moves, those the hub calls open, and those written after it gave the
    # metadata (they may be missing from `moves`); the others were taken or overtaken
    moves = got.get("moves") if isinstance(got.get("moves"), dict) else {}
    listed = {m["seq"]: m.get("open") is True for m in moves.values()
              if isinstance(m, dict) and hubsync._is_int(m.get("seq"))}
    last = meta.get("last_seq") if hubsync._is_int(meta.get("last_seq")) else None
    later = None
    try:
        hubsync._pull(sess, entry, context, move_filter=lambda seq: listed.get(seq, (
            last is not None and seq > last)))
    except hubsync._Later as exc:
        later = str(exc)

    if lost:
        err.write("warning: the hub's version has no frame for %s, so the frame is gone here too "
                  "(the graph from before is in taskgraph.js.bak); if you did not remove it, an "
                  "older fm on another computer sent the graph: update the plugin there\n"
                  % ", ".join(lost))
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
