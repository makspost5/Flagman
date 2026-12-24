"""Notes to a published graph's journal: `fm TASK note`.

    fm TASK note ID KIND TEXT     a note about item ID (`-`: the graph as a whole)
    fm TASK note                  the drafts and the notes waiting to be sent
    fm TASK note confirm N...     send drafts
    fm TASK note drop N...        throw drafts away

KIND is decision, question, answer, handoff or blocker. Before a note is stored anywhere its
text goes through what the protocol asks of an entry body (hubprep.prepare_entry_body): home
path and host name replaced, characters the hub rejects removed, a secret refused, over 4096
bytes refused. What happens next depends on `notes` in ~/.flagman/config.json:

- `agent-confirm` (the default): the note becomes a draft, printed in full; it leaves the
  machine only after `fm TASK note confirm N`.
- `agent` and `manual`: the note is queued and the background sync sends it. With `manual`
  the agent writes notes only when the person asks for one (a rule of the skill).

Files in ~/.flagman/state/<graph id>/: drafts.json (`next`, the number of the next draft, and
`drafts`) and outbox.json (`notes`, each with the exact request body and its
Idempotency-Key). The hub refusing a note for good, or a key it may have forgotten, turns the
note back into a draft with the reason, for the person to confirm again or drop.
sync/notes is a short lock around every change of these two files; hubsync sends the outbox
between the snapshot and the journal pull (_send_notes).

Every draft carries the Idempotency-Key it will be sent with: `confirm` writes the outbox
first and removes the drafts after, and skips a draft whose key is queued already, so a
crash between the two writes neither loses a note nor sends it twice.
"""
from __future__ import annotations

import secrets
import time

from . import hubhome, hubprep, hubstate
from .model import GraphError

KINDS = ("decision", "question", "answer", "handoff", "blocker")
DRAFTS = "drafts.json"
OUTBOX = "outbox.json"
LOCK_WAIT = 10.0     # seconds a command waits for another one changing the notes
SYNC_WAIT = 2.0      # the background sync waits less: the notes go with a later sync
WHOLE_GRAPH = "-"    # the ID of a note about the graph as a whole
SHOW_BODY = 3        # lines of a queued note's text fm show prints


class NoteError(GraphError):
    """A note command that cannot go on: one line, exit 1."""


class NoteUsage(Exception):
    """Bad `fm TASK note` command line."""


# ---------------------------------------------------------------- files


def _path(gid: str, name: str):
    return hubstate.state_dir(gid) / name


class Busy(hubhome.HomeError):
    """Another process holds sync/notes: try again later."""


def _load(gid: str, name: str, key: str) -> dict:
    try:
        data = hubhome._read_json(_path(gid, name)) or {}
    except hubhome.HomeError as exc:
        raise hubhome.HomeError("%s; move the file away to start over (what it holds is "
                                "lost)" % exc) from None
    records = data.get(key)
    data[key] = [r for r in records if isinstance(r, dict)] if isinstance(records, list) else []
    return data


def load_drafts(gid: str) -> dict:
    data = _load(gid, DRAFTS, "drafts")
    data["drafts"] = [d for d in data["drafts"] if _is_int(d.get("n"))
                      and isinstance(d.get("body"), str) and d.get("kind") in KINDS]
    if not _is_int(data.get("next")) or data["next"] < 1:
        data["next"] = 1
    data["next"] = max([data["next"]] + [d["n"] + 1 for d in data["drafts"]])
    return data


def load_outbox(gid: str) -> list:
    return [n for n in _load(gid, OUTBOX, "notes")["notes"]
            if isinstance(n.get("key"), str) and isinstance(n.get("request"), str)]


def _save_drafts(gid: str, data: dict) -> None:
    hubstate._write(_path(gid, DRAFTS), {"next": data["next"], "drafts": data["drafts"]})


def _save_outbox(gid: str, notes: list) -> None:
    hubstate._write(_path(gid, OUTBOX), {"notes": notes})


class _Notes:
    """sync/notes held while the drafts and the outbox of a graph are read and written."""

    def __init__(self, wait: float = LOCK_WAIT) -> None:
        self.lock = hubstate.Lock("notes")
        self.wait = wait

    def __enter__(self):
        if not self.lock.acquire(wait=self.wait):
            raise Busy("another fm command is changing the notes; try again")
        return self

    def __exit__(self, *exc):
        self.lock.release()


def pending(gid: str) -> bool:
    """Something in the outbox: the sync has work for this graph."""
    try:
        return bool(load_outbox(gid))
    except hubhome.HomeError:
        return False


def _is_int(value) -> bool:
    return isinstance(value, int) and not isinstance(value, bool)


def _new_key() -> str:
    return secrets.token_urlsafe(24)


def _queued(item, kind: str, body: str, key: str | None = None) -> dict:
    """An outbox record: the exact request body, sent as it is until the hub answers."""
    request = {"kind": kind, "body": body}
    if item is not None:
        request["item"] = item
    return {"key": key or _new_key(), "item": item, "kind": kind, "body": body,
            "request": hubprep.encode(request).decode("utf-8"),
            "queued_at": hubstate.now_iso(), "reached_at": None}


