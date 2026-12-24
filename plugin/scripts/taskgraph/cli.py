"""The `fm` command: one short command per graph update, one short line of output."""
from __future__ import annotations

import functools
import html
import json
import os
import re
import sys
import unicodedata
import urllib.parse
import webbrowser
from pathlib import Path

from . import extract, model, sandbox, settings, store, subgraphs
from .model import GraphError

USAGE = """\
usage: fm [--root DIR] TASK COMMAND [ARGS]   (arguments are key=value)
       fm --version
       fm hub login [URL] | hub logout | hub config [notes=POLICY] [ca_file=PATH]
       fm hub publish [TASK] [--overwrite] | hub link [TASK] | hub status [TASK]
       fm hub unpublish [TASK] [--delete]
       fm hub pull GRAPH FOLDER | hub pull [TASK]   [--overwrite]   take a graph from the hub
       fm hub migrate [DIR...] [--dry-run]   publish every graph found under the folders
       fm hub install --local [--port N] [--from ARCHIVE] [--release X.Y.Z] [--switch] [--new-key]
              [--autostart | --no-autostart]
       fm hub install --team URL   a hub for yourself on this machine, or your team's hub
       fm hub start | hub stop | hub open [--print] | hub uninstall [--purge] [--yes]   the local hub
       fm hub autostart [on | off]   start the local hub when you log in to the computer
       fm hub backup [PATH] | hub restore FILE [--from URL] [--yes]   copies of the local hub's database
       fm config [KEY=VALUE]...   settings outside Claude Code; KEY= goes back to the default
       fm skill DIR               install the skill for another agent, e.g. ~/.agents/skills
  init TITLE [lang=en|ru] [due=YYYY-MM-DD] [link=LABEL|HREF]...
  import FILE.json
  start ID | done ID | ask ID QUESTION | next ID [status=]   [summary=] on each
         start: status=doing; done: status=done; ask: status=wait-me with the question;
         next: the next stage is finished, status=doing (done at the last stage)
  set ID [stage=] [status=] [wait=] [summary=] [title=] [group=] [session=]
         [link=[LABEL|]URL | link=-URL]... [detail=TEXT]...
         link= adds a link (the task, the pull request) or renames it, link=-URL removes it;
         detail= replaces the description, empty clears it
  add ID TITLE [group= session= stage= status= after=DEP,DEP summary= wait=]
         [detail=TEXT]... [file=PATH]... [link=LABEL|HREF]...
  rm ID
  sub ID TARGET|-         link an item to a subgraph (a task folder next to this one, a hub
         graph URL or id); its status then follows the subgraph (no manual status or
         stage). sub ID -  unlinks
  dep ID (+DEP | -DEPID)... [note=TEXT]      DEP is ID[@STAGE][:part]
  group ID [title=] [estimate=] [frame=on|off] [after=ID,ID]
         frame=on draws the group's items inside a frame (a wave of work); after= makes it
         wait until every item of those groups is done, empty waits for nobody
  extract GROUP [FOLDER] [--dry-run]    move the items of a group to a graph of their own next to
         this one, by default TASK-GROUP; one item linked to it stays. --dry-run only shows
         what changes
  session ID [name= dir= note= queue=a,b,c]
  conflict A B WHY      add;  conflict A B -   remove
  show [ID...] | check    show ID: the items, with their hub journal entries
  note ID KIND TEXT       a note to the hub journal (ID - : the whole graph); KIND is
         decision, question, answer, handoff or blocker
  note | note confirm N... | note drop N...    drafts of notes and the notes not sent yet
  log [n=20]              the last changes, oldest first
  open [--no-browser] [--local]  open the graph: its hub page once published, else the
                          page copied next to taskgraph.js (--local: always that one)
"""

# hubcli.COMMANDS and GRAPH_COMMANDS, without importing it
HUB_COMMANDS = ("login", "logout", "config", "publish", "link", "status", "unpublish", "sync",
                "pull", "migrate", "install", "start", "stop", "open", "uninstall", "backup", "restore",
                "autostart")
HUB_GRAPH_COMMANDS = ("publish", "link", "status", "unpublish", "pull")
_KEY = re.compile(r"^([a-z]+)=(.*)$", re.DOTALL)
_DATE = re.compile(r"^\d{4}-\d{2}-\d{2}$")


class UsageError(Exception):
    """Bad command line: print usage, exit 2 (one line only if usage is False)."""

    def __init__(self, message: str, usage: bool = True) -> None:
        super().__init__(message)
        self.usage = usage


def _unknown_key(cmd: str, key: str, allowed: set[str]) -> UsageError:
    return UsageError("unknown key '%s' for %s (allowed: %s)"
                      % (key, cmd, ", ".join(sorted(allowed)) or "none"), usage=False)


