"""Which graphs this machine publishes and where their sync stands, all under ~/.flagman.

- graphs.json: the registry, task folder -> graph on the hub (`id`, `url`, `hub`), and the
  stored body of a publish the hub has not answered yet (`create`).
- state/<graph id>/cursor.json: the hub's `rev` of the snapshot (`base_rev` of the next PUT),
  the stored body of a PUT without an answer (`put`), the hash of the last snapshot the hub
  took (`sent`), `wait_since`, when it last synced and what stops it (`problem`), the `seq` of
  the last journal entry pulled and when (`pulled_at`). Next to it: inbox.jsonl (pulled
  entries) and reported-<session>.json (hubjournal).
- sync/want/<key>: a write asked for a sync of that folder; sync/pull/<key>: the prompt hook
  asked to pull its journal; sync/lock: one sync at a time;
  sync/backoff.json: the pause while the hub is unreachable.

Nothing is written in the task folder. This module does no network and stays cheap to import:
`after_write` runs after every graph write while the hub is on.
"""
from __future__ import annotations

import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from . import hubhome, sandbox

REGISTRY_VERSION = 1
LOCK_STALE = 180.0  # a lock not touched for this long belongs to a process that died
FM_PY = Path(__file__).resolve().parent.parent / "fm.py"
# a stored problem that stops snapshots of the graph until the person acts
BLOCKING = ("conflict", "refused", "gone", "owner", "key_reused", "expired", "old_hub")
GRAPH_ID = re.compile(r"^[a-z0-9]{1,64}\Z")
# names Windows will not create as folders; a graph id becomes state/<id>
_RESERVED = re.compile(r"^(?:con|prn|aux|nul|com[0-9]|lpt[0-9])\Z")


def valid_id(gid) -> bool:
    return isinstance(gid, str) and GRAPH_ID.match(gid) is not None \
        and _RESERVED.match(gid) is None


def sync_dir() -> Path:
    return hubhome.flagman_dir() / "sync"


def registry_path() -> Path:
    return hubhome.flagman_dir() / "graphs.json"


def state_dir(graph_id: str) -> Path:
    return hubhome.flagman_dir() / "state" / graph_id


def folder_key(folder) -> str:
    """The registry key of a task folder: its absolute path, case-folded where the file
    system ignores case."""
    return os.path.normcase(str(Path(folder).resolve()))


def marker_name(folder) -> str:
    return hashlib.sha256(folder_key(folder).encode("utf-8", "surrogatepass")).hexdigest()[:24]


def now_iso() -> str:
    return time.strftime("%Y-%m-%dT%H:%M:%S", time.localtime())


# ---------------------------------------------------------------- registry


def load_registry() -> list:
    data = hubhome._read_json(registry_path())
    graphs = (data or {}).get("graphs")
    return [g for g in graphs if isinstance(g, dict) and isinstance(g.get("folder"), str)] \
        if isinstance(graphs, list) else []


def _write(path: Path, data: dict) -> None:
    """Atomically, mode 0600 in a 0700 folder: snapshots hold the person's text."""
    hubhome._ensure_dir(private=True)
    try:
        path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    except OSError as exc:
        raise hubhome.HomeError("cannot create %s: %s" % (path.parent, exc)) from None
    hubhome._write_atomic(path, hubhome._dump(data), private=True)


def save_registry(graphs: list) -> None:
    _write(registry_path(), {"version": REGISTRY_VERSION, "graphs": graphs})


def find(graphs: list, folder) -> dict | None:
    key = folder_key(folder)
    for g in graphs:
        if folder_key(g["folder"]) == key:
            return g
    return None


# ---------------------------------------------------------------- per-graph state


def load_state(graph_id: str) -> dict:
    try:
        data = hubhome._read_json(state_dir(graph_id) / "cursor.json")
    except hubhome.HomeError:
        data = None  # damaged: start over from the hub's answer to the next PUT
    state = {"rev": 0, "sent": None, "put": None, "problem": None, "synced_at": None,
             "wait_since": {}, "seq": 0, "pulled_at": None}
    state.update(data or {})
    return state


def save_state(graph_id: str, state: dict) -> None:
    _write(state_dir(graph_id) / "cursor.json", state)


def drop_state(graph_id: str) -> None:
    d = state_dir(graph_id)
    for f in (d.iterdir() if d.is_dir() else []):
        try:
            f.unlink()
        except OSError:
            pass
    try:
        d.rmdir()
    except OSError:
        pass


