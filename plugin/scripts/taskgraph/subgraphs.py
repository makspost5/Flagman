"""Linking an item to a subgraph: parsing the target of `fm TASK sub ID TARGET` and the cycle
check over local graphs. No network: a hub graph is only recorded by its id."""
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
    the deeper items as recorded and marks the summary `cycle`."""
    child = sibling(folder, name)
    if child is None:
        return None
    try:
        graph = store.load(child)
    except GraphError:
        return None
    cycle = child.resolve() in seen or depth + 1 > model.SUB_DEPTH
    if not cycle:
        refresh_local(graph, child, seen, depth + 1)
    summary = model.sub_status([it for it in graph.get("items") or []
                                if it.get("id") is not None])
    if cycle:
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


def _remember(folder: Path, missing: set) -> None:
    """Keep the "unavailable since" dates: set for new misses, cleared for returned ones."""
    old = unavailable(folder)
    today = time.strftime("%Y-%m-%d")
    new = {i: old.get(i) or today for i in missing}
    if new == old:
        return
    path = _state_file(folder)
    try:
        if new:
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(json.dumps(new, ensure_ascii=False, sort_keys=True),
                            encoding="utf-8", newline="\n")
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
        _remember(folder, missing)
    return changed


def unavailable_exists(folder: Path) -> bool:
    try:
        return _state_file(folder).is_file()
    except Exception:
        return False


def notes(graph: dict, ids: list[str]) -> list[str]:
    """History lines for the changed items: "A3: done <- подграф PAY-RETRY"."""
    by_id = {it.get("id"): it for it in graph.get("items") or []}
    return ["%s: %s ← подграф %s" % (i, by_id[i].get("status"), by_id[i]["sub"]["task"])
            for i in ids]


def show_lines(graph: dict, folder: Path, only: list | None = None) -> list[str]:
    """The subgraph line of each linked item for `fm show`; refreshes (and, only when
    something changed, rewrites) the graph first. Returns the lines; the graph passed in
    is updated in place when it was rewritten."""
    if not has_local_links(graph):
        return []
    sums: dict = {}
    probe = copy.deepcopy(graph)
    if refresh_local(probe, folder, sums=sums):
        try:
            graph.clear()
            graph.update(store.update(folder, lambda g: "")[0])
        except GraphError:
            graph.clear()
            graph.update(probe)  # unwritable: still show the fresh state
    since = unavailable(folder)
    lines = []
    for it in graph.get("items") or []:
        sub = it.get("sub")
        iid = it.get("id")
        if not isinstance(sub, dict) or not sub.get("task") or (only and iid not in only):
            continue
        s = sums.get(iid)
        head = "%s ▸ подграф %s: " % (iid, sub["task"])
        if s is None:
            lines.append(head + "недоступен с %s" % (since.get(iid) or time.strftime("%Y-%m-%d")))
            continue
        text = "%d из %d" % (s["done"], s["total"])
        if s["waiting"]:
            text += " · ждут: %d" % s["waiting"]
        if s.get("cycle"):
            text += " · цикл"
        lines.append(head + text)
    return lines
