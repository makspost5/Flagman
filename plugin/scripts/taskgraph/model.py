"""Task graph file format, validation, stage/dep parsing, item states, summary."""
from __future__ import annotations

import json
import re
import unicodedata
from pathlib import Path, PureWindowsPath

STATUSES = ("todo", "doing", "wait-me", "review", "done")
LANGS = ("ru", "en")
DEFAULT_STAGES = {
    "ru": ["план", "код", "ревью", "PR", "влито", "готово"],
    "en": ["plan", "code", "review", "PR", "merged", "done"],
}
HEADER = "// Task graph data. Written by fm (Flagman); do not edit by hand.\n"
PREFIX = "window.TASKGRAPH = "
MAX_SUMMARY_LINES = 15
MAX_IDS_PER_LINE = 10
HISTORY_MAX = 100      # entries kept in `history`; older ones are dropped
HISTORY_MSG_MAX = 200  # characters of one entry's message


SUB_DEPTH = 8  # how deep a subgraph is followed; deeper (or a cycle) is taken as recorded
VERSION = 1  # taskgraph.js format; 1.x and 2.x releases read it, new fields stay optional


class GraphError(Exception):
    """Invalid graph file or invalid user input."""


DEFAULT_LANG = "en"


def new_graph(key: str, title: str, lang: str = DEFAULT_LANG) -> dict:
    return {
        "version": VERSION,
        "lang": lang,
        "task": {"key": key, "title": title, "links": [], "due": None,
                 "updated": None, "rev": 0},
        "stages": list(DEFAULT_STAGES.get(lang, DEFAULT_STAGES["en"])),
        "groups": [],
        "sessions": [],
        "items": [],
        "conflicts": [],
    }


def parse(text: str) -> dict:
    lines = text.lstrip("﻿").splitlines()
    while lines and lines[0].lstrip().startswith("//"):
        lines.pop(0)
    body = "\n".join(lines).strip()
    if not body.startswith(PREFIX.strip()):
        raise GraphError("not a taskgraph file: missing 'window.TASKGRAPH =' wrapper")
    body = body[len(PREFIX.strip()):].strip()
    if not body.endswith(";"):
        raise GraphError("not a taskgraph file: missing closing ';'")
    try:
        data = json.loads(body[:-1])
    except ValueError as exc:
        raise GraphError("not a taskgraph file: invalid JSON (%s)" % exc) from None
    if not isinstance(data, dict):
        raise GraphError("not a taskgraph file: top-level value is not an object")
    return data


def dump(graph: dict) -> str:
    return HEADER + PREFIX + json.dumps(graph, ensure_ascii=False, indent=1) + ";\n"


def frames(graph: dict) -> dict[str, dict]:
    """The groups drawn as frames (waves), by id, in their order."""
    return {g["id"]: g for g in graph.get("groups") or []
            if _is_id(g.get("id")) and g.get("frame") == 1}


def _frame_items(graph: dict) -> dict[str, list[dict]]:
    out: dict[str, list[dict]] = {gid: [] for gid in frames(graph)}
    for it in graph.get("items") or []:
        if it.get("id") is not None and it.get("group") in out:
            out[it["group"]].append(it)
    return out


def closed_frames(graph: dict) -> set[str]:
    """The frames with items, all of them done."""
    return {gid for gid, items in _frame_items(graph).items()
            if items and all(it.get("status") == "done" for it in items)}


def waiting_frames(graph: dict) -> dict[str, list[str]]:
    """The frames that wait, with the frames that hold them: those they name in `after` that
    have items not done yet. An empty frame holds nobody. Waiting is not passed on: a frame
    waits only for the frames it names."""
    all_frames, items, closed = frames(graph), _frame_items(graph), closed_frames(graph)
    out: dict[str, list[str]] = {}
    for gid, grp in all_frames.items():
        after = grp.get("after")
        held = [a for a in after if isinstance(a, str) and items.get(a) and a not in closed] \
            if isinstance(after, list) else []
        if held:
            out[gid] = held
    return out


