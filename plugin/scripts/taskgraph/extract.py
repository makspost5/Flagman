"""`fm TASK extract GROUP`: the items of a group become a graph of their own.

In the old graph one item stands for
all that moved and follows the new graph (`sub`). Dependencies and conflicts between the moved items
go with them. Those across the border are joined on the one item that stays: what waited for a moved
item waits for all of them now, and what a moved item waited for holds the whole subgraph.
docs/hub/fixtures/extract-cases.json has the cases, which the pages follow too.
"""
from __future__ import annotations

import copy
import re
from pathlib import Path
from typing import NamedTuple

from . import model, store, subgraphs
from .model import GraphError


class Plan(NamedTuple):
    child: dict                # the new graph
    parent: dict               # the old graph after the change
    item: str                  # the id of the item that stands for the subgraph
    title: str                 # of the group
    moved: list[str]           # ids, in the graph's order
    inside: int                # dependencies that go along as they are
    waves: list[str]           # the titles of the frames the group comes after
    shared: list[tuple]        # (moved, outside, stage or None): the whole subgraph waits for it
    stricter: list[tuple]      # (outside, moved, stage or None): waits for the whole subgraph
    conflicts: list[tuple]     # (moved, outside)
    doing: list[str]           # moved items somebody works on


def plan(graph: dict, gid: str, name: str, home: str) -> Plan:
    """`name`: the folder of the new graph, `home`: the folder of this one, next to it. The graph
    is not changed."""
    problems = model.validate(graph)
    if problems:
        raise GraphError("; ".join(problems))
    group = next((g for g in graph.get("groups") or [] if g.get("id") == gid), None)
    if group is None:
        raise GraphError("unknown group '%s'" % gid)
    items = graph.get("items") or []
    inner = [it for it in items if it.get("group") == gid]
    if len(inner) < 2:
        raise GraphError("group %s has %s: a subgraph needs 2 or more"
                         % (gid, "1 item" if inner else "no items"))
    moved = {it["id"] for it in inner}
    title = group.get("title") or gid
    item = _free_id(gid, {it["id"] for it in items})  # also not a moved one: old commands name it

    shared = [(it["id"], d["id"], d.get("stage")) for it in inner for d in it.get("deps") or []
              if d["id"] not in moved]
    stricter = [(it["id"], d["id"], d.get("stage")) for it in items if it["id"] not in moved
                for d in it.get("deps") or [] if d["id"] in moved]
    across = [(c["a"], c["b"]) if c["a"] in moved else (c["b"], c["a"])
              for c in graph.get("conflicts") or [] if (c["a"] in moved) != (c["b"] in moved)]
    child = _child(graph, inner, moved, title, name, home)
    parent = _parent(graph, inner, moved, item, title, gid, name)
    _refuse_cycle(graph, parent, item, moved, gid)
    titles = {g["id"]: g.get("title") or g["id"] for g in graph.get("groups") or []}
    filled = {it.get("group") for it in items}  # an empty frame holds nobody
    waves = [titles[a] for a in (model.frames(graph).get(gid) or {}).get("after") or [] if a in filled]
    return Plan(child, parent, item, title, [it["id"] for it in inner],
                sum(len(it.get("deps") or []) for it in inner) - len(shared), waves,
                shared, stricter, across,
                [it["id"] for it in inner if it.get("status") in ("doing", "review", "wait-me")])


def _free_id(gid: str, taken: set) -> str:
    iid, n = gid, 2
    while iid in taken:
        iid, n = "%s-%d" % (gid, n), n + 1
    return iid


def _child(graph: dict, inner: list[dict], moved: set, title: str, name: str, home: str) -> dict:
    child = model.new_graph(name, title, graph.get("lang") or model.DEFAULT_LANG)
    child["stages"] = list(graph.get("stages") or [])
    for old in inner:
        it = copy.deepcopy(old)
        it["group"] = None
        it["deps"] = [d for d in it.get("deps") or [] if d["id"] in moved]
        if it.get("files"):
            it["files"] = [_from(home, f) for f in it["files"]]
        for link in it.get("links") or []:
            link["href"] = _from(home, link.get("href"))
        child["items"].append(it)
    used = {it.get("session") for it in inner}
    for ses in graph.get("sessions") or []:
        queue = [i for i in ses.get("queue") or [] if i in moved]
        if queue or ses.get("id") in used:
            # its notes stay where they are
            where = ses.get("dir") or "sessions/%s" % (ses.get("name") or ses["id"])
            child["sessions"].append(dict(copy.deepcopy(ses), queue=queue, dir=_from(home, where)))
    child["conflicts"] = [dict(c) for c in graph.get("conflicts") or []
                          if c["a"] in moved and c["b"] in moved]
    return child


def _from(home: str, path):
    """`path`, relative to the old folder, as seen from the new one."""
    if not isinstance(path, str) or not path or path[0] in "/\\~#?" or ":" in path:
        return path
    return "../%s/%s" % (home, path)


