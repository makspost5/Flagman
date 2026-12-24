"""Linking an item to a subgraph: parsing the target of `fm TASK sub ID TARGET`, the cycle
check over local graphs, and keeping linked items current: local folders on every write (no
network), hub graphs in `fm hub sync` (refresh_hub, with the sync's session)."""
from __future__ import annotations

import copy
import hashlib
import json
import re
import time
from pathlib import Path

from . import model, store
from .model import GraphError

_HUB_URL = re.compile(r"^https?://[^\s]+/g/([^/?#\s]+)/?(?:[?#].*)?$")
_HUB_ID = model.SUB_HUB_ID

# What fm writes about subgraphs into the history and `fm show`, in the graph's language: the
# history also reaches the hub with the snapshot, where the graph's readers see it.
_TEXT = {
    "en": {
        "linked": "%s: subgraph → %s", "local": "local folder", "unlinked": "%s: subgraph unlinked",
        "moved": "%s: %s ← subgraph%s", "to_hub": "%s: subgraph → hub %s",
        "line": "%s ▸ subgraph %s: %s", "counts": "%d of %d", "waiting": " · waiting: %d",
        "cycle": " · cycle", "gone": "unavailable since %s",
        "unpublished": " · subgraph not published",
        "later": "the status updates once this graph is published",
    },
    "ru": {
        "linked": "%s: подграф → %s", "local": "локальная папка",
        "unlinked": "%s: связь с подграфом снята",
        "moved": "%s: %s ← подграф%s", "to_hub": "%s: подграф → хаб %s",
        "line": "%s ▸ подграф %s: %s", "counts": "%d из %d", "waiting": " · ждут: %d",
        "cycle": " · цикл", "gone": "недоступен с %s",
        "unpublished": " · подграф не опубликован",
        "later": "статус обновится, когда граф опубликуют",
    },
}


def text(graph: dict, key: str) -> str:
    """The message `key` in the graph's language (English for an unknown one)."""
    return _TEXT.get(graph.get("lang"), _TEXT["en"])[key]


def sibling(folder: Path, name: str) -> Path | None:
    """The task folder `name` next to `folder` (same .tasks directory), if it holds a graph.
    Only a plain folder name qualifies; a path never leaves the .tasks directory."""
    if not model.is_folder_name(name):
        return None
    cand = Path(folder).parent / name
    if cand.resolve().parent != Path(folder).parent.resolve():
        return None
    return cand if (cand / store.FILE).is_file() else None


def _published_id(folder: Path) -> str | None:
    """The hub graph id of a published folder, when this machine knows it."""
    if not store.hub_on():
        return None
    try:
        from . import hubstate
        entry = hubstate.find(hubstate.load_registry(), folder)
        gid = (entry or {}).get("id")
        return gid if hubstate.valid_id(gid) else None
    except Exception:  # the registry is a convenience here; never fail the link over it
        return None


def parse_target(target: str, folder: Path) -> dict:
    """A hub graph URL or id, or the name of a sibling task folder -> the `sub` object."""
    m = _HUB_URL.match(target)
    if m:
        if not _HUB_ID.match(m.group(1)):
            raise GraphError("'%s' does not end in a graph id (a-z, 0-9)" % target)
        return {"hub": m.group(1)}
    if sibling(folder, target) is not None:
        sub = {"task": target}
        gid = _published_id(Path(folder).parent / target)
        if gid:
            sub["hub"] = gid
        return sub
    if _HUB_ID.match(target):
        return {"hub": target}
    raise GraphError("'%s' is not a task folder next to this one, a hub graph id or a "
                     "hub graph URL" % target)


def check_cycle(folder: Path, sub: dict) -> None:
    """Refuse a link to the graph itself or one that leads back to it through local `task`
    links (up to model.SUB_DEPTH levels). Hub links are not followed: fm is offline here."""
    folder = Path(folder)
    me = folder.resolve()
    name = sub.get("task")
    if name is None:
        return
    start = sibling(folder, name)
    if start is None or start.resolve() == me:
        raise GraphError("item cannot link to its own graph (%s)" % name)
    seen: set[Path] = set()

    def walk(cur: Path, depth: int) -> None:
        if cur in seen or depth > model.SUB_DEPTH:
            return
        seen.add(cur)
        try:
            items = store.load(cur).get("items") or []
        except GraphError:
            return
        for it in items:
            nxt = (it.get("sub") or {}).get("task") if isinstance(it.get("sub"), dict) else None
            nxt_dir = sibling(cur, nxt) if nxt else None
            if nxt_dir is None:
                continue
            if nxt_dir.resolve() == me:
                raise GraphError("link would close a cycle: %s links back to %s"
                                 % (cur.name, folder.name))
            walk(nxt_dir.resolve(), depth + 1)

    walk(start.resolve(), 1)


