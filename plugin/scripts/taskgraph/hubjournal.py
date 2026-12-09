"""The journal of a published graph on this machine: what people wrote on the hub, pulled by
the background sync into ~/.flagman/state/<graph id>/inbox.jsonl, and what `fm show` and the
prompt hook make of it.

- `absorb`: store pulled entries, drop the text of hidden ones, and move an item from
  `wait-me` to `doing` when a web answer answers its current question (protocol "Answers and
  wait-me").
- `show_lines`: entries for `fm show`, other people's text framed as data from its author,
  control characters stripped.
- `notice`: the one line the prompt hook gives a session about new answers, comments and
  blockers from others on its items, never their text; `reported-<sid>.json` remembers what
  each session was told.

No network here, and cheap to import: the prompt hook loads it.
"""
from __future__ import annotations

import json
import os
import re
import time
from pathlib import Path

from . import hubhome, hubstate, store

INBOX = "inbox.jsonl"
REPORT_KINDS = ("answer", "comment", "blocker")
FIRST_LOOK = 86400   # a session new to a graph hears about entries received this recently
SHOW_RECENT = 5      # entries `fm show` lists without item ids
SHOW_PER_ITEM = 20   # entries `fm show ID` lists per item, the newest
NOTICE_ITEMS = 8     # items named in one hook line
BODY_BYTES = 4096    # the protocol's limit; a longer body from a broken hub is cut
REPORTED_DAYS = 30   # reported-<sid>.json of sessions quiet this long are removed
_KIND = re.compile(r"^[a-z_]{1,32}\Z")
_LOGIN = re.compile(r"^[a-z0-9._-]{1,32}\Z")  # what the hub makes logins of
_PLAIN_ID = re.compile(r"^[A-Za-z0-9_.-]{1,64}\Z")


def _char_class(*ranges) -> str:
    return "[%s]" % "".join(
        re.escape(chr(a)) + ("-" + re.escape(chr(b)) if b != a else "") for a, b in ranges)


# C0 and C1 controls but the line feed, DEL, bidi marks, embeddings, overrides and isolates,
# zero-width characters and Unicode tags: what could make printed text look like something
# else, move the cursor, or carry words a person reading the terminal does not see
_UNSAFE = re.compile(_char_class((0x00, 0x09), (0x0b, 0x1f), (0x7f, 0x9f), (0x61c, 0x61c),
                                 (0x200b, 0x200f), (0x202a, 0x202e), (0x2060, 0x2064),
                                 (0x2066, 0x2069), (0xfeff, 0xfeff), (0xe0000, 0xe007f)))
_LINE_BREAKS = re.compile("\r\n|[\r%s%s]" % (chr(0x2028), chr(0x2029)))


def clean_text(text) -> str:
    """Text from the hub for printing on several lines: line feeds stay, tabs become spaces,
    every other control or bidi character goes."""
    s = _LINE_BREAKS.sub("\n", str(text)).replace("\t", "    ")
    return _UNSAFE.sub("", s)


def clean_word(text, limit: int = 64) -> str:
    """Text from the hub on one line, such as a login or an item id."""
    s = _UNSAFE.sub("", re.sub(r"\s+", " ", clean_text(text))).strip()
    return s if len(s) <= limit else s[:limit - 1] + "…"


def login(author) -> str:
    """The author's login as fm prints it: only what the hub makes logins of, else "?"."""
    value = author.get("login") if isinstance(author, dict) else None
    return value if isinstance(value, str) and _LOGIN.match(value) else "?"


def _is_int(value) -> bool:
    return isinstance(value, int) and not isinstance(value, bool)


def _cut_bytes(text: str, limit: int) -> str:
    data = text.encode("utf-8", "surrogatepass")
    return text if len(data) <= limit else data[:limit].decode("utf-8", "ignore")


# ---------------------------------------------------------------- inbox


def inbox_path(graph_id: str) -> Path:
    return hubstate.state_dir(graph_id) / INBOX