# ---------------------------------------------------------------- the command


def run(folder, graph: dict, args: list, out, context_fn) -> int:
    """`fm TASK note ...` for the task in `folder` with its loaded `graph`. `context_fn` gives
    the local names to replace (hubsync._context), called only when a note is written."""
    config = hubhome.load_config()
    if config is None or not config.get("hub"):
        raise NoteError("the hub is off; notes go to the hub: fm hub login URL")
    entry = hubstate.find(hubstate.load_registry(), folder)
    name = folder.name
    if entry is None:
        raise NoteError("%s is not published; notes go to the hub: fm hub publish %s"
                        % (name, name))
    gid = entry.get("id")
    if not hubstate.valid_id(gid):
        raise NoteError("%s is not on the hub yet; wait for fm hub status %s to show its link"
                        % (name, name))
    if not args:
        lines = list_lines(gid, name)
        out.write("\n".join(lines or ["no drafts and no notes waiting to be sent"]) + "\n")
        return 0
    if args[0] in ("confirm", "drop") and len(args) > 1 \
            and all(a.isdigit() for a in args[1:]):
        numbers = [int(a) for a in args[1:]]
        if args[0] == "confirm":
            return _confirm(gid, name, graph, numbers, folder, out)
        return _drop(gid, numbers, out)
    if len(args) < 3:
        raise NoteUsage("note needs ID KIND TEXT, or confirm N... / drop N...")
    iid, kind, text = args[0], args[1], " ".join(args[2:])
    if kind not in KINDS:
        raise NoteUsage("KIND must be one of: %s" % ", ".join(KINDS))
    item = None if iid == WHOLE_GRAPH else iid
    if item is not None and not any(it.get("id") == item for it in graph.get("items") or []):
        raise NoteError("unknown item '%s'" % item)
    if not text.strip():
        raise NoteUsage("note needs a text")
    try:
        body = hubprep.prepare_entry_body(text, context_fn())
    except hubprep.PrepareError as exc:
        raise NoteError("%s; the note was not stored" % _why(exc)) from None
    if not body.strip(" \t\n" + "".join(map(chr, (0x200b, 0x200c, 0x200d, 0x2060, 0xfeff)))):
        raise NoteUsage("note needs a text")
    about = item or "the graph"
    if hubhome.notes_policy(config) == "agent-confirm":
        with _Notes():
            data = load_drafts(gid)
            n = data["next"]
            data["drafts"].append({"n": n, "item": item, "kind": kind, "body": body,
                                   "created_at": hubstate.now_iso(), "problem": None,
                                   "key": _new_key()})
            data["next"] = n + 1
            _save_drafts(gid, data)
        out.write("draft %d, %s about %s, NOT sent; the text the hub would get:\n" % (n, kind, about))
        out.write("".join("    | %s\n" % line for line in body.split("\n")))
        out.write("send it after the person says yes: fm %s note confirm %d; "
                  "throw it away: fm %s note drop %d\n" % (name, n, name, n))
        return 0
    with _Notes():
        notes = load_outbox(gid)
        notes.append(_queued(item, kind, body))
        _save_outbox(gid, notes)
    _ask_sync(folder)
    out.write("ok: %s about %s queued for the hub\n" % (kind, about))
    return 0


def _why(exc: hubprep.PrepareError) -> str:
    if exc.code == "secret":
        return "the text looks like it holds %s" % (exc.what or "a secret")
    if exc.code == "too_long":
        return "the text is over 4096 bytes"
    return str(exc)


def _confirm(gid: str, name: str, graph: dict, numbers: list, folder, out) -> int:
    items = {it.get("id") for it in graph.get("items") or []}
    with _Notes():
        data = load_drafts(gid)
        chosen = _pick(data["drafts"], numbers)
        for d in chosen:
            if d.get("item") is not None and d["item"] not in items:
                raise NoteError("draft %d is about item '%s', which is no longer in %s; "
                                "drop it: fm %s note drop %d" % (d["n"], d["item"], name,
                                                                 name, d["n"]))
        notes = load_outbox(gid)
        keys = {n["key"] for n in notes}
        renewed = False
        for d in chosen:
            if d.get("key") not in keys and (d.get("problem") or not isinstance(d.get("key"), str)):
                d.update(key=_new_key(), problem=None)  # refused or forgotten: a new request
                renewed = True
        if renewed:
            _save_drafts(gid, data)  # the new keys first, so a repeat finds them queued
        for d in chosen:
            if d["key"] in keys:
                continue  # queued by a confirm that stopped before removing the draft
            notes.append(_queued(d.get("item"), d["kind"], d["body"], d["key"]))
        _save_outbox(gid, notes)  # first: a crash between the two writes keeps the draft
        data["drafts"] = [d for d in data["drafts"] if d not in chosen]
        _save_drafts(gid, data)
    _ask_sync(folder)
    out.write("ok: %s queued for the hub\n" % _numbers("draft", numbers))
    return 0