def check_hub(folder: Path, sub: dict, user_agent: str) -> str | None:
    """Refuse a hub link to this graph itself (its published id, from the registry: no
    network) or to a graph the hub says it does not have. The hub is asked once, only for a
    link with no local folder and only while the hub is on and someone is signed in; when it
    cannot answer the link is kept, and the returned warning says it was not checked."""
    gid = sub.get("hub")
    if not gid:
        return None
    if gid == _published_id(folder):
        raise GraphError("item cannot link to its own graph (hub graph %s)" % gid)
    if sub.get("task"):
        return None  # a sibling folder exists locally
    if not store.hub_on():
        if store.hub_hidden():  # an agent's sandbox closes ~/.flagman (Windows)
            return "could not check graph %s on the hub (its settings are not readable " \
                "here); linked anyway" % gid
        return None  # with the hub off fm stays offline
    from . import hubclient, hubhome, hubsync
    try:
        config = hubhome.load_config() or {}
        if not config.get("hub") or hubhome.load_credentials() is None:
            return None  # not signed in: nothing to ask
        sess = hubsync._session(config, user_agent, hubsync.COMMAND_TIMEOUT)
        sess.request("GET", "/api/v1/graphs/%s" % gid)
    except hubclient.HubError as exc:
        if exc.status == 404:
            raise GraphError("the hub has no graph %s; "
                             "check the id or link" % gid) from None
        return "could not check graph %s on the hub (%s); linked anyway" \
            % (gid, hubclient.clean(str(exc)))
    except (hubclient.HubFailure, hubhome.HomeError) as exc:
        return "could not check graph %s on the hub (%s); linked anyway" \
            % (gid, hubclient.clean(str(exc) or type(exc).__name__))
    return None


# ------------------------------------------------------------ local status

def has_local_links(graph: dict) -> bool:
    """Cheap pre-check: does any item follow a local subgraph? (keeps 1.0 writes as fast)"""
    return any(isinstance(it.get("sub"), dict) and it["sub"].get("task")
               for it in graph.get("items") or [])


def apply(item: dict, summary: dict, last_stage: int) -> bool:
    """Set the item's status from a subgraph summary; True when the item changed.

    Entering done remembers the stage in sub.stage_before and moves the item to the last
    stage; leaving done puts the stage back. This writes status and stage directly: the
    commands that do it by hand refuse a linked item."""
    sub = item["sub"]
    new, old = summary["status"], item.get("status")
    if new == old:
        return False
    if new == "done":
        sub["stage_before"] = item.get("stage", -1)
        item["stage"] = last_stage
    elif old == "done" and "stage_before" in sub:
        item["stage"] = sub.pop("stage_before")
    item["status"] = new
    if old == "wait-me":
        item["wait"] = ""  # a subgraph never asks the user; drop a leftover question
    return True


def _child_summary(folder: Path, name: str, seen: frozenset, depth: int) -> dict | None:
    """The summary of the sibling graph `name`, its own local links computed first (in
    memory only). None when it is missing or unreadable. A loop or too deep a chain takes
    the deeper items as recorded and marks the summary `cycle`, and so does every summary
    above it (as the hub does): the parent's status rests on a recorded one too."""
    child = sibling(folder, name)
    if child is None:
        return None
    try:
        graph = store.load(child)
    except GraphError:
        return None
    cycle = child.resolve() in seen or depth + 1 > model.SUB_DEPTH
    below: dict = {}
    if not cycle:
        refresh_local(graph, child, seen, depth + 1, sums=below)
    summary = model.sub_status([it for it in graph.get("items") or []
                                if it.get("id") is not None])
    if cycle or any(s.get("cycle") for s in below.values()):
        summary["cycle"] = True
    return summary


def _state_file(folder: Path) -> Path:
    from . import hubhome
    digest = hashlib.sha1(str(Path(folder).resolve()).encode("utf-8")).hexdigest()
    return hubhome.flagman_dir() / "state" / "local" / digest / "sub.json"


def unavailable(folder: Path) -> dict:
    """{item id: ISO date} of the items whose local subgraph has been missing since then."""
    path = _state_file(folder)
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}
    return data if isinstance(data, dict) else {}


