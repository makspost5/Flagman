"""`fm hub migrate`: publish every local graph found under some folders, the ones the hub
does not have yet, in one go (moving a machine from Flagman 1.0 to 2.0)."""
from __future__ import annotations

import io
import os
import stat
from pathlib import Path

from . import hubhome, hubprep, hubstate, hubsync, model, settings, store
from .hubclient import HubFailure, HubUnreachable, NotSignedIn
from .model import GraphError
from .store import FILE

MAX_DEPTH = 8  # folders below each root
JUNCTION = 0xA0000003  # IO_REPARSE_TAG_MOUNT_POINT; OneDrive folders carry other tags
SKIP = {".git", "node_modules", "venv", ".venv", "__pycache__"}
# right in the home folder only: thousands of program folders there, no tasks
HOME_SKIP = {"AppData", "Library"}
# an earlier publish the person has to decide about (hubstate.describe_problem)
DECIDE = ("expired", "key_reused")


def _walk_into(parent: str, name: str, home: str) -> bool:
    if name in SKIP or (name.startswith(".") and name != ".tasks"):
        return False
    if name in HOME_SKIP and os.path.normcase(parent) == home:
        return False
    try:
        st = os.lstat(os.path.join(parent, name))
    except OSError:
        return False
    # a symlink or a junction may lead anywhere, even outside the root: not followed
    return not (stat.S_ISLNK(st.st_mode) or getattr(st, "st_reparse_tag", 0) == JUNCTION)


def _same_file(folder: Path):
    """One key for one graph however its path is spelled (a case-insensitive macOS disk)."""
    try:
        st = os.stat(str(folder / FILE))
        if st.st_ino:
            return (st.st_dev, st.st_ino)
    except OSError:
        pass
    return os.path.normcase(str(folder))


def find_graphs(roots: list[Path]) -> list[Path]:
    """Graph folders (holding taskgraph.js) under `roots`, nested ones too: resolved, each
    once, sorted by path without regard to case."""
    found: dict[str, Path] = {}
    try:
        home = os.path.normcase(str(Path.home().resolve()))
    except (RuntimeError, KeyError, OSError):  # no home folder known
        home = ""
    for root in roots:
        top = Path(root).resolve()
        base = len(top.parts)
        for here, dirs, files in os.walk(str(top), followlinks=False):
            if FILE in files:
                path = Path(here).resolve()
                found.setdefault(_same_file(path), path)
            if len(Path(here).parts) - base >= MAX_DEPTH:
                dirs[:] = []
                continue
            dirs[:] = [d for d in dirs if _walk_into(here, d, home)]
    return sorted(found.values(), key=lambda p: str(p).lower())


def migrate(args: list[str], cwd: str, out, err, user_agent: str) -> int:
    flags = {a for a in args if a.startswith("--")}
    unknown = flags - {"--dry-run"}
    if unknown:
        raise hubsync.HubUsage("migrate does not take %s" % ", ".join(sorted(unknown)))
    dry = "--dry-run" in flags
    roots = []
    for arg in (a for a in args if not a.startswith("--")):
        path = Path(cwd) / os.path.expanduser(arg)
        if not path.is_dir():
            raise hubsync.HubUsage("no such folder: %s" % arg)
        roots.append(path.resolve())
    if not roots:
        tasks = settings.clean(settings.get("tasks_dir"))
        here = Path(cwd).resolve()
        if here == Path.home().resolve() or here == Path(here.anchor):
            here = None  # the whole home folder or drive: only when given on purpose
        roots = [Path(p).resolve() for p in (tasks, here) if p and Path(p).is_dir()]
    graphs = find_graphs(roots)
    if not graphs:
        err.write("error: no graphs found%s; pass the folders: fm hub migrate DIR...\n"
                  % (" in " + ", ".join(str(r) for r in roots) if roots else ""))
        return 1
    if dry:
        return _run(graphs, (hubhome.load_config() or {}).get("hub"), True, out, err, user_agent)
    hub = hubsync._config()["hub"]  # the hub is off: its error, nothing sent
    lock = hubstate.Lock()
    if not lock.acquire(wait=hubsync.LOCK_WAIT):
        raise HubFailure("another fm hub command or sync is running; try again")
    try:
        return _run(graphs, hub, False, out, err, user_agent, lock)
    finally:
        lock.release()
        hubsync._spawn_if_marked()