def find_cycles(graph: dict) -> list[list[str]]:
    """Cycles over dependencies and frames together: an item of a frame waits for every frame
    its own one names, and a frame is closed by its items. Ids of items and of groups are two
    name spaces, so a node is (kind, id)."""
    all_frames = frames(graph)

    def after(gid) -> list[str]:
        value = (all_frames.get(gid) or {}).get("after") if isinstance(gid, str) else None
        return [a for a in value if isinstance(a, str) and a in all_frames and a != gid] \
            if isinstance(value, list) else []

    waves = _cycles_of({("group", gid): [("group", a) for a in after(gid)] for gid in all_frames})
    deps: dict[tuple, list[tuple]] = {}
    for it in graph.get("items") or []:
        if it.get("id") is None:
            continue
        node = deps.setdefault(("", it["id"]), [])
        node += [("", d.get("id")) for d in it.get("deps") or [] if d.get("id") != it["id"]]
        if not waves:  # else every item in them would report the same cycle again
            node += [("group", a) for a in after(it.get("group"))]
    if not waves:
        for gid, items in _frame_items(graph).items():
            deps[("group", gid)] = [("", it["id"]) for it in items]
    return [["group %s" % name if kind else name for kind, name in cycle]
            for cycle in waves + _cycles_of(deps)]


def _cycles_of(deps: dict[tuple, list[tuple]]) -> list[list[tuple]]:
    cycles: list[list[tuple]] = []
    state: dict[tuple, int] = {}  # 1 = on stack, 2 = finished
    stack: list[tuple] = []

    def visit(node: tuple) -> None:
        state[node] = 1
        stack.append(node)
        for nxt in deps.get(node, []):
            if nxt not in deps:
                continue
            if state.get(nxt) == 1:
                cycles.append(stack[stack.index(nxt):] + [nxt])
            elif state.get(nxt) is None:
                visit(nxt)
        stack.pop()
        state[node] = 2

    for node in list(deps):
        if state.get(node) is None:
            visit(node)
    return cycles


def _is_id(value) -> bool:
    return isinstance(value, str) and value != ""


SUB_HUB_ID = re.compile(r"^[a-z0-9]{1,64}\Z")


def word(text) -> str:
    """A key, an id or a folder name as one word of a command to paste into a shell: the rule of
    word() in graphmodel.js. They can come from someone else's file, so a character a shell may
    read as syntax becomes "_"."""
    s = str(text)
    if re.fullmatch(r"[\w.-]+", s):
        return s
    return '"%s"' % "".join(c if c.isalnum() or c in " ._/:#@+-" or unicodedata.category(c)[0] == "M"
                            else "_" for c in s)


def is_folder_name(name) -> bool:
    """A plain folder name: no path, no drive (`C:foo` leaves the directory on Windows)."""
    return (isinstance(name, str) and name not in ("", ".", "..") and ".." not in name
            and not any(c in name for c in "/\\:") and Path(name).name == name
            and PureWindowsPath(name).drive == "")


def _sub_problems(iid: str, sub) -> list[str]:
    """The link of an item to a subgraph: {task?, hub?, stage_before?}, at least one of
    task and hub. `task` is a folder name next to this graph's folder, never a path."""
    if not isinstance(sub, dict):
        return ["item '%s': sub must be an object" % iid]
    out: list[str] = []
    task, hub = sub.get("task"), sub.get("hub")
    if "task" not in sub and "hub" not in sub:
        out.append("item '%s': sub needs task or hub" % iid)
    if "task" in sub and not is_folder_name(task):
        out.append("item '%s': sub.task must be a folder name, not a path" % iid)
    if "hub" in sub and not (isinstance(hub, str) and SUB_HUB_ID.match(hub)):
        out.append("item '%s': sub.hub must be a graph id (a-z, 0-9, up to 64)" % iid)
    sb = sub.get("stage_before")
    if "stage_before" in sub and (not isinstance(sb, int) or isinstance(sb, bool)):
        out.append("item '%s': sub.stage_before must be an integer" % iid)
    return out