def _remember(folder: Path, missing: set, keep: set = frozenset()) -> None:
    """Keep the "unavailable since" dates: set for new misses, cleared for returned ones.
    `keep`: items the other kind of link answers for (local or hub), left as they are."""
    old = unavailable(folder)
    today = time.strftime("%Y-%m-%d")
    new = {i: old.get(i) or today for i in missing}
    new.update({i: v for i, v in old.items() if i in keep and i not in new})
    if new == old:
        return
    path = _state_file(folder)
    try:
        if new:
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(json.dumps(new, ensure_ascii=False, sort_keys=True).encode("utf-8"))
        elif path.exists():
            path.unlink()
    except OSError:
        pass  # a status hint only; never fail a graph write over it


def refresh_local(graph: dict, folder: Path, seen: frozenset = frozenset(),
                  depth: int = 0, sums: dict | None = None) -> list[str]:
    """Recompute the status of every item linked to a local subgraph (in place), recursing
    into sibling folders; returns the ids that changed. Items whose subgraph is gone keep
    their status and are remembered as unavailable. `sums` collects id -> summary."""
    folder = Path(folder)
    seen = seen | {folder.resolve()}
    last = len(graph.get("stages") or []) - 1
    changed: list[str] = []
    missing: set = set()
    for it in graph.get("items") or []:
        sub = it.get("sub")
        if not isinstance(sub, dict) or not sub.get("task") or it.get("id") is None:
            continue
        summary = _child_summary(folder, sub["task"], seen, depth)
        if summary is None:
            missing.add(it["id"])
            continue
        if sums is not None:
            sums[it["id"]] = summary
        if apply(it, summary, last):
            changed.append(it["id"])
    if missing or unavailable_exists(folder):
        _remember(folder, missing, set(hub_links(graph)))
    return changed


def unavailable_exists(folder: Path) -> bool:
    try:
        return _state_file(folder).is_file()
    except Exception:
        return False


def notes(graph: dict, ids: list[str], names: dict | None = None) -> list[str]:
    """History lines for the changed items: "A3: done <- subgraph". `names`: item id -> the
    hub graph's title or id, as the hub gave it. Never the folder name: the history goes to
    the hub with the snapshot, and folder names never do."""
    by_id = {it.get("id"): it for it in graph.get("items") or []}
    names = names or {}
    return [text(graph, "moved") % (i, by_id[i].get("status"),
                                    " " + names[i] if names.get(i) else "")
            for i in ids]


# ------------------------------------------------------------ hub status

_STATUSES = ("todo", "doing", "review", "done")


def hub_links(graph: dict) -> dict:
    """item id -> hub graph id of the items that follow a graph on the hub. An item that
    also has a local folder (`task`) follows the folder: it is fresher than its hub copy,
    and two sources would overwrite the status in turn."""
    return {it["id"]: it["sub"]["hub"] for it in graph.get("items") or []
            if isinstance(it.get("sub"), dict) and it["sub"].get("hub")
            and not it["sub"].get("task") and it.get("id") is not None}


def _task_links(graph: dict) -> set:
    return {it["id"] for it in graph.get("items") or []
            if isinstance(it.get("sub"), dict) and it["sub"].get("task")
            and it.get("id") is not None}


def fill_hub_ids(graph: dict, folder: Path) -> list[str]:
    """Write `sub.hub` into the items linked to a sibling folder that is published now (in
    place); returns their ids. A stored id that is no longer the sibling's (it was
    unpublished and published again as a new graph) is replaced. Only an id goes to the hub
    snapshot, never a folder name."""
    filled = []
    for it in graph.get("items") or []:
        sub = it.get("sub")
        if not isinstance(sub, dict) or not sub.get("task"):
            continue
        child = sibling(folder, sub["task"])
        gid = _published_id(child) if child is not None else None
        if gid and gid != sub.get("hub"):
            sub["hub"] = gid
            filled.append(it["id"])
    return filled


def local_parents(folder: Path) -> list[Path]:
    """The task folders next to `folder` with an item linked to it by `task`."""
    folder = Path(folder)
    found = []
    try:
        cands = sorted(p for p in folder.parent.iterdir() if p.is_dir() and p != folder)
    except OSError:
        return []
    for cand in cands:
        if not (cand / store.FILE).is_file():
            continue
        try:
            items = store.load(cand).get("items") or []
        except GraphError:
            continue
        if any(isinstance(it.get("sub"), dict) and it["sub"].get("task") == folder.name
               for it in items):
            found.append(cand)
    return found


