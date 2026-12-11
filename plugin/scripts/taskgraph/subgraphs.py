"""Linking an item to a subgraph: parsing the target of `fm TASK sub ID TARGET` and the cycle
check over local graphs. No network: a hub graph is only recorded by its id."""
from __future__ import annotations

import re
from pathlib import Path

from . import model, store
from .model import GraphError

_HUB_URL = re.compile(r"^https?://[^\s]+/g/([^/?#\s]+)/?(?:[?#].*)?$")
_HUB_ID = model.SUB_HUB_ID


def sibling(folder: Path, name: str) -> Path | None:
    """The task folder `name` next to `folder` (same .tasks directory), if it holds a graph.
    Only a plain folder name qualifies; a path never leaves the .tasks directory."""
    if not isinstance(name, str) or not name or name in (".", "..") \
            or any(c in name for c in "/\\") or ".." in name:
        return None
    cand = Path(folder).parent / name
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