def _frame_problems(graph: dict, group_ids: set[str]) -> list[str]:
    out: list[str] = []
    framed = frames(graph)
    for g in graph.get("groups") or []:
        gid = g.get("id")
        if not _is_id(gid):
            continue
        if "frame" in g and (g["frame"] != 1 or isinstance(g["frame"], bool)):
            out.append("group '%s': frame must be 1" % gid)
            continue
        if "after" not in g:
            continue
        after = g["after"]
        if not isinstance(after, list) or not all(_is_id(a) for a in after):
            out.append("group '%s': after must be a list of group ids" % gid)
        elif after and gid not in framed:
            out.append("group '%s': waits for groups but is not a frame" % gid)
        else:
            for a in dict.fromkeys(after):
                if a == gid:
                    out.append("group '%s': waits for itself" % gid)
                elif a not in group_ids:
                    out.append("group '%s': waits for unknown group '%s'" % (gid, a))
                elif a not in framed:
                    out.append("group '%s': waits for '%s', which is not a frame" % (gid, a))
                elif after.count(a) > 1:
                    out.append("group '%s': waits for '%s' twice" % (gid, a))
    return out


def validate(graph: dict) -> list[str]:
    problems: list[str] = []
    version = graph.get("version")
    is_int = isinstance(version, int) and not isinstance(version, bool)
    if not (is_int and version == VERSION):
        if is_int and version > VERSION:
            problems.append("format version %d is newer than this fm reads (%d); "
                            "update the plugin" % (version, VERSION))
        else:
            problems.append("unknown format version %r (expected %d)" % (version, VERSION))
    lang = graph.get("lang")
    if lang not in LANGS:
        problems.append("unknown lang '%s' (expected one of %s)" % (lang, ", ".join(LANGS)))
    stages = graph.get("stages")
    if not (isinstance(stages, list) and len(stages) >= 2
            and all(isinstance(x, str) and x for x in stages)
            and len(set(stages)) == len(stages)):
        problems.append("stages must be a list of at least 2 unique non-empty strings")
        stages = stages if isinstance(stages, list) else []
    items = graph.get("items") or []
    seen: set[str] = set()
    for n, it in enumerate(items, 1):
        iid = it.get("id")
        if iid is None:
            problems.append("item #%d has no id" % n)
            continue
        if not _is_id(iid):
            problems.append("item #%d: id must be a non-empty string (got %r)" % (n, iid))
            continue
        if iid in seen:
            problems.append("duplicate item id '%s'" % iid)
        seen.add(iid)
    for kind, rows in (("group", graph.get("groups")), ("session", graph.get("sessions"))):
        for n, row in enumerate(rows or [], 1):
            if not _is_id(row.get("id")):
                problems.append("%s #%d: id must be a non-empty string (got %r)"
                                % (kind, n, row.get("id")))
    group_ids = {g.get("id") for g in graph.get("groups") or [] if _is_id(g.get("id"))}
    session_ids = {s.get("id") for s in graph.get("sessions") or [] if _is_id(s.get("id"))}
    problems.extend(_frame_problems(graph, group_ids))
    for it in items:
        iid = it.get("id")
        if not _is_id(iid):
            continue
        stage = it.get("stage")
        if isinstance(stage, str):
            problems.append("item '%s': unknown stage '%s' (stages: %s)"
                            % (iid, stage, ", ".join(stages)))
        elif not isinstance(stage, int) or isinstance(stage, bool) \
                or not -1 <= stage < len(stages):
            problems.append("item '%s': stage %r out of range (-1..%d)"
                            % (iid, stage, len(stages) - 1))
        if it.get("status") not in STATUSES:
            problems.append("item '%s': unknown status '%s'" % (iid, it.get("status")))
        if it.get("session") is not None and it["session"] not in session_ids:
            problems.append("item '%s': unknown session '%s'" % (iid, it["session"]))
        if it.get("group") is not None and it["group"] not in group_ids:
            problems.append("item '%s': unknown group '%s'" % (iid, it["group"]))
        if "sub" in it:
            problems.extend(_sub_problems(iid, it["sub"]))
        for d in it.get("deps") or []:
            did = d.get("id")
            if did == iid:
                problems.append("item '%s': depends on itself" % iid)
            elif did not in seen:
                problems.append("item '%s': dependency on unknown item '%s'" % (iid, did))
            else:
                dstage = d.get("stage")
                if isinstance(dstage, str):
                    problems.append("item '%s': dependency on '%s' has unknown stage '%s'"
                                    " (stages: %s)" % (iid, did, dstage, ", ".join(stages)))
                elif dstage is not None and (not isinstance(dstage, int)
                                           or not 0 <= dstage < len(stages)):
                    problems.append("item '%s': dependency on '%s' has stage %r out of range"
                                    % (iid, did, dstage))
    for s in graph.get("sessions") or []:
        for qid in s.get("queue") or []:
            if qid not in seen:
                problems.append("session '%s': queue has unknown item '%s'"
                                % (s.get("id"), qid))
    for c in graph.get("conflicts") or []:
        a, b = c.get("a"), c.get("b")
        for x in (a, b):
            if x not in seen:
                problems.append("conflict %s/%s: unknown item '%s'" % (a, b, x))
        if a == b:
            problems.append("conflict: item '%s' conflicts with itself" % a)
    for cyc in find_cycles(graph):
        problems.append("dependency cycle: " + " -> ".join(cyc))
    return problems