def _parent(graph: dict, inner: list[dict], moved: set, item: str, title: str, gid: str,
            name: str) -> dict:
    parent = copy.deepcopy(graph)
    sessions = {it.get("session") for it in inner}
    stand = {"id": item, "title": title, "group": gid,
             "session": sessions.pop() if len(sessions) == 1 else None,
             "stage": -1, "status": "todo", "wait": "",
             "deps": _joined([d for it in inner for d in it.get("deps") or [] if d["id"] not in moved]),
             "summary": "", "details": [], "links": [], "files": [], "sub": {"task": name}}
    subgraphs.apply(stand, model.sub_status(inner), len(graph.get("stages") or []) - 1)
    out: list[dict] = []
    for it in parent["items"]:
        if it["id"] in moved:
            if stand not in out:
                out.append(stand)
            continue
        if any(d["id"] in moved for d in it.get("deps") or []):
            deps, late = [], [dict(d, id=item) for d in it["deps"] if d["id"] in moved]
            for d in late:
                d.pop("stage", None)
            for d in it["deps"]:
                if d["id"] not in moved:
                    deps.append(d)
                elif late:
                    deps += _joined(late)
                    late = []
            it["deps"] = deps
        out.append(it)
    parent["items"] = out
    for ses in parent.get("sessions") or []:
        queue: list[str] = []
        for i in ses.get("queue") or []:
            i = item if i in moved else i
            if i not in queue:
                queue.append(i)
        ses["queue"] = queue
    conflicts: list[dict] = []
    for c in parent.get("conflicts") or []:
        if c["a"] in moved and c["b"] in moved:
            continue
        c = dict(c, a=item if c["a"] in moved else c["a"], b=item if c["b"] in moved else c["b"])
        same = next((x for x in conflicts if {x["a"], x["b"]} == {c["a"], c["b"]}), None)
        if same is None:
            conflicts.append(c)
        else:
            same["why"] = _words([same.get("why"), c.get("why")])
    parent["conflicts"] = conflicts
    return parent


def _joined(deps: list[dict]) -> list[dict]:
    """One dependency per item, the strictest: a hard one before a soft one (`part`), the whole
    item before a stage of it, a later stage before an earlier one."""
    order: list[str] = []
    by_id: dict[str, list[dict]] = {}
    for d in deps:
        if d["id"] not in by_id:
            order.append(d["id"])
        by_id.setdefault(d["id"], []).append(d)
    out = []
    for iid in order:
        same = by_id[iid]
        hard = [d for d in same if d.get("kind") != "part"]
        stages = [d.get("stage") for d in hard or same]
        dep: dict = {"id": iid}
        if None not in stages:
            dep["stage"] = max(stages)
        if not hard:
            dep["kind"] = "part"
        dep["note"] = _words([d.get("note") for d in same])
        out.append(dep)
    return out


def _words(texts: list) -> str:
    return "; ".join(dict.fromkeys(t for t in texts if t))


def _refuse_cycle(graph: dict, parent: dict, item: str, moved: set, gid: str) -> None:
    """The graph had no cycle, so one that is there now goes through the item that stands for the
    subgraph, between two other items: a moved one waits for the first and the last for a moved one."""
    for cycle in model.find_cycles(parent):
        nodes = cycle[:-1]  # its first one stands at the end too
        at = nodes.index(item)
        around = nodes[at + 1:] + nodes[:at]
        by_id = {it["id"]: it for it in graph["items"]}
        first = next(it["id"] for it in graph["items"] if it["id"] in moved
                     and any(d["id"] == around[0] for d in it.get("deps") or []))
        last = next(d["id"] for d in by_id[around[-1]].get("deps") or [] if d["id"] in moved)
        chain = [first] + around + [last]
        raise GraphError("cannot extract %s, the subgraph would wait for itself: %s" % (
            gid, ", ".join("%s waits for %s" % pair for pair in zip(chain, chain[1:]))))


# Not a folder name on Windows, or not the one that was asked for: the task folder may travel.
_ODD_NAME = re.compile(r"""[<>"|?*\x00-\x1f]|[. ]\Z|\A(?:con|prn|aux|nul|com\d|lpt\d)(?:\.|\Z)""", re.I)


def target(folder: Path, gid: str, name: str | None) -> Path:
    """The folder of the new graph, next to the old one; refused when there is something. `folder`
    is absolute: "." has no name and no parent."""
    folder = Path(folder)
    name = name or "%s-%s" % (folder.name, gid)
    again = "fm %s extract %s FOLDER" % (model.word(folder.name), model.word(gid))
    if not model.is_folder_name(name) or _ODD_NAME.search(name):
        raise GraphError("'%s' cannot be a folder name; give one: %s" % (name, again))
    out = folder.parent / name
    if out.exists() or out.is_symlink():
        raise GraphError("%s exists already; give another folder: %s" % (name, again))
    return out