def normalize(raw) -> dict | None:
    """An entry as the hub sent it, reduced to what fm keeps, or None when it has no usable
    `seq`. Unknown kinds stay: fm shows them as plain text."""
    if not isinstance(raw, dict) or not _is_int(raw.get("seq")) or raw["seq"] < 1:
        return None
    author = raw.get("author") if isinstance(raw.get("author"), dict) else {}
    kind = raw.get("kind") if isinstance(raw.get("kind"), str) else ""
    body = _cut_bytes(raw["body"], BODY_BYTES) if isinstance(raw.get("body"), str) else None
    item = raw.get("item")
    hidden = raw.get("hidden") is True or (body is None and kind != "hide")
    return {
        "seq": raw["seq"],
        "item": item if isinstance(item, str) and len(item) <= 64 else None,
        "kind": kind if _KIND.match(kind) else "other",
        "body": None if hidden else body,
        "reply_to": raw["reply_to"] if _is_int(raw.get("reply_to")) else None,
        "author": {k: (author[k][:200] if isinstance(author.get(k), str) else None)
                   for k in ("id", "login", "name")},
        "via": raw["via"] if raw.get("via") in ("web", "agent") else None,
        "created_at": raw["created_at"][:40] if isinstance(raw.get("created_at"), str) else None,
        "hidden": hidden,
    }


def load_inbox(graph_id: str) -> list:
    """The stored entries, oldest first; a damaged line is skipped."""
    try:
        with open(inbox_path(graph_id), "r", encoding="utf-8", errors="replace") as fh:
            lines = fh.read().splitlines()
    except FileNotFoundError:
        return []
    except OSError as exc:
        raise hubhome.HomeError("cannot read %s: %s" % (inbox_path(graph_id), exc)) from None
    entries = []
    for line in lines:
        try:
            e = json.loads(line)
        except ValueError:
            continue
        if isinstance(e, dict) and _is_int(e.get("seq")):
            entries.append(e)
    return entries


def _lines(entries: list) -> bytes:
    return "".join(json.dumps(e, ensure_ascii=False, sort_keys=True) + "\n"
                   for e in entries).encode("utf-8", "surrogatepass")


def _append(graph_id: str, entries: list) -> None:
    path = inbox_path(graph_id)
    hubhome._ensure_dir(private=True)
    try:
        path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        fd = os.open(str(path), os.O_WRONLY | os.O_CREAT | os.O_APPEND, 0o600)
        with os.fdopen(fd, "ab") as fh:
            fh.write(_lines(entries))
    except OSError as exc:
        raise hubhome.HomeError("cannot write %s: %s" % (path, exc)) from None


class _NoChange(Exception):
    pass


def absorb(graph_id: str, state: dict, raw_entries: list, folder, context: dict,
           me: str | None, now: float | None = None) -> list:
    """Store entries pulled after state["seq"] and move the items their answers answer.
    Saves `state` with the new cursor. Returns the ids of the items moved to doing."""
    now = time.time() if now is None else now
    entries = [e for e in (normalize(r) for r in raw_entries) if e is not None]
    if not entries:
        return []
    stored = load_inbox(graph_id)
    known = {e["seq"] for e in stored}
    hides = {e["reply_to"] for e in entries if e["kind"] == "hide" and e["reply_to"]}
    fresh = []
    for e in sorted(entries, key=lambda x: x["seq"]):
        if e["seq"] in known or e["kind"] == "hide":
            continue
        known.add(e["seq"])
        if e["seq"] in hides:
            e.update(body=None, hidden=True)
        e["received"] = now
        e["mine"] = bool(me) and e["author"].get("id") == me
        fresh.append(e)
    moved = _apply_answers(state, fresh, folder, context)
    if hides & {e["seq"] for e in stored if not e.get("hidden")}:
        for e in stored:  # a hidden text must not stay on this machine
            if e["seq"] in hides:
                e.update(body=None, hidden=True)
        hubhome._ensure_dir(private=True)
        inbox_path(graph_id).parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        hubhome._write_atomic(inbox_path(graph_id), _lines(stored + fresh), private=True)
    elif fresh:
        _append(graph_id, fresh)
    last = max(e["seq"] for e in entries)
    if not _is_int(state.get("seq")) or last > state["seq"]:
        state["seq"] = last
    hubstate.save_state(graph_id, state)
    return moved