def stringify_ids(graph: dict) -> None:
    """Turn numeric ids (and references to them) into strings, in place."""
    def conv(value):
        is_num = isinstance(value, int) and not isinstance(value, bool)
        return str(value) if is_num else value

    def fix(row, *keys):
        if isinstance(row, dict):
            for k in keys:
                if k in row:
                    row[k] = conv(row[k])

    def rows(key):
        value = graph.get(key)
        return value if isinstance(value, list) else []

    for g in rows("groups"):
        fix(g, "id")
        if isinstance(g, dict) and isinstance(g.get("after"), list):
            g["after"] = [conv(a) for a in g["after"]]
    for s in rows("sessions"):
        fix(s, "id")
        if isinstance(s, dict) and isinstance(s.get("queue"), list):
            s["queue"] = [conv(q) for q in s["queue"]]
    for it in rows("items"):
        fix(it, "id", "group", "session")
        if isinstance(it, dict) and isinstance(it.get("deps"), list):
            for d in it["deps"]:
                fix(d, "id")
    for c in rows("conflicts"):
        fix(c, "a", "b")


def normalize_import(graph: dict) -> None:
    """Fill in what imported JSON may leave out, in place: stage names in
    items[].stage and deps[].stage become indexes, a missing version is the
    current one, a session `state` (no longer
    stored) is dropped, `frame` true or false of a group is 1 or nothing. Values that do not resolve are left for validate()."""
    def stage(value):
        if isinstance(value, str):
            try:
                return parse_stage(graph, value)
            except GraphError:
                pass
        return value

    graph.setdefault("version", VERSION)
    for it in graph.get("items") or []:
        if not isinstance(it, dict):
            continue
        if "stage" in it:
            it["stage"] = stage(it["stage"])
        for d in it.get("deps") or []:
            if isinstance(d, dict) and d.get("stage") is not None:
                d["stage"] = stage(d["stage"])
    for s in graph.get("sessions") or []:
        if isinstance(s, dict):
            s.pop("state", None)
    for g in graph.get("groups") or []:
        if isinstance(g, dict) and isinstance(g.get("frame"), bool):
            if g.pop("frame"):
                g["frame"] = 1


def history(graph: dict) -> list[dict]:
    """The well-formed entries of `history`, oldest first; a missing or hand-broken one is empty."""
    rows = graph.get("history")
    if not isinstance(rows, list):
        return []
    return [h for h in rows if isinstance(h, dict) and isinstance(h.get("msg"), str)]