def run(folder: Path, gid: str, new: Path) -> tuple[Plan, dict]:
    """Move the group to `new`: the new graph is written first, then the old one, both while the
    old one is locked; its text before that stays in taskgraph.js.bak. When the old graph cannot be
    written the new one is removed again. Returns the plan and the old graph as written."""
    folder, new = Path(folder), Path(new)
    made: list[Plan] = []
    before: list[bytes] = []

    def change(graph: dict) -> str:
        got = plan(graph, gid, new.name, folder.name)
        before.append((folder / store.FILE).read_bytes())
        try:
            new.mkdir()
        except OSError as exc:
            raise GraphError("cannot create %s: %s" % (new, exc.strerror or exc)) from None
        made.append(got)
        # the history goes to the hub with the graph: no folder names in it
        store.update(new, lambda _: "extracted: %d items" % len(got.moved), create=got.child)
        store.keep_copy(folder, before[0])
        graph.clear()
        graph.update(got.parent)
        return "extract %s: %d items to a subgraph" % (gid, len(got.moved))

    try:
        graph, _ = store.update(folder, change)
    except BaseException:
        # The folder is ours: it did not exist before. Stopped after the old graph was written
        # (Ctrl+C while the hub is told), it holds the only copy of the items and stays.
        if made and _still(folder / store.FILE, before[0]):
            _remove(new)
        raise
    return made[0], graph


def _still(path: Path, text: bytes) -> bool:
    try:
        return path.read_bytes() == text
    except OSError:
        return False  # not known: keep what there is


def _remove(new: Path) -> None:
    try:
        for name in (store.FILE, store.FILE + store.LOCK_SUFFIX):
            try:
                (new / name).unlink()
            except FileNotFoundError:
                pass
        new.rmdir()  # only when nothing else is in it
    except OSError:
        pass


_TEXT = {
    "en": {
        "head": "%s \u2192 subgraph %s, next to this graph",
        "moved": "moves: %s; one item stays here: %s",
        "inside": "dependencies between them stay as they are: %d",
        "shared": "become common: the whole subgraph waits for them, and it does not show them",
        "stricter": "become stricter: they wait for the whole subgraph",
        "waits": "%s waits for %s", "group": "group %s",
        "conflicts": "conflicts move to %s: %s",
        "doing": "in progress: %s; tell their sessions that the commands are fm %s ... now",
        "drafts": "unsent notes about them (draft %s) are to be sent or dropped before the move",
        "progress": "the subgraph counts as one item here, so the share of finished items changes",
        "notes": "notes and history of these items on the hub stay with the old graph",
    },
    "ru": {
        "head": "%s \u2192 подграф %s, рядом с этим графом",
        "moved": "уйдут: %s; здесь останется один пункт: %s",
        "inside": "связи между ними сохранятся: %d",
        "shared": "станут общими: их будет ждать весь подграф, а в нём самом их не видно",
        "stricter": "станут строже: будут ждать весь подграф",
        "waits": "%s ждёт %s", "group": "группу %s",
        "conflicts": "конфликты перейдут на %s: %s",
        "doing": "в работе: %s; скажите их сессиям, что команды теперь fm %s ...",
        "drafts": "неотправленные заметки о них (черновик %s) надо отправить или удалить до выноса",
        "progress": "подграф считается здесь одним пунктом, поэтому доля готового изменится",
        "notes": "заметки и история этих пунктов на хабе останутся в старом графе",
    },
}


def lines(graph: dict, got: Plan, new: str, on_hub: bool, drafts: list = ()) -> list[str]:
    """What the extraction changes, in the graph's language. `drafts`: the numbers of the note
    drafts about the moved items."""
    tr = _TEXT.get(graph.get("lang"), _TEXT["en"])
    stages = graph.get("stages") or []

    def waits(rows: list[tuple]) -> list[str]:
        return ["  " + tr["waits"] % (a, b if s is None else "%s@%s" % (b, stages[s])) for a, b, s in rows]

    out = [tr["head"] % (got.title, new), tr["moved"] % (", ".join(got.moved), got.item)]
    if got.inside:
        out.append(tr["inside"] % got.inside)
    if got.shared or got.waves:
        out.append(tr["shared"])
        out += waits(got.shared) + ["  " + tr["waits"] % (got.title, tr["group"] % w) for w in got.waves]
    if got.stricter:
        out.append(tr["stricter"])
        out += waits(got.stricter)
    if got.conflicts:
        out.append(tr["conflicts"] % (got.item, ", ".join("%s / %s" % c for c in got.conflicts)))
    if got.doing:
        out.append(tr["doing"] % (", ".join(got.doing), model.word(new)))
    if drafts:
        out.append(tr["drafts"] % ", ".join(map(str, drafts)))
    out.append(tr["progress"])
    if on_hub:
        out.append(tr["notes"])
    return out