def below(folder: Path) -> list[tuple[Path, dict]]:
    """The local subgraphs of the graph in `folder`, at any depth: (folder, graph), nearest first.
    A broken one counts as empty: a hook must go on without it."""
    def load(path: Path) -> dict:
        try:
            graph = store.load(path)
            graph["task"]["key"]
            return dict(graph, **{k: [x for x in graph.get(k) or [] if isinstance(x, dict)]
                                  for k in ("items", "sessions")})
        except (GraphError, OSError, ValueError, KeyError, TypeError, AttributeError):
            return {}

    found: list[tuple[Path, dict]] = []
    seen, level = {Path(folder).resolve()}, [(Path(folder), load(folder))]
    for _ in range(model.SUB_DEPTH):
        nearer, level = level, []
        for path, graph in nearer:
            for it in graph.get("items") or []:
                sub = it.get("sub")
                nxt = sibling(path, sub["task"]) if isinstance(sub, dict) and sub.get("task") else None
                if nxt is not None and nxt.resolve() not in seen:
                    seen.add(nxt.resolve())
                    level.append((nxt, load(nxt)))
        found += level
    return found


def holding(folder: Path, iid: str) -> list[str]:
    """The folders of the local subgraphs that have an item `iid`: a session may still use the
    old command for an item that went to a subgraph (fm TASK extract)."""
    return [path.name for path, graph in below(folder)
            if any(it.get("id") == iid for it in graph.get("items") or [])]


def _transient(exc) -> bool:
    """Worth asking again later (the sync's rule): 408, 429, 5xx, or not the hub's answer."""
    return exc.status in (408, 429) or exc.status >= 500 or \
        exc.code in ("bad_response", "redirect")


def _hub_summary(entry) -> dict | None:
    """A summary from one /subgraphs entry, or None when it is not one fm can use."""
    items = entry.get("items") if isinstance(entry, dict) else None
    if not isinstance(items, dict) or entry.get("status") not in _STATUSES:
        return None
    counts = {k: items.get(k) for k in ("total", "done", "waiting")}
    if not all(isinstance(v, int) and not isinstance(v, bool) for v in counts.values()):
        return None
    title = entry.get("title") if isinstance(entry.get("title"), str) else None
    return dict(counts, status=entry["status"], cycle=entry.get("cycle") is True,
                title=title, graph=entry.get("graph"))


def _snapshot_summary(sess, child: str) -> dict | None:
    """The summary of a hub graph from its snapshot, its items as recorded. None when the
    hub does not have it (or will not show it); a hub that cannot answer now raises."""
    from .hubclient import HubError
    try:
        body = sess.request("GET", "/api/v1/graphs/%s/snapshot" % child)[1]
    except HubError as exc:
        if _transient(exc):
            raise
        return None
    snap = (body or {}).get("snapshot") if isinstance(body, dict) else None
    if not isinstance(snap, dict) or not isinstance(snap.get("items"), list):
        return None
    summary = model.sub_status([it for it in snap["items"] if isinstance(it, dict)])
    task = snap.get("task") if isinstance(snap.get("task"), dict) else {}
    title = task.get("title") or task.get("key")
    summary.update(cycle=False, graph=child, title=title if isinstance(title, str) else None)
    return summary


def hub_summaries(sess, links: dict, gid: str | None) -> tuple[dict, set]:
    """({item id: summary}, {item ids whose graph the hub does not have}) for `links` (item
    id -> hub graph id). A published graph asks once for /subgraphs; a link the hub does not
    know yet (the snapshot with it is not sent yet), and every link of a graph that is not
    published, is read from the subgraph's snapshot. Raises HubUnreachable, NotSignedIn and
    a HubError worth repeating: the sync pauses on them as on any request."""
    from .hubclient import HubError
    sums, missing = {}, set()
    rest = dict(links)
    if gid and links:
        try:
            body = sess.request("GET", "/api/v1/graphs/%s/subgraphs" % gid)[1]
        except HubError as exc:
            if _transient(exc):
                raise
            body = None  # a hub without subgraphs, or the graph is gone: read each one
        entries = (body or {}).get("subgraphs") if isinstance(body, dict) else None
        for entry in entries if isinstance(entries, list) else []:
            iid = entry.get("item") if isinstance(entry, dict) else None
            if iid not in rest or entry.get("graph") != rest[iid]:
                continue
            if entry.get("available") is False:
                missing.add(iid)
                del rest[iid]
                continue
            summary = _hub_summary(entry)
            if summary is not None:
                sums[iid] = summary
                del rest[iid]
    for iid, child in rest.items():
        summary = _snapshot_summary(sess, child)
        if summary is None:
            missing.add(iid)
        else:
            sums[iid] = summary
    return sums, missing