def _parse_args(args: list[str], allowed: set[str], repeat: set[str] = frozenset(),
                min_pos: int = 0, max_pos: int | None = None, cmd: str = "this command"):
    pos: list[str] = []
    opts: dict[str, list[str]] = {}
    for a in args:
        m = _KEY.match(a)
        if m and m.group(1) in allowed:
            opts.setdefault(m.group(1), []).append(m.group(2))
        else:  # also a title or text that merely looks like key=value
            pos.append(a)
    for k, vals in opts.items():
        if len(vals) > 1 and k not in repeat:
            raise UsageError("'%s=' given more than once" % k)
    if max_pos is not None and len(pos) > max_pos:
        # a key=word is a typo only when no free positional slot is left for it
        for a in reversed(pos):
            m = _KEY.match(a)
            if m:
                raise _unknown_key(cmd, m.group(1), allowed)
    if len(pos) < min_pos or (max_pos is not None and len(pos) > max_pos):
        raise UsageError("wrong number of arguments")
    return pos, opts


def _one(opts: dict[str, list[str]], key: str):
    return opts[key][0] if key in opts else None


def _split_list(text: str) -> list[str]:
    return [p.strip() for p in text.split(",") if p.strip()]


def _link(text: str) -> dict:
    label, sep, href = text.partition("|")
    if not sep:
        return {"label": text, "href": text}
    if "://" in label and "://" not in href:
        raise UsageError("the label goes before the address: link=LABEL|URL (a | inside an "
                         "address is written %%7C), not link=%s" % text)
    return {"label": label.strip(), "href": href.strip()}


def _change_link(it: dict, text: str) -> str:
    """One `link=` of `fm set`: add a link, rename the one with the same address, or with a
    leading "-" remove it. Returns the words for the history."""
    links = it.get("links") or []
    if text[:1] == "-":
        href = text[1:].strip()
        kept = [x for x in links if x.get("href") != href]
        if len(kept) == len(links):
            raise GraphError("item '%s' has no link '%s'" % (it.get("id"), href))
        it["links"] = kept
        return "link=-%s" % href
    new = _link(text)
    old = next((x for x in links if x.get("href") == new["href"]), None)
    if old is None:
        links.append(new)
    elif "|" in text:
        old["label"] = new["label"]
    it["links"] = links
    return "link=%s" % new["label"]


def _find_item(graph: dict, iid: str) -> dict:
    for it in graph.get("items") or []:
        if it.get("id") == iid:
            return it
    raise UnknownItem(iid)


def _item_lines(graph: dict, it: dict) -> list[str]:
    """`fm show ID`: the item as the owner wrote it."""
    stages = graph.get("stages") or []
    st = it.get("stage", -1)
    stage = stages[st] if isinstance(st, int) and 0 <= st < len(stages) else "-"
    lines = ["%s - %s (%s/%s%s)" % (it.get("id"), it.get("title"), stage, it.get("status"),
                                    ", session %s" % it["session"] if it.get("session") else "")]
    if it.get("status") == "wait-me" and it.get("wait"):
        lines.append("  waits on the user: %s" % it["wait"])
    for held in model.held_by(graph, it):
        lines.append("  waits for group %s" % held)
    if it.get("summary"):
        lines.append("  summary: %s" % it["summary"])
    return lines


def _last(graph: dict) -> int:
    return len(graph.get("stages") or []) - 1


def _check_status(value: str) -> str:
    if value not in model.STATUSES:
        raise GraphError("unknown status '%s'; statuses: %s"
                         % (value, ", ".join(model.STATUSES)))
    return value


class UnknownItem(GraphError):
    """No such item in the graph; it may have gone to a subgraph (see _run)."""

    def __init__(self, iid: str) -> None:
        super().__init__("unknown item '%s'" % iid)
        self.iid = iid


class LinkedItem(GraphError):
    """A hand status change on an item that follows a subgraph; _run adds the task name."""

    def __init__(self, iid: str, sub: dict) -> None:
        super().__init__("")
        self.iid = iid
        self.what = sub.get("task") or sub.get("hub")


def _refuse_linked(it: dict) -> None:
    if isinstance(it.get("sub"), dict):
        raise LinkedItem(it.get("id"), it["sub"])


def _apply_stage_status(graph: dict, it: dict, stage, status, wait) -> list[str]:
    """Shared by `set` and `add`; returns "key=value" words for the message."""
    old_status = it.get("status")
    words: list[str] = []
    if stage is not None:
        it["stage"] = model.parse_stage(graph, stage)
        words.append("stage=%s" % stage)
        if it["stage"] == _last(graph) and status is None:
            it["status"] = "done"
    if status is not None:
        it["status"] = _check_status(status)
        words.append("status=%s" % status)
        if status == "done":
            it["stage"] = _last(graph)
    elif it.get("status") == "done" and stage is not None:
        words.append("status=done")
    if wait is not None:
        it["wait"] = wait
        words.append("wait=%s" % wait)
    elif old_status == "wait-me" and it.get("status") != "wait-me":
        it["wait"] = ""
    return words


# ---------------------------------------------------------------- commands