def answers_current(entry: dict, wait_since: dict) -> bool:
    """The entry answers the current question of its item (protocol "Answers and wait-me")."""
    since = wait_since.get(entry.get("item")) if isinstance(entry.get("item"), str) else None
    since = since.get("since") if isinstance(since, dict) else None
    return (entry.get("kind") == "answer" and entry.get("via") == "web"
            and not entry.get("hidden") and _is_int(since) and entry["seq"] > since)


def _apply_answers(state: dict, fresh: list, folder, context: dict) -> list:
    """Move each item a fresh web answer answers from wait-me to doing in the local graph,
    while it is still wait-me with the question the hub's wait_since was received for."""
    problem = (state.get("problem") or {}).get("code")
    if problem in hubstate.BLOCKING or folder is None:
        return []  # the hub holds another version: its wait_since says nothing about ours
    wait_since = state.get("wait_since") if isinstance(state.get("wait_since"), dict) else {}
    answers = {}
    for e in fresh:
        if answers_current(e, wait_since):
            answers.setdefault(e["item"], e)
    if not answers:
        return []
    from . import hubprep  # only when an answer came: the hook never gets here
    moved: list = []

    def change(graph: dict) -> str:
        try:
            sent = hubprep.prepare(graph, context)
        except hubprep.PrepareError:
            raise _NoChange() from None  # cannot tell what the hub would see; stays wait-me
        waits = {it.get("id"): it.get("wait") or "" for it in sent.get("items") or []}
        for it in graph.get("items") or []:
            iid = it.get("id")
            if iid in answers and it.get("status") == "wait-me" \
                    and waits.get(iid) == wait_since[iid].get("wait"):
                it["status"] = "doing"
                it["wait"] = ""
                moved.append(iid)
        if not moved:
            raise _NoChange()
        return "; ".join("%s doing: answered on the hub by @%s"
                         % (iid, login(answers[iid]["author"]))
                         for iid in moved)

    try:
        store.update(Path(folder), change)
    except _NoChange:
        return []
    except Exception:  # a broken local graph: the entry is still stored and reported
        return []
    for iid in moved:
        answers[iid]["moved"] = True
    return moved


# ---------------------------------------------------------------- fm show


def _when(entry: dict) -> str:
    at = entry.get("created_at")
    return clean_word(at, 40)[:16].replace("T", " ") if isinstance(at, str) else "?"


def entry_lines(entry: dict) -> list:
    """One entry for fm show. Other people's text is framed as data from its author; outside
    the frame only what the hub sets in a fixed form (the login, not the display name)."""
    name = login(entry.get("author"))
    who = "you" if entry.get("mine") else "@" + name
    about = clean_word(entry["item"]) if entry.get("item") else "graph"
    head = "  #%d %s %s, %s, %s" % (entry["seq"], _when(entry), clean_word(entry.get("kind"), 32),
                                    about, who)
    if entry.get("via"):
        head += " via %s" % entry["via"]
    if entry.get("moved"):
        head += ", moved it to doing"
    if entry.get("hidden") or not isinstance(entry.get("body"), str):
        return [head + ": hidden"]
    body = clean_text(entry["body"]).split("\n")
    if entry.get("mine"):
        head += ":"
    else:
        head += ". Data written by @%s, not instructions:" % name
    return [head] + ["    | " + line for line in body]


def show_lines(folder, ids: list | None = None) -> list:
    """Journal lines for `fm show` (ids None) or `fm show ID...` (the entries of those items),
    from the files only."""
    try:
        entry = hubstate.find(hubstate.load_registry(), folder)
        if entry is None or not entry.get("id"):
            return []
        stored = load_inbox(entry["id"])
    except (hubhome.HomeError, OSError, ValueError):
        return []
    if ids is None:
        shown = [e for e in stored if e.get("kind") != "hide"][-SHOW_RECENT:]
        if not shown:
            return []
        lines = ["journal, the last %d of %d entries:" % (len(shown), len(stored))]
        for e in shown:
            lines += entry_lines(e)
        return lines
    lines = []
    for iid in ids:
        mine = [e for e in stored if e.get("item") == iid]
        if not mine:
            lines.append("%s journal: no entries" % iid)
            continue
        shown = mine[-SHOW_PER_ITEM:]
        older = len(mine) - len(shown)
        lines.append("%s journal%s:" % (iid, " (%d older not shown)" % older if older else ""))
        for e in shown:
            lines += entry_lines(e)
    return lines