def _check(folder: Path, registry: list, hub: str | None, context: dict) -> tuple[str, str]:
    """("skipped", why) | ("already", url) | ("publish", "") for one graph, without the hub."""
    try:
        graph = store.load(folder)
    except GraphError as exc:
        return "skipped", str(exc)
    problems = model.validate(graph)
    if problems:
        return "skipped", problems[0]
    entry = hubstate.find(registry, folder) if hub else None
    if entry is not None and entry.get("hub") != hub:
        return "skipped", "published on %s" % entry.get("hub")
    if entry is not None and not entry.get("id"):
        problem = entry.get("problem") or {}
        if problem.get("code") in DECIDE:  # it may be on the hub already: a copy is not made
            return "skipped", hubstate.describe_problem(problem, folder.name)
    if entry is not None and entry.get("id"):
        problem = hubstate.load_state(entry["id"]).get("problem") or {}
        if problem.get("code") == "gone":  # deleted on the hub, maybe on purpose
            return "skipped", hubstate.describe_problem(problem, folder.name)
        if not problem:
            return "already", str(entry.get("url") or "")
    try:
        hubprep.prepare(graph, context)
    except hubprep.PrepareError as exc:
        return "skipped", str(exc)
    return "publish", ""


def _run(graphs: list[Path], hub: str | None, dry: bool, out, err, user_agent: str,
         lock: hubstate.Lock | None = None) -> int:
    registry = hubstate.load_registry() if hub else []
    context = hubsync._context()
    count = {"publish": 0, "already": 0, "skipped": 0, "not sent": 0}
    stop = None
    for folder in graphs:
        label = "%s (%s)" % (folder.name, folder)
        if lock is not None:
            lock.touch()  # held past LOCK_STALE it would be taken over by a background sync
        if stop is not None:
            count["not sent"] += 1
            out.write("not sent: %s\n" % label)
            continue
        what, text = _check(folder, registry, hub, context)
        if what == "publish" and dry:
            out.write("to publish: %s\n" % label)
        elif what == "publish":
            what, text = _publish(folder, user_agent)
            if what == "not sent":
                stop = text
                out.write("not sent: %s\n" % label)
            else:
                out.write("%s: %s: %s\n" % ("published" if what == "publish" else what,
                                             label, text))
        else:
            out.write("%s: %s: %s\n" % (what, label, text))
        count[what] += 1
    if dry:
        out.write("%d to publish, %d already on the hub, %d skipped (%d graphs)\n"
                  % (count["publish"], count["already"], count["skipped"], len(graphs)))
    else:
        out.write("%d published, %d already on the hub, %d skipped, %d not sent (%d graphs)\n"
                  % (count["publish"], count["already"], count["skipped"], count["not sent"],
                     len(graphs)))
    if stop is not None:
        err.write("error: %s; run fm hub migrate again to send the rest\n" % stop)
    return 1 if count["skipped"] or count["not sent"] else 0


def _publish(folder: Path, user_agent: str) -> tuple[str, str]:
    """("publish", url) | ("skipped", why) | ("not sent", why): the hub cannot take more now."""
    said, problem = io.StringIO(), io.StringIO()
    try:
        code = hubsync._publish(folder, False, said, problem, user_agent)
    except (hubsync.Postponed, NotSignedIn, HubUnreachable) as exc:
        return "not sent", str(exc)
    except HubFailure as exc:
        return "skipped", str(exc)
    if code == 0:
        entry = hubstate.find(hubstate.load_registry(), folder) or {}
        return "publish", str(entry.get("url") or "")
    first = (problem.getvalue().strip().splitlines() or ["the hub refused it"])[0]
    return "skipped", first[len("error: "):] if first.startswith("error: ") else first