def _cmd_init(folder: Path, args: list[str]):
    pos, o = _parse_args(args, {"lang", "due", "link"}, {"link"}, 1, 1, "init")
    lang = _one(o, "lang")
    # Empty, or the skill's ${user_config.lang} left unsubstituted: the setting, or en.
    lang = settings.clean(lang) or settings.get("lang") or model.DEFAULT_LANG
    if lang not in model.LANGS:
        raise GraphError("unknown lang '%s' (expected one of %s)"
                         % (lang, ", ".join(model.LANGS)))
    due = _one(o, "due")
    if due is not None and not _DATE.match(due):
        raise GraphError("bad due '%s'; expected YYYY-MM-DD" % due)
    if (folder / store.FILE).exists():
        raise GraphError("%s already exists in %s" % (store.FILE, folder))
    key = folder.resolve().name
    graph = model.new_graph(key, pos[0], lang)
    graph["task"]["due"] = due
    graph["task"]["links"] = [_link(x) for x in o.get("link", [])]

    def change(_g: dict) -> str:
        return "created %s (%s)" % (store.FILE, ", ".join(graph["stages"]))

    return store.update(folder, change, create=graph)


def _cmd_import(folder: Path, args: list[str]):
    pos, _ = _parse_args(args, set(), min_pos=1, max_pos=1, cmd="import")
    try:
        with open(pos[0], "r", encoding="utf-8-sig") as fh:
            new = json.load(fh)
    except OSError as exc:
        raise GraphError("cannot read %s: %s" % (pos[0], exc)) from None
    except ValueError as exc:
        raise GraphError("invalid JSON in %s: %s" % (pos[0], exc)) from None
    if not isinstance(new, dict):
        raise GraphError("%s: top-level value is not an object" % pos[0])
    has_graph = (folder / store.FILE).exists()
    old = store.load(folder) if has_graph else {}
    rev = int((old.get("task") or {}).get("rev") or 0)
    past = model.history(old) if has_graph else None  # the history goes on across an import
    task = new.get("task")
    if task is not None and not isinstance(task, dict):
        raise GraphError("%s: 'task' is not an object" % pos[0])

    def change(graph: dict) -> str:
        graph.clear()
        graph.update(new)
        model.stringify_ids(graph)
        model.normalize_import(graph)
        graph.setdefault("task", {})["rev"] = rev
        if past is not None:
            graph["history"] = past
        return "imported %d items" % len(graph.get("items") or [])

    try:
        return store.update(folder, change, create=None if has_graph else {})
    except (AttributeError, TypeError, KeyError) as exc:
        raise GraphError("%s: malformed graph (%s)" % (pos[0], exc)) from None


def _cmd_set(folder: Path, args: list[str]):
    pos, o = _parse_args(args, {"stage", "status", "wait", "summary", "title", "group",
                                "session", "link", "detail"}, {"link", "detail"}, 1, 1, "set")
    if not o:
        raise UsageError("set needs at least one key=value")
    for text in o.get("link", []):
        if not (text[1:] if text[:1] == "-" else text.rpartition("|")[2]).strip():
            raise UsageError("link needs an address: link=URL, link=LABEL|URL or link=-URL")

    def change(graph: dict) -> str:
        it = _find_item(graph, pos[0])
        if "status" in o or "stage" in o:
            _refuse_linked(it)  # a stage can finish the item, so it counts as a status change
        words = _apply_stage_status(graph, it, _one(o, "stage"), _one(o, "status"),
                                    _one(o, "wait"))
        for key in ("summary", "title"):
            if key in o:
                it[key] = o[key][0]
                words.append("%s=%s" % (key, o[key][0]))
        for key in ("group", "session"):
            if key in o:
                it[key] = o[key][0] or None
                words.append("%s=%s" % (key, o[key][0]))
        words += [_change_link(it, text) for text in o.get("link", [])]
        if "detail" in o:
            it["details"] = [x for x in o["detail"] if x.strip()]
            words.append("detail (%d)" % len(it["details"]))
        return "set %s %s" % (pos[0], " ".join(words))

    return store.update(folder, change)


def _shortcut(name: str, folder: Path, args: list[str]):
    """start / done / ask / next: common `set` updates without stage names or indexes."""
    allowed = {"summary"} | ({"status"} if name == "next" else set())
    npos = 2 if name == "ask" else 1
    pos, o = _parse_args(args, allowed, min_pos=npos, max_pos=npos, cmd=name)

    def change(graph: dict) -> str:
        it = _find_item(graph, pos[0])
        _refuse_linked(it)
        stage = status = wait = None
        if name == "start":
            status = "doing"
        elif name == "done":
            status = "done"
        elif name == "ask":
            if not pos[1].strip():
                raise UsageError("ask needs a question", usage=False)
            status, wait = "wait-me", pos[1]
        else:  # next
            cur = it.get("stage", -1)
            cur = cur if isinstance(cur, int) else -1
            if cur >= _last(graph):
                raise GraphError("item '%s' is already at the last stage" % pos[0])
            stage = graph["stages"][cur + 1]
            status = _one(o, "status")
            if status is None and cur + 1 < _last(graph):
                status = "doing"
        words = _apply_stage_status(graph, it, stage, status, wait)
        if "summary" in o:
            it["summary"] = o["summary"][0]
            words.append("summary=%s" % o["summary"][0])
        return "%s %s %s" % (name, pos[0], " ".join(words))

    return store.update(folder, change)


