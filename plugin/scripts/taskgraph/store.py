"""Finding the task folder, locking, atomic update of taskgraph.js."""
from __future__ import annotations

import os
import stat
import sys
import time
from pathlib import Path
from typing import Callable

from . import model, sandbox, settings
from .model import GraphError

FILE = "taskgraph.js"
LOCK_SUFFIX = ".lock"

LOCK_TIMEOUT = 5.0     # seconds to wait for the lock
LOCK_RETRY = 0.05      # pause between lock attempts
DENIED_RETRIES = 20    # refusals in a row without a lock there: the folder is not writable
LOCK_STALE = 30.0      # a lock older than this is removed
REPLACE_ATTEMPTS = 20  # os.replace tries (the browser may hold the file open)
REPLACE_RETRY = 0.05


def _has_graph(folder: Path) -> bool:
    return (folder / FILE).is_file()


def resolve_task(arg: str, cwd: str, root: str | None = None,
                 need_graph: bool = True) -> Path:
    candidates: list[Path] = []
    direct = Path(arg)
    if direct.is_dir():
        candidates.append(direct)
    start = Path(cwd).resolve()
    for anc in [start, *start.parents]:
        if anc.name == arg:
            candidates.append(anc)
        under = anc / ".tasks" / arg
        if under.is_dir():
            candidates.append(under)
    root = settings.clean(root) or settings.get("tasks_dir")
    if root:
        candidates.append(Path(root) / arg)
    for cand in candidates:
        if not cand.is_dir():
            continue
        if need_graph and not _has_graph(cand):
            continue
        return cand
    keyed = _by_key(arg, start, root) if need_graph else []
    if len(keyed) == 1:
        return keyed[0]
    if keyed:
        raise GraphError("%d graphs have the key %s: %s; pass the folder"
                         % (len(keyed), arg, ", ".join(str(f) for f in keyed)))
    raise GraphError("task %s not found; pass the task folder path or --root" % arg)


def _by_key(arg: str, start: Path, root: str | None) -> list[Path]:
    """Graph folders whose key is `arg`, without regard to case: a page shows the key, and the
    folder may have another name. Looked up only when no folder has the name."""
    parents = [anc / ".tasks" for anc in [start, *start.parents]]
    if root:
        parents.append(Path(root))
    found: dict[str, Path] = {}
    for parent in parents:
        try:
            folders = sorted(p for p in parent.iterdir() if _has_graph(p))
        except OSError:  # no such folder, or closed to us
            continue
        for folder in folders:
            try:
                key = (load(folder).get("task") or {}).get("key")
            except (GraphError, AttributeError, UnicodeDecodeError):  # a broken neighbour
                continue
            if isinstance(key, str) and key.casefold() == arg.casefold():
                found.setdefault(os.path.normcase(str(folder.resolve())), folder)
    return list(found.values())


def find_graph_upwards(path: str, max_up: int = 8) -> Path | None:
    p = Path(path).resolve()
    cur = p if p.is_dir() else p.parent
    for _ in range(max_up + 1):
        if _has_graph(cur):
            return cur
        if cur.parent == cur:
            break
        cur = cur.parent
    return None


def load(folder: Path) -> dict:
    path = Path(folder) / FILE
    try:
        with open(path, "r", encoding="utf-8", newline="") as fh:
            text = fh.read()
    except OSError as exc:
        raise GraphError("cannot read %s: %s" % (path, exc)) from None
    return model.parse(text)


def _blocked(folder: Path, exc: OSError) -> GraphError:
    return GraphError("cannot write in %s: %s%s" % (
        folder, exc.strerror or exc,
        "; the agent's sandbox allows only the session's folder: start the session in a folder "
        "that contains the task, or allow this one (%s)" % sandbox.DOCS
        if sandbox.active() else ""))


def _acquire(lock: Path) -> None:
    deadline = time.monotonic() + LOCK_TIMEOUT
    denied = 0
    while True:
        try:
            fd = os.open(str(lock), os.O_CREAT | os.O_EXCL | os.O_WRONLY)
            os.close(fd)
            return
        except FileExistsError:
            pass
        except PermissionError as exc:
            # on Windows a lock being deleted reports this for a moment; retry
            denied = 0 if os.path.exists(str(lock)) else denied + 1
            if os.name != "nt" or denied >= DENIED_RETRIES:
                raise _blocked(lock.parent, exc) from None
        except OSError as exc:  # a read-only file system, no such folder
            raise _blocked(lock.parent, exc) from None
        try:
            if time.time() - lock.stat().st_mtime > LOCK_STALE:
                lock.unlink()
                continue
        except OSError:
            pass  # vanished (or unreadable) meanwhile: retry after the check below
        if time.monotonic() >= deadline:
            raise GraphError("%s is locked by another process; try again" % lock.name)
        time.sleep(LOCK_RETRY)


def _release(lock: Path) -> None:
    try:
        lock.unlink()
    except OSError:
        pass