def _drop(gid: str, numbers: list, out) -> int:
    with _Notes():
        data = load_drafts(gid)
        chosen = _pick(data["drafts"], numbers)
        data["drafts"] = [d for d in data["drafts"] if d not in chosen]
        _save_drafts(gid, data)
    out.write("ok: %s dropped\n" % _numbers("draft", numbers))
    return 0


def _pick(drafts: list, numbers: list) -> list:
    by_n = {d["n"]: d for d in drafts}
    missing = [str(n) for n in numbers if n not in by_n]
    if missing:
        raise NoteError("no draft %s (see: fm TASK note)" % ", ".join(missing))
    return [by_n[n] for n in dict.fromkeys(numbers)]


def _numbers(word: str, numbers: list) -> str:
    numbers = list(dict.fromkeys(numbers))
    return "%s%s %s" % (word, "s" if len(numbers) > 1 else "", ", ".join(map(str, numbers)))


def _ask_sync(folder) -> None:
    """Queued: ask for a sync and start it in the background, as a graph write does."""
    try:
        hubstate.mark(folder)
        if not hubstate.in_backoff():
            hubstate.spawn()
    except Exception:  # the note is stored; the next write or prompt sends it
        pass


# ---------------------------------------------------------------- fm show, fm note, status


def _first_line(body: str, limit: int = 70) -> str:
    line = body.split("\n", 1)[0]
    more = len(line) > limit or "\n" in body
    return line[:limit] + ("…" if more else "")


def list_lines(gid: str, name: str, ids: list | None = None) -> list:
    """Drafts and queued notes (only those about `ids` when given), from the files only."""
    try:
        drafts = load_drafts(gid)["drafts"]
        queued = load_outbox(gid)
    except hubhome.HomeError as exc:
        return ["notes: %s" % exc]
    if ids is not None:
        drafts = [d for d in drafts if d.get("item") in ids]
        queued = [q for q in queued if q.get("item") in ids]
    lines = []
    for d in drafts:
        head = "draft %d, %s about %s, not sent" % (d["n"], d["kind"], d.get("item") or "the graph")
        if d.get("problem"):
            head += " (%s)" % d["problem"]
        lines.append(head + ":")
        lines += ["    | " + line for line in d["body"].split("\n")]
    if drafts:
        lines.append("send: fm %s note confirm N...; throw away: fm %s note drop N..."
                     % (name, name))
    for q in queued:
        lines.append("waiting to be sent: %s about %s: %s" % (
            q.get("kind"), q.get("item") or "the graph", _first_line(str(q.get("body") or ""))))
    return lines


def show_lines(folder, ids: list | None = None) -> list:
    """list_lines for `fm show` of a published graph; nothing when it is not on the hub."""
    try:
        entry = hubstate.find(hubstate.load_registry(), folder)
    except (hubhome.HomeError, OSError, ValueError):
        return []
    if entry is None or not hubstate.valid_id(entry.get("id")):
        return []
    return list_lines(entry["id"], folder.name, ids)


def drafts_about(folder, ids: list) -> list:
    """The numbers of the unsent drafts about the items `ids` of a published graph."""
    entry = hubstate.find(hubstate.load_registry(), folder)
    if entry is None or not hubstate.valid_id(entry.get("id")):
        return []
    return [d["n"] for d in load_drafts(entry["id"])["drafts"] if d.get("item") in ids]


def counts(gid: str) -> tuple:
    """(drafts, queued) for fm hub status."""
    try:
        return len(load_drafts(gid)["drafts"]), len(load_outbox(gid))
    except hubhome.HomeError:
        return 0, 0


# ---------------------------------------------------------------- sending (hubsync)


def take_back(gid: str, key: str, problem: str, wait: float = SYNC_WAIT) -> None:
    """The hub refused the queued note `key` for good, or may have forgotten its key: make it
    a draft again with the reason, for the person to confirm again or drop."""
    with _Notes(wait):
        notes = load_outbox(gid)
        note = next((n for n in notes if n["key"] == key), None)
        if note is None:
            return
        data = load_drafts(gid)
        if not any(d.get("key") == key for d in data["drafts"]):
            data["drafts"].append({"n": data["next"], "item": note.get("item"),
                                   "kind": note.get("kind") if note.get("kind") in KINDS
                                   else "decision", "body": str(note.get("body") or ""),
                                   "created_at": note.get("queued_at"), "problem": problem,
                                   "key": key})
            data["next"] += 1
        # first: a crash between the two writes keeps the note; a confirm of the draft while
        # the note is still queued (the same key) only removes the draft
        _save_drafts(gid, data)
        _save_outbox(gid, [n for n in notes if n["key"] != key])


def sent(gid: str, key: str, wait: float = SYNC_WAIT) -> None:
    with _Notes(wait):
        _save_outbox(gid, [n for n in load_outbox(gid) if n["key"] != key])


def reached(gid: str, key: str, wait: float = SYNC_WAIT) -> None:
    """The first attempt that may have reached the hub starts the 7 days of its key."""
    with _Notes(wait):
        notes = load_outbox(gid)
        for n in notes:
            if n["key"] == key and not isinstance(n.get("reached_at"), (int, float)):
                n["reached_at"] = time.time()
                _save_outbox(gid, notes)