def _cmd_add(folder: Path, args: list[str]):
    pos, o = _parse_args(args, {"group", "session", "stage", "status", "after", "summary",
                                "wait", "detail", "file", "link"},
                         {"detail", "file", "link"}, 2, 2, "add")

    def change(graph: dict) -> str:
        it = {"id": pos[0], "title": pos[1], "group": _one(o, "group") or None,
              "session": _one(o, "session") or None, "stage": -1, "status": "todo",
              "wait": "", "deps": [], "summary": _one(o, "summary") or "",
              "details": list(o.get("detail", [])),
              "links": [_link(x) for x in o.get("link", [])],
              "files": list(o.get("file", []))}
        _apply_stage_status(graph, it, _one(o, "stage"), _one(o, "status"),
                            _one(o, "wait"))
        for spec in _split_list(_one(o, "after") or ""):
            dep = model.parse_dep(graph, spec)
            dep["note"] = ""
            it["deps"].append(dep)
        graph.setdefault("items", []).append(it)
        return "added %s '%s'" % (pos[0], pos[1])

    return store.update(folder, change)


def _cmd_rm(folder: Path, args: list[str]):
    pos, _ = _parse_args(args, set(), min_pos=1, max_pos=1, cmd="rm")

    def change(graph: dict) -> str:
        it = _find_item(graph, pos[0])
        refs: list[str] = []
        users = [o["id"] for o in graph["items"]
                 if any(d.get("id") == pos[0] for d in o.get("deps") or [])]
        if users:
            refs.append("dependency of " + ", ".join(users))
        queues = [s["id"] for s in graph.get("sessions") or []
                  if pos[0] in (s.get("queue") or [])]
        if queues:
            refs.append("in queue of session " + ", ".join(queues))
        confl = [c["b"] if c.get("a") == pos[0] else c["a"]
                 for c in graph.get("conflicts") or [] if pos[0] in (c.get("a"), c.get("b"))]
        if confl:
            refs.append("conflicts with " + ", ".join(confl))
        if refs:
            raise GraphError("cannot remove %s: %s; remove those first"
                             % (pos[0], "; ".join(refs)))
        graph["items"].remove(it)
        return "removed %s" % pos[0]

    return store.update(folder, change)


def _cmd_dep(folder: Path, args: list[str]):
    pos, o = _parse_args(args, {"note"}, min_pos=2, cmd="dep")
    iid, specs = pos[0], pos[1:]
    for s in specs:
        m = _KEY.match(s)
        if m:
            raise _unknown_key("dep", m.group(1), {"note"})
        if s[:1] not in ("+", "-") or len(s) < 2:
            raise UsageError("dependency '%s' must start with + or -" % s)

    def change(graph: dict) -> str:
        it = _find_item(graph, iid)
        deps = it.setdefault("deps", [])
        words = []
        for s in specs:
            if s[0] == "-":
                before = len(deps)
                deps[:] = [d for d in deps if d.get("id") != s[1:]]
                if len(deps) == before:
                    raise GraphError("item '%s' has no dependency on '%s'" % (iid, s[1:]))
            else:
                dep = model.parse_dep(graph, s[1:])
                dep["note"] = _one(o, "note") or ""
                deps[:] = [d for d in deps if d.get("id") != dep["id"]]
                deps.append(dep)
            words.append(s)
        return "dep %s %s" % (iid, " ".join(words))

    return store.update(folder, change)


def _cmd_sub(folder: Path, args: list[str], err=None):
    pos, _ = _parse_args(args, set(), min_pos=2, max_pos=2, cmd="sub")
    iid, target = pos
    if target != "-":
        # the hub is asked before the graph is locked: a slow hub must not hold up other writers
        _find_item(store.load(folder), iid)
        warning = subgraphs.check_hub(folder, subgraphs.parse_target(target, folder),
                                      "flagman-fm/%s" % _plugin_version())
        if warning and err is not None:
            err.write("warning: %s\n" % warning)
            if sandbox.active():
                err.write(sandbox.HUB_HINT)

    def change(graph: dict) -> str:
        it = _find_item(graph, iid)
        if target == "-":
            if "sub" not in it:
                raise GraphError("item '%s' has no subgraph link" % iid)
            del it["sub"]  # the status stays as last computed and is kept by hand again
            return subgraphs.text(graph, "unlinked") % iid
        sub = subgraphs.parse_target(target, folder)
        subgraphs.check_cycle(folder, sub)
        it["sub"] = sub
        # the history goes to the hub with the snapshot: a hub id, never a folder name
        return subgraphs.text(graph, "linked") % (iid, sub.get("hub") or
                                                  subgraphs.text(graph, "local"))

    return store.update(folder, change)