def _write(path: Path, text: str) -> None:
    tmp = path.with_name("%s.tmp-%d" % (path.name, os.getpid()))
    try:
        with open(tmp, "w", encoding="utf-8", newline="\n") as fh:
            fh.write(text)
        for attempt in range(REPLACE_ATTEMPTS):
            try:
                os.replace(str(tmp), str(path))
                return
            except PermissionError as exc:
                if attempt == REPLACE_ATTEMPTS - 1:
                    raise GraphError("cannot replace %s (file in use?): %s"
                                     % (path.name, exc)) from None
                time.sleep(REPLACE_RETRY)
    finally:
        try:
            tmp.unlink()
        except OSError:
            pass


def _follow_subgraphs(graph: dict, folder: Path, msg: str) -> str:
    """Every write also recomputes the items linked to local subgraphs; the changes go
    into the history line."""
    if not any(isinstance(i.get("sub"), dict) and i["sub"].get("task")
               for i in graph.get("items") or []):
        return msg
    from . import subgraphs
    ids = subgraphs.refresh_local(graph, folder)
    return "; ".join(x for x in [msg] + subgraphs.notes(graph, ids) if x)


def update(folder: Path, change: Callable[[dict], str],
           create: dict | None = None) -> tuple[dict, str]:
    folder = Path(folder)
    path = folder / FILE
    lock = folder / (FILE + LOCK_SUFFIX)
    _acquire(lock)
    try:
        if path.exists():
            graph = load(folder)
        elif create is not None:
            graph = create
        else:
            raise GraphError("no %s in %s" % (FILE, folder))
        msg = change(graph)
        msg = _follow_subgraphs(graph, folder, msg)
        # A top-level `hub` (the hub address) was written by a pre-release build; the task
        # folder carries nothing about the hub, so it goes on the next write.
        graph.pop("hub", None)
        problems = model.validate(graph)
        if problems:
            raise GraphError("; ".join(problems))
        task = graph.setdefault("task", {})
        task["rev"] = int(task.get("rev") or 0) + 1
        now = time.localtime()
        task["updated"] = time.strftime("%Y-%m-%dT%H:%M", now)
        model.add_history(graph, task["rev"], time.strftime("%Y-%m-%dT%H:%M:%S", now), msg)
        _write(path, model.dump(graph))
    finally:
        _release(lock)
    _notify_hub(folder)
    return graph, msg


_ANY = object()


def _same(text: str, graph: dict) -> bool:
    try:
        return model.parse(text) == graph
    except GraphError:
        return False


def replace(folder: Path, graph: dict, expect=_ANY) -> bool:
    """Write `graph` as it is, without a new rev or history line (`fm hub pull`: the hub's
    version replaces the local one). A different file that was there is kept as
    taskgraph.js.bak first; True when such a copy was written. `expect`: the text the caller
    read (None: no file), refused when the file is not that any more. No sync is started."""
    folder = Path(folder)
    problems = model.validate(graph)
    if problems:
        raise GraphError("; ".join(problems))
    path = folder / FILE
    text = model.dump(graph)
    lock = folder / (FILE + LOCK_SUFFIX)
    _acquire(lock)
    try:
        try:
            with open(path, "r", encoding="utf-8", newline="") as fh:
                old = fh.read()
        except FileNotFoundError:
            old = None
        except OSError as exc:
            raise GraphError("cannot read %s: %s" % (path, exc)) from None
        if expect is not _ANY and old != expect:
            raise GraphError("%s changed meanwhile; run the command again" % path)
        if old is not None and _same(old, graph):
            return False  # the same graph: the file stays as it is, key order and all
        kept = old is not None and old != text
        if kept:
            _write(folder / (FILE + ".bak"), old)
        _write(path, text)
    finally:
        _release(lock)
    return kept


def keep_copy(folder: Path, old: bytes) -> None:
    """Keep the graph's text from before a big change as taskgraph.js.bak."""
    _write(Path(folder) / (FILE + ".bak"), old.decode("utf-8"))


def hub_on() -> bool:
    """hubhome.hub_enabled() without importing the hub modules: graph commands load none of
    them while the hub is off."""
    try:
        return stat.S_ISREG(os.stat(str(Path.home() / ".flagman" / "config.json")).st_mode)
    except OSError:
        return False


def hub_hidden() -> bool:
    """The hub's files are there but closed to this process: ~/.flagman is only for its owner,
    and on Windows a sandboxed command is not the owner."""
    try:
        os.stat(str(Path.home() / ".flagman" / "config.json"))
        return False
    except PermissionError:
        return True
    except OSError:
        return False


def _notify_hub(folder: Path) -> None:
    """A published graph changed: start a background sync (hubstate.after_write). While the
    hub is off this is one stat of ~/.flagman/config.json, so writes stay as fast as in 1.0."""
    try:
        if not hub_on():
            if sandbox.active() and hub_hidden():
                sys.stderr.write(sandbox.NOT_SENT)
            return
        from . import hubstate
        if not hubstate.after_write(folder):
            sys.stderr.write(sandbox.NOT_SENT)
    except Exception:  # the write is done; the hub must never fail it
        pass