# ---------------------------------------------------------------- sync requests


def mark(folder, kind: str = "want") -> None:
    """Ask for a sync of the folder: "want" after a write, "pull" from the prompt hook."""
    d = sync_dir() / kind
    hubhome._ensure_dir(private=True)
    d.mkdir(mode=0o700, parents=True, exist_ok=True)
    (d / marker_name(folder)).write_bytes(b"")


def unmark(folder, kind: str = "want") -> None:
    try:
        (sync_dir() / kind / marker_name(folder)).unlink()
    except OSError:
        pass


def marked(kind: str = "want") -> set:
    d = sync_dir() / kind
    try:
        return {p.name for p in d.iterdir()}
    except OSError:
        return set()


def requested() -> bool:
    """A write or the prompt hook asked for a sync that has not run yet."""
    return bool(marked() or marked("pull"))


def after_write(folder) -> bool:
    """A graph write succeeded: when the folder is published, ask for a sync and start it in
    the background. Never fails the write and never waits for the hub. False when the sync is
    left to the agent's hooks (sandbox)."""
    try:
        if not hubhome.hub_enabled() or find(load_registry(), folder) is None:
            return True
        mark(folder)
        spawn()
    except Exception:  # the write already succeeded; the next one asks again
        pass
    return not sandbox.in_codex_command()


def changed_since_sync(entry: dict) -> bool:
    """The graph file is not the one the last sync read, and nothing stops the graph's syncs."""
    now = graph_mtime(entry["folder"])
    state = load_state(entry["id"])
    return now is not None and now != state.get("read_mtime") \
        and (state.get("problem") or {}).get("code") not in BLOCKING


def graph_mtime(folder) -> float | None:
    try:
        return (Path(folder) / "taskgraph.js").stat().st_mtime
    except OSError:
        return None


def spawn() -> None:
    """Start `fm hub sync` detached from this process, its console and its job. Not from a
    command in Codex: it would die with the command or fail without the network and pause the
    syncs of the whole machine; the hooks start it instead."""
    if not sys.executable or sandbox.in_codex_command():
        return
    args = [sys.executable, str(FM_PY), "hub", "sync"]
    common = dict(stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                  stderr=subprocess.DEVNULL, close_fds=True,
                  cwd=tempfile.gettempdir())  # not a folder the person may want to remove
    if os.name == "nt":
        flags = (getattr(subprocess, "DETACHED_PROCESS", 0x8)
                 | getattr(subprocess, "CREATE_NEW_PROCESS_GROUP", 0x200)
                 | getattr(subprocess, "CREATE_NO_WINDOW", 0x8000000))
        breakaway = getattr(subprocess, "CREATE_BREAKAWAY_FROM_JOB", 0x1000000)
        try:  # out of the job, so that a tool closing its job does not stop the sync
            subprocess.Popen(args, creationflags=flags | breakaway, **common)
        except OSError:  # the job does not allow it
            subprocess.Popen(args, creationflags=flags, **common)
    else:
        subprocess.Popen(args, start_new_session=True, **common)


# ---------------------------------------------------------------- lock


class Lock:
    """sync/lock: one sync, publish or unpublish at a time on this machine. A lock left by a
    process that died is taken over once it is LOCK_STALE old; a holder touches it while it
    works."""

    def __init__(self, name: str = "lock") -> None:
        self.path = sync_dir() / name
        self.held = False
        self.mine = b""

    def acquire(self, wait: float = 0.0) -> bool:
        hubhome._ensure_dir(private=True)
        sync_dir().mkdir(mode=0o700, parents=True, exist_ok=True)
        deadline = time.monotonic() + wait
        while True:
            try:
                fd = os.open(str(self.path), os.O_CREAT | os.O_EXCL | os.O_WRONLY)
                self.mine = ("%d %s" % (os.getpid(), os.urandom(8).hex())).encode("ascii")
                os.write(fd, self.mine)
                os.close(fd)
                self.held = True
                return True
            except (FileExistsError, PermissionError):
                pass
            gone = False
            try:
                if time.time() - self.path.stat().st_mtime > LOCK_STALE:
                    self.path.unlink()
                    gone = True
            except FileNotFoundError:
                gone = True  # released meanwhile
            except OSError:
                pass
            if gone and time.monotonic() < deadline + 1.0:
                time.sleep(0.01)  # on Windows a file being deleted refuses opens a moment
                continue
            if time.monotonic() >= deadline:
                return False
            time.sleep(0.1)

    def touch(self) -> None:
        if self.held:
            try:
                os.utime(str(self.path))
            except OSError:
                pass

    def release(self) -> None:
        """Remove the lock, unless another process took it over as stale meanwhile."""
        if self.held:
            self.held = False
            try:
                if self.path.read_bytes() == self.mine:
                    self.path.unlink()
            except OSError:
                pass