def _change_frame(groups: list[dict], grp: dict, frame: str | None, after: str | None) -> str:
    """frame= and after= of `fm group`; returns what goes to the history."""
    if frame not in (None, "on", "off"):
        raise GraphError("frame must be on or off")
    words = ""
    if after is not None:
        names = _split_list(after)
        if names and frame == "off":
            raise GraphError("after= needs a frame; drop frame=off")
        grp.pop("after", None)
        if names:
            grp["after"] = names
            for g in groups:  # both ends of the link are frames
                if g is grp or g.get("id") in names:
                    g["frame"] = 1
        words += " after=%s" % ",".join(names)
    if frame == "on":
        grp["frame"] = 1
        words += " frame=on"
    elif frame == "off":
        if grp.get("after"):
            raise GraphError("group '%s' waits for %s; drop that first: after="
                             % (grp["id"], ", ".join(grp["after"])))
        waiting = [g["id"] for g in groups if grp["id"] in (g.get("after") or [])]
        if waiting:
            raise GraphError("group '%s' is waited for by %s; drop that first: group %s after="
                             % (grp["id"], ", ".join(waiting), waiting[0]))
        grp.pop("frame", None)
        words += " frame=off"
    return words


def _cmd_group(folder: Path, args: list[str], err=None):
    pos, o = _parse_args(args, {"title", "estimate", "frame", "after"}, min_pos=1, max_pos=1,
                         cmd="group")
    frame, after = _one(o, "frame"), _one(o, "after")

    def change(graph: dict) -> str:
        groups = graph.setdefault("groups", [])
        grp = next((g for g in groups if g.get("id") == pos[0]), None)
        verb = "updated"
        if grp is None:
            grp = {"id": pos[0], "title": pos[0]}
            groups.append(grp)
            verb = "created"
        for key in ("title", "estimate"):
            if key in o:
                grp[key] = o[key][0]
        return "%s group %s%s" % (verb, pos[0], _change_frame(groups, grp, frame, after))

    graph, msg = store.update(folder, change)
    if after and err is not None:
        for a in _split_list(after):
            if not any(it.get("group") == a for it in graph.get("items") or []):
                err.write("note: group %s has no items yet, so it holds nothing\n" % a)
    return graph, msg


def _cmd_session(folder: Path, args: list[str]):
    if any(a.startswith("state=") for a in args):
        raise GraphError("session state is computed from its items; drop 'state='")
    pos, o = _parse_args(args, {"name", "dir", "note", "queue"},
                         min_pos=1, max_pos=1, cmd="session")

    def change(graph: dict) -> str:
        sessions = graph.setdefault("sessions", [])
        ses = next((s for s in sessions if s.get("id") == pos[0]), None)
        verb = "updated"
        if ses is None:
            ses = {"id": pos[0], "name": pos[0], "dir": "", "note": "", "queue": []}
            sessions.append(ses)
            verb = "created"
        for key in ("name", "dir", "note"):
            if key in o:
                ses[key] = o[key][0]
        ses.pop("state", None)  # no longer stored: computed from the items
        if "queue" in o:
            ses["queue"] = _split_list(o["queue"][0])
        if verb == "created" and not ses["dir"]:
            ses["dir"] = "sessions/%s" % (ses["name"] or ses["id"])
        return "%s session %s" % (verb, pos[0])

    return store.update(folder, change)


def _cmd_conflict(folder: Path, args: list[str]):
    pos, _ = _parse_args(args, set(), min_pos=3, max_pos=3, cmd="conflict")
    a, b, why = pos

    def change(graph: dict) -> str:
        conflicts = graph.setdefault("conflicts", [])
        same = [c for c in conflicts if {c.get("a"), c.get("b")} == {a, b}]
        if why == "-":
            if not same:
                raise GraphError("no conflict between '%s' and '%s'" % (a, b))
            conflicts[:] = [c for c in conflicts if c not in same]
            return "conflict %s %s removed" % (a, b)
        if same:
            same[0]["why"] = why
        else:
            conflicts.append({"a": a, "b": b, "why": why})
        return "conflict %s %s: %s" % (a, b, why)

    return store.update(folder, change)


_UPDATE_COMMANDS = {"import": _cmd_import, "set": _cmd_set, "add": _cmd_add,
                    "rm": _cmd_rm, "dep": _cmd_dep, "sub": _cmd_sub, "group": _cmd_group,
                    "session": _cmd_session, "conflict": _cmd_conflict,
                    **{n: (lambda f, a, n=n: _shortcut(n, f, a))
                       for n in ("start", "done", "ask", "next")}}
_COMMANDS = {"init", "show", "check", "log", "open", "note", "extract", *_UPDATE_COMMANDS}


PAGE_TEMPLATE = Path(__file__).resolve().parent.parent.parent / "page" / "taskgraph.html"
PLUGIN_JSON = Path(__file__).resolve().parent.parent.parent / ".claude-plugin" / "plugin.json"