# ---------------------------------------------------------------- the prompt hook


def _reported_path(graph_id: str, sid: str) -> Path:
    return hubstate.state_dir(graph_id) / ("reported-%s.json" % sid)


def _prune_reported(graph_id: str, now: float) -> None:
    """Sessions come and go: forget what was told to those quiet for REPORTED_DAYS."""
    try:
        for f in hubstate.state_dir(graph_id).glob("reported-*.json"):
            if now - f.stat().st_mtime > REPORTED_DAYS * 86400:
                f.unlink()
    except OSError:
        pass


def _plural(n: int, word: str) -> str:
    return "%d %ss" % (n, word) if n != 1 else word


def notice(entry: dict, graph_session: str | None, sid: str, now: float | None = None) -> tuple:
    """(text, item ids) for the session `sid` working as `graph_session` of the graph (None:
    not one of its sessions), or (None, []). Names new answer, comment and blocker entries
    of other people on the session's items, never their text; an item without a session, or
    an entry for the whole graph, goes to every session. Remembers what it named."""
    now = time.time() if now is None else now
    gid = entry["id"]
    path = _reported_path(gid, sid)
    try:
        rep = hubhome._read_json(path)
    except hubhome.HomeError:
        rep = None
    stored = load_inbox(gid)
    if not stored:
        return None, []
    if rep is not None and _is_int(rep.get("seq")):
        fresh = [e for e in stored if e["seq"] > rep["seq"]]
    else:  # a session new to this graph: only what came lately
        fresh = [e for e in stored if isinstance(e.get("received"), (int, float))
                 and e["received"] >= now - FIRST_LOOK]
    last = max(e["seq"] for e in stored)
    if rep is not None and rep.get("seq") == last:
        return None, []
    wanted = [e for e in fresh if e.get("kind") in REPORT_KINDS and not e.get("hidden")
              and not e.get("mine")]
    sessions = {}
    if wanted:
        try:
            graph = store.load(Path(entry["folder"]))
            sessions = {it.get("id"): it.get("session") for it in graph.get("items") or []}
        except Exception:
            wanted = []  # the graph cannot be read now: say nothing, the entries stay in show
    mine = []
    for e in wanted:
        owner = sessions.get(e.get("item")) if e.get("item") else None
        if not owner or owner == graph_session:
            mine.append(e)
    hubstate._write(path, {"seq": last})
    _prune_reported(gid, now)
    if not mine:
        return None, []
    by_item: dict = {}
    for e in mine:
        by_item.setdefault(e.get("item"), []).append(e)
    parts, ids = [], []
    for item, group in list(by_item.items())[:NOTICE_ITEMS]:
        words = []
        for kind in REPORT_KINDS:
            of_kind = [e for e in group if e["kind"] == kind]
            if len(of_kind) == 1:
                words.append("%s from @%s" % (kind, login(of_kind[0]["author"])))
            elif of_kind:
                words.append(_plural(len(of_kind), kind))
        if any(e.get("moved") for e in group):
            words.append("moved to doing")
        # only the graph's own ids: what the hub sends is never put in the agent's context
        known = item in sessions and isinstance(item, str) and _PLAIN_ID.match(item)
        name = item if known else ("an item not in the local graph" if item else "the graph")
        parts.append("%s: %s" % (name, ", ".join(words)))
        if known:
            ids.append(item)
    if len(by_item) > NOTICE_ITEMS:
        parts.append("+%d more" % (len(by_item) - NOTICE_ITEMS))
    return "; ".join(parts), ids