def add_history(graph: dict, rev: int, at: str, msg: str) -> None:
    """Append one update to `history`, keeping the last HISTORY_MAX entries."""
    if len(msg) > HISTORY_MSG_MAX:
        msg = msg[:HISTORY_MSG_MAX - 1] + "…"
    rows = history(graph)
    rows.append({"rev": rev, "at": at, "msg": msg})
    graph["history"] = rows[-HISTORY_MAX:]


def history_lines(graph: dict, n: int) -> list[str]:
    rows = history(graph)[-n:]
    if not rows:
        return ["no history yet: it starts with the next change"]
    return ["rev %s  %s  %s" % (h.get("rev", "?"), str(h.get("at") or "").replace("T", " "),
                                h["msg"]) for h in rows]


def parse_stage(graph: dict, value: str) -> int:
    stages = graph.get("stages") or []
    v = str(value).strip()
    if v == "-" or v.lower() == "none":
        return -1
    for i, name in enumerate(stages):
        if name.casefold() == v.casefold():
            return i
    try:
        n = int(v)
    except ValueError:
        n = None
    if n is not None and 0 <= n < len(stages):
        return n
    raise GraphError("unknown stage '%s'; stages: %s (or a number 0-%d, or '-')"
                     % (value, ", ".join(stages), len(stages) - 1))


def parse_dep(graph: dict, spec: str) -> dict:
    rest = spec.strip()
    kind = None
    head, sep, tail = rest.rpartition(":")
    if sep:
        if tail != "part":
            raise GraphError("bad dependency '%s': only ':part' is allowed after ':'" % spec)
        kind = "part"
        rest = head
    iid, at, stage_text = rest.partition("@")
    if not iid:
        raise GraphError("bad dependency '%s': empty item id" % spec)
    dep: dict = {"id": iid}
    if at:
        dep["stage"] = parse_stage(graph, stage_text)
        if dep["stage"] < 0:
            raise GraphError("bad dependency '%s': dependency stage must be a real stage: %s"
                             % (spec, ", ".join(graph.get("stages") or [])))
    if kind:
        dep["kind"] = kind
    return dep


def _dep_met(by_id: dict, last: int, dep: dict) -> bool:
    target = by_id.get(dep.get("id"))
    if target is None:
        return False
    need = last if dep.get("stage") is None else dep["stage"]
    return target.get("status") == "done" or target.get("stage", -1) >= need


def item_states(graph: dict) -> dict[str, str]:
    items = [it for it in graph.get("items") or [] if it.get("id") is not None]
    by_id = {it["id"]: it for it in items}
    last = len(graph.get("stages") or []) - 1
    held = waiting_frames(graph)
    states: dict[str, str] = {}
    for it in items:
        status = it.get("status")
        if status in ("done", "wait-me", "doing", "review"):
            states[it["id"]] = status
            continue
        hard = [d for d in it.get("deps") or [] if d.get("kind") != "part"]
        met = it.get("group") not in held and all(_dep_met(by_id, last, d) for d in hard)
        states[it["id"]] = "ready" if met else "blocked"
    return states


def session_states(graph: dict) -> dict[str, str]:
    """A session's state follows its items (assigned by `session` or listed in its queue):
    any waiting on the user -> wait-me, any in progress -> doing, all done -> done,
    any in review -> review, otherwise (or no items) todo. A stored `state` field is ignored."""
    states = item_states(graph)
    result: dict[str, str] = {}
    for s in graph.get("sessions") or []:
        sid = s.get("id")
        mine = [it["id"] for it in graph.get("items") or []
                if it.get("id") is not None and it.get("session") == sid]
        mine += [q for q in s.get("queue") or [] if q in states and q not in mine]
        got = [states[i] for i in mine]
        if "wait-me" in got:
            state = "wait-me"
        elif "doing" in got:
            state = "doing"
        elif got and all(x == "done" for x in got):
            state = "done"
        elif "review" in got:
            state = "review"
        else:
            state = "todo"
        result[sid] = state
    return result


def frame_progress(items: list[dict]) -> str:
    return "%d/%d" % (sum(1 for it in items if it.get("status") == "done"), len(items))