def _plugin_version() -> str:
    """The plugin version from plugin.json, the one place a release sets it."""
    try:
        return str(json.loads(PLUGIN_JSON.read_text(encoding="utf-8"))["version"])
    except (OSError, ValueError, KeyError, TypeError) as exc:
        raise GraphError("cannot read the version from %s: %s" % (PLUGIN_JSON, exc)) from exc


def _version() -> str:
    return "flagman %s" % _plugin_version()


# The page template carries this empty tag; the copy in the task folder gets the configured hub
# address in it, so an item linked to a hub graph links to its hub page. The address comes from
# ~/.flagman/config.json each time the copy is written, never from the graph file: the task
# folder may be kept in git and shared between machines with different hubs (or none).
HUB_META = b'<meta name="flagman-hub" content="">'


def _hub_base() -> str:
    """The configured hub address (http/https, no trailing slash), or "" while the hub is off."""
    if not store.hub_on():
        return ""
    try:
        from . import hubhome
        value = (hubhome.load_config() or {}).get("hub")
    except Exception:  # a broken config must not break the page
        return ""
    if not isinstance(value, str) or not value.lower().startswith(("http://", "https://")):
        return ""
    return value.rstrip("/")


def _page_bytes() -> bytes:
    """The page copy: the template, with the hub address when one is configured."""
    page = PAGE_TEMPLATE.read_bytes()
    base = _hub_base()
    if base:
        tag = '<meta name="flagman-hub" content="%s">' % html.escape(base, quote=True)
        page = page.replace(HUB_META, tag.encode("utf-8"), 1)
    return page


def _cmd_open(folder: Path, args: list[str], out) -> int:
    if any(a not in ("--no-browser", "--local") for a in args):
        raise UsageError("open takes only --no-browser and --local")
    url = None if "--local" in args else _hub_url(folder)
    if url:
        out.write("%s\n" % url)
        if "--no-browser" not in args:
            webbrowser.open(url)
        return 0
    if not PAGE_TEMPLATE.is_file():
        raise GraphError("page template not found: %s" % PAGE_TEMPLATE)
    target = folder / "taskgraph.html"
    try:
        target.write_bytes(_page_bytes())
    except OSError as exc:
        raise GraphError("cannot write %s: %s" % (target, exc)) from None
    out.write("%s\n" % target)
    if "--no-browser" not in args:
        webbrowser.open(target.resolve().as_uri())
    return 0


def _hub_url(folder: Path) -> str | None:
    """The graph's hub page when it is published on the hub fm uses now, else None."""
    if not store.hub_on():
        return None
    try:
        from . import hubhome, hubstate
        config = hubhome.load_config() or {}
        entry = hubstate.find(hubstate.load_registry(), folder)
    except Exception:  # ~/.flagman unreadable: the local page still opens
        return None
    hub = config.get("hub")
    if entry is None or not isinstance(hub, str) or entry.get("hub") != hub:
        return None
    url = entry.get("url")
    # a page of the hub itself (same scheme, host and port), whatever its answer to publish said
    return url if isinstance(url, str) and _origin(url) is not None \
        and _origin(url) == _origin(hub) else None


def _origin(url: str) -> tuple | None:
    try:
        parts = urllib.parse.urlsplit(url)
        scheme = parts.scheme.lower()
        port = parts.port or {"https": 443, "http": 80}.get(scheme)
    except ValueError:
        return None
    if scheme not in ("https", "http") or not parts.hostname:
        return None
    return scheme, parts.hostname.lower(), port


def _auto_publish(folder: Path, out, err) -> None:
    """A new graph while the hub is on: hubsync.auto_publish decides (publish=auto)."""
    if not store.hub_on():
        if sandbox.active() and store.hub_hidden():  # Windows: ~/.flagman is closed to it
            err.write("warning: %s is not on the hub: the sandbox cannot read ~/.flagman; "
                      "run fm hub publish %s with approval to leave the sandbox\n"
                      % (folder.name, folder.name))
        return
    from . import hubsync
    hubsync.auto_publish(folder, out, err, "flagman-fm/%s" % _plugin_version())


def _refresh_page(folder: Path) -> None:
    """Replace a page copy left by an older plugin, so an update shows on the current page.

    Only a copy `fm open` made is refreshed; a failure (the file in use, read-only) leaves the old copy
    and never fails the update that already succeeded.
    """
    target = folder / "taskgraph.html"
    try:
        if not target.is_file():
            return
        page = _page_bytes()
        if target.read_bytes() != page:
            target.write_bytes(page)
    except OSError:
        pass


def _cmd_note(folder: Path, args: list[str], out) -> int:
    """`fm TASK note ...` (hubnotes): loads the hub modules, unlike the other graph commands."""
    from . import hubhome, hubnotes, hubsync
    graph = store.load(folder)
    try:
        return hubnotes.run(folder, graph, args, out, hubsync._context)
    except hubnotes.NoteUsage as exc:
        raise UsageError(str(exc), usage=False) from None
    except hubhome.HomeError as exc:
        raise GraphError(str(exc)) from None