# ---------------------------------------------------------------- backoff


def load_backoff() -> dict:
    try:
        return hubhome._read_json(sync_dir() / "backoff.json") or {}
    except hubhome.HomeError:
        return {}


def save_backoff(data: dict | None) -> None:
    path = sync_dir() / "backoff.json"
    if data is None:
        try:
            path.unlink()
        except OSError:
            pass
        return
    _write(path, data)


def in_backoff() -> bool:
    back = load_backoff()
    nxt = back.get("next_try")
    return isinstance(nxt, (int, float)) and nxt > time.time() and not signed_in_since(back)


def signed_in_since(back: dict) -> bool:
    """A pause for a missing sign-in is over once credentials.json is written after it: a new
    fm hub login, or another fm that refreshed the tokens. Sessions still on an older fm
    (2.0 loses refresh races since the hub rotates refresh tokens) pause every session and
    do not say what kind of pause it is, so their message tells it."""
    if back.get("kind") != "signed_out" and "fm hub login" not in str(back.get("error") or ""):
        return False
    try:
        return hubhome.credentials_path().stat().st_mtime > \
            (sync_dir() / "backoff.json").stat().st_mtime
    except OSError:
        return False


# ---------------------------------------------------------------- what fm show says


FRAMES_HIDDEN = ("the hub is older than this plugin and does not show the frames of groups, nor "
                 "that their items wait; update the hub (the next sync then sends them)")


def describe_problem(problem: dict, task: str) -> str:
    code = problem.get("code")
    if code == "conflict":
        return ("the hub holds another version of this graph (rev %s); changes are not sent. "
                "Replace it with yours: fm hub publish %s --overwrite; or take the hub's: "
                "fm hub pull %s --overwrite" % (problem.get("rev"), task, task))
    if code == "local":
        return "not sent: %s" % problem.get("message")
    if code == "gone":
        return ("the graph is gone from the hub; publish it again: fm hub publish %s" % task)
    if code == "owner":
        who = problem.get("owner")
        return ("the graph belongs to %s now; this machine no longer sends it"
                % ("@" + who if who else "someone else"))
    if code == "old_hub":
        return ("the hub is older than this plugin and does not take subgraphs; snapshots "
                "of %s are not sent. Update the hub: the next sync then sends them (so does "
                "fm hub publish %s)" % (task, task))
    if code == "expired":
        return ("an earlier publish got no answer for 7 days; run fm hub publish %s to "
                "publish again or fm hub unpublish %s to drop it" % (task, task))
    return "the hub refused the snapshot (%s%s); not sent until: fm hub publish %s" % (
        problem.get("hub_code") or code,
        " at %s" % problem["field"] if problem.get("field") else "", task)


def show_lines(folder) -> list:
    """Lines for `fm show`, from the files only (no network)."""
    try:
        entry = find(load_registry(), folder)
        if entry is None:
            return []
        task = Path(folder).name
        if not entry.get("id"):
            problem = entry.get("problem")
            if problem:
                return ["hub: " + describe_problem(problem, task)]
            return ["hub: publishing, waiting for the hub (%s)" % entry.get("hub")]
        state = load_state(entry["id"])
        head = "hub: %s" % entry.get("url")
        if state.get("synced_at"):
            head += " (synced %s)" % state["synced_at"].replace("T", " ")[:16]
        lines = [head]
        if state.get("problem"):
            lines.append("hub: " + describe_problem(state["problem"], task))
        elif state.get("put") or sync_pending(folder):
            back = load_backoff()
            why = " (%s)" % back["error"] if back.get("error") and in_backoff() else ""
            lines.append("hub: changes waiting to be sent%s" % why)
        if state.get("frames_hidden") and not state.get("problem"):
            lines.append("hub: " + FRAMES_HIDDEN)
        return lines
    except (hubhome.HomeError, OSError, ValueError):
        return []


def sync_pending(folder) -> bool:
    return marker_name(folder) in marked()