def held_by(graph: dict, it: dict) -> list[str]:
    """What holds an item that is not started: "G (Group) 1/4" for every frame its own waits for."""
    if it.get("status") != "todo":
        return []
    all_frames, items = frames(graph), _frame_items(graph)
    return ["%s%s %s" % (a, " (%s)" % all_frames[a]["title"]
                         if all_frames[a].get("title") not in (None, "", a) else "",
                         frame_progress(items[a]))
            for a in waiting_frames(graph).get(it.get("group"), [])]


def _ids(ids: list[str]) -> str:
    shown = ids[:MAX_IDS_PER_LINE]
    text = ", ".join(shown)
    if len(ids) > len(shown):
        text += " (+%d more)" % (len(ids) - len(shown))
    return text


def summary_lines(graph: dict) -> list[str]:
    task = graph.get("task", {})
    lines = ["%s - %s (rev %s)" % (task.get("key"), task.get("title"), task.get("rev", 0))]
    items = [it for it in graph.get("items") or [] if it.get("id") is not None]
    if not items:
        lines.append("no items yet")
        return lines
    states = item_states(graph)
    lines.append("done %d/%d" % (sum(1 for s in states.values() if s == "done"), len(items)))
    order = [it["id"] for it in items]

    def with_state(name: str) -> list[str]:
        return [i for i in order if states[i] == name]

    for label, name in (("waiting on user", "wait-me"), ("in progress", "doing"),
                        ("in review", "review"), ("ready to start", "ready")):
        ids = with_state(name)
        if ids:
            lines.append("%s: %s" % (label, _ids(ids)))
    blocked = with_state("blocked")
    held = waiting_frames(graph)
    if blocked:
        by_id = {it["id"]: it for it in items}
        last = len(graph.get("stages") or []) - 1
        parts = []
        for bid in blocked[:MAX_IDS_PER_LINE]:
            missing = [d["id"] for d in by_id[bid].get("deps") or []
                       if d.get("kind") != "part" and not _dep_met(by_id, last, d)]
            missing += ["group %s" % a for a in held.get(by_id[bid].get("group"), [])]
            parts.append("%s (needs %s)" % (bid, ", ".join(missing)))
        extra = len(blocked) - len(parts)
        lines.append("blocked: " + ", ".join(parts)
                     + (" (+%d more)" % extra if extra > 0 else ""))
    in_frames = _frame_items(graph)
    if in_frames:
        lines.append("frames: " + _ids([
            "%s %s%s" % (gid, frame_progress(own) if own else "empty",
                         " (waits for %s)" % ", ".join(held[gid]) if own and gid in held else "")
            for gid, own in in_frames.items()]))
    sessions = [s for s in graph.get("sessions") or [] if s.get("id") is not None]
    if sessions:
        ses_states = session_states(graph)
        lines.append("sessions: " + _ids(["%s %s" % (s.get("name") or s["id"], ses_states[s["id"]])
                                          for s in sessions]))
    return lines[:MAX_SUMMARY_LINES]


def sub_status(items: list[dict]) -> dict:
    """The status of a subgraph from its items (hub rule, fixture subgraph-status.json).

    No items or nothing started is todo; all done is done; all done or review with at least
    one review is review; anything else started is doing. A todo item with a stage of 0 or
    more counts as started (a missing stage is -1). wait-me items are only counted: a parent
    never gets wait-me from a subgraph."""
    total = len(items)
    done = sum(1 for i in items if i.get("status") == "done")
    review = sum(1 for i in items if i.get("status") == "review")
    waiting = sum(1 for i in items if i.get("status") == "wait-me")
    started = any(i.get("status") != "todo" or i.get("stage", -1) >= 0 for i in items)
    if total == 0:
        status = "todo"
    elif done == total:
        status = "done"
    elif done + review == total:
        status = "review"
    elif started:
        status = "doing"
    else:
        status = "todo"
    return {"status": status, "total": total, "done": done, "waiting": waiting}