def _cmd_extract(folder: Path, args: list[str], out, err) -> int:
    dry = "--dry-run" in args
    args = [a for a in args if a != "--dry-run"]
    for a in args:
        if unicodedata.category(a[:1] or "x") == "Pd":  # a mistyped --dry-run must not move anything
            raise UsageError("extract has no option '%s'" % a)
    pos, _ = _parse_args(args, set(), min_pos=1, max_pos=2, cmd="extract")
    folder = Path(os.path.abspath(folder))
    gid, new = pos[0], extract.target(folder, pos[0], pos[1] if len(pos) > 1 else None)
    hidden = store.hub_hidden()
    on_hub = not hidden and _published(folder)
    graph = store.load(folder)
    got = extract.plan(graph, gid, new.name, folder.name)  # refused before the hub is asked
    if dry:
        out.write("\n".join(extract.lines(graph, got, new.name, on_hub,
                                          _drafts(folder, got.moved) if on_hub else [])) + "\n")
        if hidden:
            out.write(sandbox.HIDDEN + "\n")
        out.write("nothing is changed; to do it: fm %s extract %s %s\n"
                  % tuple(map(model.word, (folder.name, gid, new.name))))
        return 0
    if hidden:
        raise GraphError("the hub may hold answers for these items, and its files are not readable "
                         "here; nothing is changed") from PermissionError(".flagman")
    settled = True
    if on_hub:
        from . import hubclient, hubhome, hubsync
        try:
            settled = hubsync.settle_now(folder, "flagman-fm/%s" % _plugin_version())
        except (hubclient.HubFailure, hubhome.HomeError) as exc:
            raise GraphError("the hub may hold answers for these items and fm cannot take them now "
                             "(%s); nothing is changed%s"
                             % (exc, ", try again later" if isinstance(exc, hubsync.NotNow) else "")
                             ) from exc
        drafts = _drafts(folder, got.moved)
        if drafts:
            name, numbers = model.word(folder.name), " ".join(map(str, drafts))
            raise GraphError("notes about these items wait to be sent (draft %s); nothing is changed. "
                             "Send them after the person says yes: fm %s note confirm %s; or throw "
                             "them away: fm %s note drop %s"
                             % (", ".join(map(str, drafts)), name, numbers, name, numbers))
    got, graph = extract.run(folder, gid, new)
    _refresh_page(folder)
    out.write("\n".join(extract.lines(graph, got, new.name, on_hub)) + "\n")
    out.write("ok: extract %s: %d items to %s (rev %d); the graph before it is in %s.bak\n"
              % (gid, len(got.moved), new.name, graph["task"]["rev"], store.FILE))
    if not settled:
        err.write("warning: this graph was too big for the hub, so answers written there are not "
                  "applied to the moved items; read them on the hub\n")
    _auto_publish(new, out, err)
    if on_hub and not _published(new):
        out.write("hub: %s is not on the hub; to publish it: fm hub publish %s\n"
                  % (new.name, model.word(new.name)))
    return 0


def _drafts(folder: Path, ids: list[str]) -> list[int]:
    from . import hubhome, hubnotes
    try:
        return hubnotes.drafts_about(folder, ids)
    except hubhome.HomeError as exc:
        raise GraphError(str(exc)) from None


def _published(folder: Path) -> bool:
    """Is the graph on a hub, or on its way there? From the files only."""
    if not store.hub_on():
        return False
    from . import hubhome, hubstate
    try:
        return hubstate.find(hubstate.load_registry(), folder) is not None
    except hubhome.HomeError as exc:
        raise GraphError(str(exc)) from None