def apply_hub(graph: dict, sums: dict) -> list[str]:
    """Set the items still linked to the same hub graph from `sums` (in place); the ids
    that changed."""
    last = len(graph.get("stages") or []) - 1
    links = hub_links(graph)
    changed = []
    for it in graph.get("items") or []:
        iid = it.get("id")
        if iid in sums and links.get(iid) == sums[iid].get("graph") \
                and apply(it, sums[iid], last):
            changed.append(iid)
    return changed


def refresh_hub(sess, graph: dict, folder: Path, gid: str | None,
                sums: dict | None = None) -> list[str]:
    """Recompute the items linked to hub graphs from the hub (in place) and remember which
    are unavailable since when; returns the ids that changed. Items with a local `task`
    are left alone. `sums` collects id -> summary. No request without hub links."""
    links = hub_links(graph)
    got, missing = hub_summaries(sess, links, gid) if links else ({}, set())
    if sums is not None:
        sums.update(got)
    changed = apply_hub(graph, got)
    if missing or unavailable_exists(folder):
        _remember(folder, missing, _task_links(graph))
    _remember_hub(folder, got)
    return changed


def _hub_file(folder: Path) -> Path:
    return _state_file(folder).with_name("hub.json")


def hub_seen(folder: Path) -> dict:
    """{item id: summary} as the last sync got them from the hub, for `fm show`."""
    try:
        data = json.loads(_hub_file(folder).read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}
    return data if isinstance(data, dict) else {}


def _remember_hub(folder: Path, sums: dict) -> None:
    if sums == hub_seen(folder):
        return
    path = _hub_file(folder)
    try:
        if sums:
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(json.dumps(sums, ensure_ascii=False, sort_keys=True).encode("utf-8"))
        elif path.exists():
            path.unlink()
    except OSError:
        pass  # a hint for fm show only


# ------------------------------------------------------------ fm show

def _counts(graph: dict, s: dict) -> str:
    out = text(graph, "counts") % (s["done"], s["total"])
    if s.get("waiting"):
        out += text(graph, "waiting") % s["waiting"]
    if s.get("cycle"):
        out += text(graph, "cycle")
    return out


def show_lines(graph: dict, folder: Path, only: list | None = None) -> list[str]:
    """The subgraph line of each linked item for `fm show`; refreshes local links (and,
    only when something changed, rewrites) the graph first. Hub links show what the last
    sync got (no network here). Returns the lines; the graph passed in is updated in place
    when it was rewritten."""
    hub = hub_links(graph)
    if not has_local_links(graph) and not hub:
        return []
    sums: dict = {}
    if has_local_links(graph):
        probe = copy.deepcopy(graph)
        if refresh_local(probe, folder, sums=sums):
            try:
                graph.clear()
                graph.update(store.update(folder, lambda g: "")[0])
            except GraphError:
                graph.clear()
                graph.update(probe)  # unwritable: still show the fresh state
    since = unavailable(folder)
    seen = hub_seen(folder) if hub else {}
    published = None  # asked only when a local link has no hub id
    lines = []
    for it in graph.get("items") or []:
        sub = it.get("sub")
        iid = it.get("id")
        if not isinstance(sub, dict) or (only and iid not in only):
            continue
        if sub.get("task"):
            s = sums.get(iid)
            state = text(graph, "gone") % (since.get(iid) or time.strftime("%Y-%m-%d")) \
                if s is None else _counts(graph, s)
            if not sub.get("hub"):
                if published is None:
                    published = _published_id(folder) is not None
                if published:
                    state += text(graph, "unpublished")
            lines.append(text(graph, "line") % (iid, sub["task"], state))
            continue
        s = seen.get(iid) if isinstance(seen.get(iid), dict) else None
        if s is not None and s.get("graph") != sub["hub"]:
            s = None
        name = (s or {}).get("title") or sub["hub"]
        if iid in since:
            lines.append(text(graph, "line") % (iid, name, text(graph, "gone") % since[iid]))
        elif s is not None:
            try:
                lines.append(text(graph, "line") % (iid, name, _counts(graph, s)))
            except (KeyError, TypeError):
                pass
        elif not _registered(folder):
            lines.append(text(graph, "line") % (iid, name, text(graph, "later")))
    return lines


def _registered(folder: Path) -> bool:
    """This graph is published (or its publish is on the way): the sync follows its hub
    links. Not published, nothing does yet."""
    if not store.hub_on():
        return False
    try:
        from . import hubstate
        return hubstate.find(hubstate.load_registry(), folder) is not None
    except Exception:
        return False