def _run(argv: list[str], cwd: str, out, err) -> int:
    args = list(argv)
    root = None
    while args and (args[0] == "--root" or args[0].startswith("--root=")):
        if args[0] == "--root":
            if len(args) < 2:
                raise UsageError("--root needs a directory")
            root = args[1]
            del args[:2]
        else:
            root = args[0][len("--root="):]
            del args[:1]
    if args in (["--version"], ["version"]):
        out.write(_version() + "\n")
        return 0
    # `fm hub COMMAND`; a task folder named "hub" still works with every graph command
    if args[:1] == ["hub"] and (len(args) == 1 or args[1] in HUB_COMMANDS):
        if len(args) == 1:
            raise UsageError("hub needs a command: %s" % ", ".join(HUB_COMMANDS))
        if root is not None and args[1] not in HUB_GRAPH_COMMANDS:
            raise UsageError("--root does not apply to hub %s" % args[1])
        from . import hubcli  # only here: graph commands stay as fast as in 1.0
        try:
            return hubcli.run(args[1:], out, err, "flagman-fm/%s" % _plugin_version(),
                              cwd, root)
        except hubcli.HubUsage as exc:
            raise UsageError(str(exc), usage=False) from None
    # a task folder named "config" or "skill" still works with every graph command
    if args[:1] in (["config"], ["skill"]) and (len(args) == 1 or args[1] not in _COMMANDS):
        if root is not None:
            raise UsageError("--root does not apply to %s" % args[0])
        from . import setup
        return (setup.config if args[0] == "config" else setup.skill)(args[1:], cwd, out)
    if len(args) < 2:
        raise UsageError("need TASK and COMMAND")
    task, command, rest = args[0], args[1], args[2:]
    if command not in _COMMANDS:
        raise UsageError("unknown command '%s'" % command)
    folder = store.resolve_task(task, cwd, root, need_graph=command not in ("init", "import"))
    try:
        return _run_on(folder, task, command, rest, out, err)
    except UnknownItem as exc:
        names = subgraphs.holding(folder, exc.iid)
        if not names:
            raise
        raise GraphError("%s is in the subgraph %s: fm %s %s %s"
                         % (exc.iid, " and ".join(names), model.word(names[0]), command,
                            model.word(exc.iid))) from None
    except GraphError as exc:  # dep, add after=, conflict, session queue=, note
        where = []
        for iid in dict.fromkeys(re.findall(r"unknown item '(.*?)'(?=;|\Z)", str(exc))):
            names = subgraphs.holding(folder, iid)
            if names:
                where.append("%s is in the subgraph %s" % (iid, " and ".join(names)))
        if not where:
            raise
        raise GraphError("; ".join([str(exc)] + where)) from exc


def _run_on(folder: Path, task: str, command: str, rest: list[str], out, err) -> int:
    if command == "extract":
        return _cmd_extract(folder, rest, out, err)
    if command == "open":
        return _cmd_open(folder, rest, out)
    if command == "show":
        ids, _ = _parse_args(rest, set(), cmd="show")
        graph = store.load(folder)
        # refreshes the graph first (and rewrites it only if a subgraph moved), so the lines
        # below already show the fresh statuses
        sub_lines = subgraphs.show_lines(graph, folder, ids or None)
        if ids:
            lines = []
            for iid in ids:
                lines += _item_lines(graph, _find_item(graph, iid))
        else:
            lines = model.summary_lines(graph)
        lines += sub_lines
        if store.hub_on():  # one stat while the hub is off
            from . import hubjournal, hubstate
            lines += hubstate.show_lines(folder)
            lines += hubjournal.show_lines(folder, ids or None)
            from . import hubnotes
            lines += hubnotes.show_lines(folder, ids or None)
        elif sandbox.active() and store.hub_hidden():
            lines.append(sandbox.HIDDEN)
        out.write("\n".join(lines) + "\n")
        return 0
    if command == "note":
        return _cmd_note(folder, rest, out)
    if command == "log":
        _, o = _parse_args(rest, {"n"}, max_pos=0, cmd="log")
        n = _one(o, "n")
        if n is not None and not (n.isdigit() and int(n) > 0):
            raise UsageError("n must be a positive number", usage=False)
        out.write("\n".join(model.history_lines(store.load(folder), int(n or 20))) + "\n")
        return 0
    if command == "check":
        _parse_args(rest, set(), max_pos=0, cmd="check")
        problems = model.validate(store.load(folder))
        if not problems:
            out.write("ok\n")
            return 0
        err.write("\n".join(problems) + "\n")
        return 1
    handler = _cmd_init if command == "init" else _UPDATE_COMMANDS[command]
    if command == "sub":
        handler = functools.partial(_cmd_sub, err=err)
    elif command == "group":
        handler = functools.partial(_cmd_group, err=err)
    new_graph = command in ("init", "import") and not (folder / store.FILE).exists()
    try:
        graph, msg = handler(folder, rest)
    except LinkedItem as exc:
        raise GraphError("the status of %s comes from subgraph %s; unlink it first: "
                         "fm %s sub %s -" % (exc.iid, exc.what, task, exc.iid)) from None
    _refresh_page(folder)
    out.write("ok: %s (rev %d)\n" % (msg, graph["task"]["rev"]))
    if new_graph:
        _auto_publish(folder, out, err)
    return 0


def main(argv: list[str], cwd: str | None = None, out=None, err=None) -> int:
    err = err if err is not None else sys.stderr
    out = out if out is not None else sys.stdout
    cwd = cwd if cwd is not None else str(Path.cwd())
    try:
        return _run(argv, cwd, out, err)
    except UsageError as exc:
        err.write("error: %s\n%s" % (exc, USAGE if exc.usage else ""))
        return 2
    except Exception as exc:  # GraphError, a hand-edited file, disk trouble: no traceback
        err.write("error: %s\n" % (str(exc) or type(exc).__name__))
        if sandbox.active() and sandbox.blocked(exc) \
                and (argv[:1] in (["hub"], ["config"]) or {"note", "extract"} & set(argv[1:4])):
            err.write(sandbox.HUB_HINT)
        return 1
