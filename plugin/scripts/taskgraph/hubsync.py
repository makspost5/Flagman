"""Publishing graphs to the team hub and keeping them up to date.

`fm hub publish | link | status | unpublish | sync`. A graph write never waits for the hub:
it marks the folder and starts `fm hub sync` in the background (hubstate.after_write); the
prompt hook does the same to pull the journal. The sync sends each marked graph's snapshot
as docs/hub/protocol.md asks: at most one PUT in flight per graph, its body stored before it
is sent and resent as it is until the hub answers; a 409 stops the graph until the owner
decides; an unreachable hub pauses all syncs for a growing time. Then it sends the queued
notes (hubnotes), each with its Idempotency-Key, and pulls the journal from its cursor
(hubjournal.absorb).
"""
from __future__ import annotations

import json
import re
import secrets
import time
from pathlib import Path

from . import (hubclient, hubhome, hubjournal, hubnotes, hubprep, hubstate, sandbox, store,
               subgraphs)
from .hubclient import HubError, HubFailure, HubUnreachable, NotSignedIn
from .hubstate import BLOCKING
from .model import GraphError

SYNC_TIMEOUT = 5.0       # seconds per request in the background
COMMAND_TIMEOUT = 10.0   # while a person waits at the terminal
LOCK_WAIT = 30.0         # a foreground command waits this long for a running sync
PAUSE_FIRST = 15         # seconds of the first pause while the hub is unreachable
PAUSE_MAX = 1800
PAUSE_SIGNED_OUT = 1800  # until the person signs in again (login clears it)
HOST_NAMES = 5           # full host names remembered per machine
KEY_DAYS = 7             # the hub remembers an Idempotency-Key this long
WAIT_MAX = 86400         # a background sync waits out pauses this long at most
PULL_LIMIT = 500         # entries per page, the most the hub gives
PULL_PAGES = 20          # pages per sync; the rest comes with the next one


valid_id = hubstate.valid_id
# the hub's answer to a snapshot field it does not know, when that field is an item's
# subgraph link: the hub is older than this plugin
_SUB_FIELD = re.compile(r"(?:^|\.)items\[[0-9]+\]\.sub\Z")


class HubUsage(Exception):
    """Bad `fm hub` command line: one line, exit 2."""


class Postponed(HubFailure):
    """`fm hub publish` could not reach the hub; the graph stays queued for the next sync."""


class _Later(Exception):
    """The hub cannot be reached now: keep everything queued and pause."""

    def __init__(self, message: str, retry_after: float | None = None,
                 pause: float | None = None) -> None:
        super().__init__(message)
        self.retry_after, self.pause = retry_after, pause


# ---------------------------------------------------------------- shared


def _say(out, text: str) -> None:
    out.write(text + "\n")


def _config() -> dict:
    config = hubhome.load_config()
    if config is None or not config.get("hub"):
        raise HubFailure("the hub is off; sign in first: fm hub login URL")
    return config


def _session(config: dict, user_agent: str, timeout: float) -> hubclient.Session:
    try:
        creds = hubhome.load_credentials()
    except hubhome.HomeError as exc:
        raise NotSignedIn(str(exc)) from None
    if creds is None:
        raise NotSignedIn("not signed in; run: fm hub login")
    if creds.get("hub") and creds["hub"] != config["hub"]:
        raise NotSignedIn("signed in to %s, not to %s; run: fm hub login"
                          % (creds["hub"], config["hub"]))
    from .hubcli import _direct, _reviver
    client = hubclient.Client(config["hub"], ca_file=config.get("ca_file"), timeout=timeout,
                              user_agent=user_agent, revive=_reviver(config),
                              direct=_direct(config["hub"]))
    return hubclient.Session(client, creds)


def _transient(exc: HubError) -> bool:
    """Worth sending again later: 408, 429, 5xx, or an answer that is not the hub's."""
    return exc.status in (408, 429) or exc.status >= 500 or \
        exc.code in ("bad_response", "redirect")


def _later(exc: HubFailure) -> _Later:
    later = _Later(str(exc), getattr(exc, "retry_after", None))
    later.__cause__ = exc  # raised after the except: sandbox.blocked() looks for the first error
    return later


def _task_name(entry: dict) -> str:
    return Path(entry["folder"]).name


def _resolve_folder(task: str | None, cwd: str, root: str | None) -> Path:
    if task:
        return store.resolve_task(task, cwd, root)
    found = store.find_graph_upwards(cwd)
    if found is None:
        raise HubUsage("no task folder here; pass TASK (the folder name or path)")
    return found


def _options(args: list, flags: tuple, cmd: str) -> tuple:
    given = {a for a in args if a.startswith("--")}
    unknown = given - set(flags)
    if unknown:
        raise HubUsage("%s does not take %s" % (cmd, ", ".join(sorted(unknown))))
    pos = [a for a in args if not a.startswith("--")]
    if len(pos) > 1:
        raise HubUsage("%s takes one TASK" % cmd)
    return (pos[0] if pos else None), given


# ---------------------------------------------------------------- one graph


def _send_create(sess: hubclient.Session, entry: dict) -> bool:
    """Send the stored POST /graphs. True when the graph exists on the hub now."""
    create = entry["create"]
    reached_at = create.get("reached_at")
    if isinstance(reached_at, (int, float)) and time.time() - reached_at > KEY_DAYS * 86400:
        entry["create"] = None  # the hub may have forgotten the key: the person decides
        entry["problem"] = {"code": "expired"}
        return False
    try:
        _, body, _ = sess.request("POST", "/api/v1/graphs",
                                  data=create["body"].encode("utf-8"),
                                  headers={"Idempotency-Key": create["key"]})
    except HubUnreachable as exc:
        if exc.maybe_sent:
            _reached(create)
        raise _later(exc) from None
    except HubError as exc:
        _reached(create)
        if _transient(exc):
            raise _later(exc) from None
        entry["create"] = None  # refused for good
        if _old_hub(exc):
            entry["problem"] = _old_hub_problem(sess)
            return False
        entry["problem"] = {"code": "key_reused" if exc.code == "idempotency_key_reused"
                            else "refused", "hub_code": exc.code, "field": exc.field,
                            "message": exc.text}
        return False
    gid, url, rev = (body or {}).get("id"), (body or {}).get("url"), (body or {}).get("rev")
    if not valid_id(gid) or not _is_int(rev) \
            or not isinstance(url, str) or not url.lower().startswith(("https://", "http://")):
        _reached(create)
        raise _Later("the hub sent an answer to publish without a graph id")
    snapshot = _decode(create["body"])["snapshot"]
    state = hubstate.load_state(gid)
    state.update(rev=rev, sent=hubprep.content_hash(snapshot), put=None, problem=None,
                 synced_at=hubstate.now_iso(),
                 wait_since=_wait_since(body.get("wait_since"), snapshot))
    hubstate.save_state(gid, state)
    entry.update(id=gid, url=hubclient.clean(url, 500), create=None, problem=None)
    return True


def _reached(create: dict) -> None:
    """The first attempt that may have reached the hub starts the 7 days of its key."""
    if not isinstance(create.get("reached_at"), (int, float)):
        create["reached_at"] = time.time()


def _send_put(sess: hubclient.Session, gid: str, state: dict) -> None:
    """Send the stored PUT and record the hub's answer in `state` (saved)."""
    put = state["put"]
    try:
        _, body, _ = sess.request("PUT", "/api/v1/graphs/%s/snapshot" % gid,
                                  data=put["body"].encode("utf-8"))
    except HubUnreachable as exc:
        raise _later(exc) from None
    except HubError as exc:
        if _transient(exc):
            raise _later(exc) from None
        state["put"] = None  # refused for good: never resent
        if exc.code == "rev_conflict":
            rev = (exc.details or {}).get("rev") if isinstance(exc.details, dict) else None
            state["problem"] = {"code": "conflict", "rev": rev if _is_int(rev) else None}
        elif exc.status == 404:
            state["problem"] = {"code": "gone"}
        elif exc.status == 403:
            state["problem"] = {"code": "owner", "owner": _owner(sess, gid)}
        elif _old_hub(exc):
            state["problem"] = _old_hub_problem(sess)
        else:
            state["problem"] = {"code": "refused", "hub_code": exc.code, "field": exc.field,
                                "message": exc.text}
        hubstate.save_state(gid, state)
        return
    rev = (body or {}).get("rev")
    if not _is_int(rev):
        raise _Later("the hub answered the snapshot without a rev")
    snapshot = _decode(put["body"])["snapshot"]
    state.update(rev=rev, sent=put["hash"], put=None, problem=None,
                 synced_at=hubstate.now_iso(),
                 wait_since=_wait_since(body.get("wait_since"), snapshot))
    hubstate.save_state(gid, state)


def _old_hub(exc: HubError) -> bool:
    return exc.status == 400 and exc.code == "unknown_field" \
        and isinstance(exc.field, str) and _SUB_FIELD.search(exc.field) is not None


def _hub_version(sess: hubclient.Session) -> str | None:
    try:
        version = (sess.request("GET", "/api/v1/info")[1] or {}).get("hub_version")
    except HubFailure:
        return None
    return hubclient.clean(version, 100) if isinstance(version, str) else None


def _takes_frames(sess: hubclient.Session) -> bool:
    """Whether the hub knows the frames of groups (protocol feature "group_frames")."""
    try:
        features = (sess.request("GET", "/api/v1/info")[1] or {}).get("features")
    except HubUnreachable as exc:
        raise _later(exc) from None
    except HubError as exc:
        if _transient(exc):
            raise _later(exc) from None
        return False
    return isinstance(features, list) and "group_frames" in features


def _old_hub_problem(sess: hubclient.Session) -> dict:
    """The hub does not know `sub`: stop the graph until the hub or this plugin changes,
    rather than send the same snapshot to be refused after every write."""
    return {"code": "old_hub", "plugin": sess.client.user_agent,
            "hub_version": _hub_version(sess)}


def _old_hub_gone(sess: hubclient.Session, problem: dict) -> bool:
    """Another plugin, or the hub answers with another version: worth sending again."""
    if problem.get("plugin") != sess.client.user_agent:
        return True
    version = _hub_version(sess)
    return version is not None and version != problem.get("hub_version")


def _owner(sess: hubclient.Session, gid: str) -> str | None:
    try:
        owner = (sess.request("GET", "/api/v1/graphs/%s" % gid)[1] or {}).get("owner")
        login = owner.get("login") if isinstance(owner, dict) else None
        return hubclient.clean(login, 100) if isinstance(login, str) else None
    except HubFailure:
        return None


def _wait_since(value, snapshot: dict) -> dict:
    """wait_since with the prepared `wait` of each item it was received for (protocol "Answers
    and wait-me"): an answer moves an item only while its question is the same."""
    if not isinstance(value, dict):
        return {}
    waits = {it.get("id"): it.get("wait") or "" for it in snapshot.get("items") or []}
    return {k: {"since": v, "wait": waits.get(k, "")} for k, v in value.items()
            if isinstance(k, str) and _is_int(v)}


def _sync_graph(sess: hubclient.Session, entry: dict, graphs: list,
                context: dict) -> HubError | None:
    """Bring one published graph up to date: push, then pull. Raises _Later when the hub
    cannot be reached; returns the hub's refusal to give the journal, if it refused."""
    _follow_subgraphs(sess, entry)
    _push_graph(sess, entry, graphs, context)
    if valid_id(entry.get("id")) and not entry.get("create"):
        _send_notes(sess, entry["id"])
        return _pull(sess, entry, context)
    return None


class _NoChange(Exception):
    """Nothing to write after all: the graph changed meanwhile."""


def _follow_subgraphs(sess: hubclient.Session, entry: dict) -> None:
    """Before the snapshot goes: set the items linked to hub graphs from the hub, and write
    the hub id of each local subgraph published meanwhile, through a graph write (history
    "A3: done <- subgraph ...", in the graph's language), so that the snapshot sent next carries both. Items with a
    local folder follow it on every write already. Raises _Later when the hub cannot be
    reached."""
    folder = Path(entry["folder"])
    try:
        graph = store.load(folder)
    except GraphError:
        return  # the push says what is wrong with it
    if not subgraphs.hub_links(graph) and not subgraphs.has_local_links(graph):
        return
    gid = entry.get("id") if valid_id(entry.get("id")) and not entry.get("create") else None
    sums: dict = {}
    try:
        changed = subgraphs.refresh_hub(sess, graph, folder, gid, sums)
    except HubUnreachable as exc:
        raise _later(exc) from None
    except HubError as exc:  # only those worth asking again come out
        raise _later(exc) from None
    if not changed and not subgraphs.fill_hub_ids(graph, folder):
        return
    names = {i: s.get("title") or s.get("graph") for i, s in sums.items()}

    def change(g: dict) -> str:
        moved = subgraphs.apply_hub(g, sums)
        filled = subgraphs.fill_hub_ids(g, folder)
        if not moved and not filled:
            raise _NoChange()
        by_id = {it.get("id"): it for it in g.get("items") or []}
        # no folder name in the history: it goes to the hub with the snapshot
        return "; ".join(subgraphs.notes(g, moved, names) + [
            subgraphs.text(g, "to_hub") % (i, by_id[i]["sub"]["hub"]) for i in filled])
    try:
        store.update(folder, change)
    except (_NoChange, GraphError):
        return  # a graph locked or changed meanwhile: the next sync tries again
    hubstate.unmark(folder)  # the snapshot that follows carries this write


def _send_notes(sess: hubclient.Session, gid: str) -> None:
    """Send the queued notes, oldest first, each body exactly as stored with its key. They
    wait while the snapshot does not go (the hub would not know a new item yet)."""
    if hubstate.load_state(gid).get("problem"):
        return
    try:
        _send_outbox(sess, gid)
    except hubhome.HomeError:
        # a command holds the notes (they stay queued for the next sync), or a damaged notes
        # file (fm show and fm TASK note say so): snapshots and pulls still go
        pass


def _notes_due(gid: str) -> bool:
    """Queued notes this sync can send: not while the snapshot is stopped."""
    return hubnotes.pending(gid) and not hubstate.load_state(gid).get("problem")


def _send_outbox(sess: hubclient.Session, gid: str) -> None:
    for note in hubnotes.load_outbox(gid):
        key = note["key"]
        at = note.get("reached_at")
        if isinstance(at, (int, float)) and time.time() - at > KEY_DAYS * 86400:
            hubnotes.take_back(gid, key, "got no answer for 7 days, may have reached the "
                                         "hub; check the journal before sending it again")
            continue
        try:
            sess.request("POST", "/api/v1/graphs/%s/entries" % gid,
                         data=note["request"].encode("utf-8"),
                         headers={"Idempotency-Key": key})
        except HubUnreachable as exc:
            if exc.maybe_sent:
                hubnotes.reached(gid, key)
            raise _later(exc) from None
        except HubError as exc:
            hubnotes.reached(gid, key)
            if _transient(exc):
                raise _later(exc) from None
            field = hubclient.clean(exc.field, 64) if isinstance(exc.field, str) else ""
            hubnotes.take_back(gid, key, "the hub refused it: %s%s" % (
                hubclient.clean(exc.code, 40) if isinstance(exc.code, str) and exc.code
                else exc.status, " at %s" % field if field else ""))
            continue
        hubnotes.sent(gid, key)


def _pull(sess: hubclient.Session, entry: dict, context: dict,
          move_filter=None) -> HubError | None:
    """Pull journal entries after the cursor into the inbox (hubjournal.absorb; move_filter
    as there). Returns the hub's refusal, if it refused."""
    gid = entry["id"]
    state = hubstate.load_state(gid)
    if (state.get("problem") or {}).get("code") == "gone":
        return None
    since = state["seq"] if _is_int(state.get("seq")) and state["seq"] > 0 else 0
    got, failure, refusal = [], None, None
    try:
        for _ in range(PULL_PAGES):
            _, body, _ = sess.request("GET", "/api/v1/graphs/%s/entries?since=%d&limit=%d"
                                      % (gid, since, PULL_LIMIT))
            page = body.get("entries") if isinstance(body, dict) else None
            if not isinstance(page, list):
                raise _Later("the hub sent journal entries in a form fm does not know")
            page = [e for e in page if isinstance(e, dict) and _is_int(e.get("seq"))
                    and e["seq"] > since]
            got += page
            if not page or body.get("more") is not True:
                break
            since = max(e["seq"] for e in page)
    except HubUnreachable as exc:
        failure = _later(exc)
    except HubError as exc:
        if _transient(exc):
            failure = _later(exc)
        else:
            refusal = exc
        # refused otherwise (a deleted graph too: the next snapshot finds that out and says
        # so): the cursor stays, the next sync asks again
    except _Later as exc:
        failure = exc
    user = sess.creds.get("user") if isinstance(sess.creds.get("user"), dict) else {}
    if not failure:
        state["pulled_at"] = time.time()
    hubjournal.absorb(gid, state, got, entry["folder"], context, user.get("id"),
                      move_filter=move_filter)
    hubstate.save_state(gid, state)
    if failure:
        raise failure
    return refusal


def _push_graph(sess: hubclient.Session, entry: dict, graphs: list, context: dict) -> None:
    """Send the stored publish or PUT, then the snapshot when it changed."""
    if entry.get("create"):
        try:
            done = _send_create(sess, entry)
        finally:
            hubstate.save_registry(graphs)
        if not done:
            return
    gid = entry.get("id")
    if not valid_id(gid):
        return
    state = hubstate.load_state(gid)
    problem = state.get("problem") or {}
    if problem.get("code") == "old_hub" and _old_hub_gone(sess, problem):
        state["problem"] = None
        hubstate.save_state(gid, state)
    elif problem.get("code") in BLOCKING:
        return
    if state.get("put"):  # an unanswered PUT goes first, exactly as it was
        _send_put(sess, gid, state)
        if state.get("problem"):
            return
    # before the file is read: a write from now on shows as a change (changed_since_sync)
    state["read_mtime"] = hubstate.graph_mtime(entry["folder"])
    try:
        local = store.load(Path(entry["folder"]))
        snapshot = hubprep.prepare(local, context, base_rev=state["rev"])
        digest = hubprep.content_hash(snapshot)
        # an older hub gets the graph without frames; fm show and fm hub status say so
        hidden = hubprep.has_frames(local) and digest != state.get("sent") \
            and not _takes_frames(sess)
        if hidden:
            snapshot = hubprep.prepare(hubprep.without_frames(local), context,
                                       base_rev=state["rev"])
            digest = hubprep.content_hash(snapshot)
        state["frames_hidden"] = hidden
    except (GraphError, hubprep.PrepareError) as exc:
        state["problem"] = {"code": "local", "message": str(exc)}
        if isinstance(exc, hubprep.PrepareError):
            state["problem"]["why"] = exc.code
        hubstate.save_state(gid, state)
        return
    if state.get("problem") or digest != state.get("sent"):
        state["problem"] = None
    if digest == state.get("sent"):
        hubstate.save_state(gid, state)
        return
    body = hubprep.encode({"base_rev": state["rev"], "snapshot": snapshot})
    state["put"] = {"body": body.decode("utf-8"), "hash": digest}
    hubstate.save_state(gid, state)  # stored before it is sent
    _send_put(sess, gid, state)


def _decode(text: str) -> dict:
    return json.loads(text)


def _is_int(value) -> bool:
    return isinstance(value, int) and not isinstance(value, bool)


# ---------------------------------------------------------------- background sync


def run_sync(user_agent: str, rounds: int = 5, wait: bool = False) -> int:
    """`fm hub sync`: send what writes asked for, then go again if more came in meanwhile.
    `wait` (the detached process): while the hub is unreachable and something waits to be
    sent, sleep until the pause ends and try again, so that the last write of the day still
    arrives; one such sleeper per machine. Quiet: what happened is in ~/.flagman (fm hub
    status, fm show)."""
    if not hubhome.hub_enabled():
        return 0
    deadline = time.time() + WAIT_MAX
    while True:
        _run_rounds(user_agent, rounds)
        # only writes wait out a pause; a pull comes with the next prompt anyway
        if not wait or not hubstate.marked() or not hubstate.in_backoff() \
                or time.time() > deadline:
            return 0
        sleeper = hubstate.Lock("sleeper")
        if not sleeper.acquire():
            return 0  # another process already waits for the pause to end
        try:
            while hubstate.in_backoff() and time.time() < deadline:
                left = float(hubstate.load_backoff().get("next_try") or 0) - time.time()
                _sleep(max(0.05, min(30.0, left)))
                sleeper.touch()
        finally:
            sleeper.release()


_sleep = time.sleep  # tests replace it


def _run_rounds(user_agent: str, rounds: int) -> None:
    lock = hubstate.Lock()
    for _ in range(rounds):
        if hubstate.in_backoff() or not lock.acquire():
            return  # paused, or the process that holds the lock sees the new requests
        try:
            for _ in range(rounds):
                if not _sync_marked(lock, user_agent):
                    break
        except Exception as exc:  # a bug must not make every write start a crashing sync
            _pause("sync failed: %s" % (str(exc) or type(exc).__name__), PAUSE_MAX)
        finally:
            lock.release()
        # a write that came after the last look found the lock taken and left it to us
        if not hubstate.requested():
            return


def _sync_marked(lock: hubstate.Lock, user_agent: str) -> bool:
    """One pass over the graphs that asked for a sync or have something unanswered.
    False when there was nothing to do or the hub is unreachable."""
    config = hubhome.load_config() or {}
    graphs = hubstate.load_registry()
    wanted, pulls = hubstate.marked(), hubstate.marked("pull")
    known = {hubstate.marker_name(g["folder"]) for g in graphs}
    for kind, names in (("want", wanted), ("pull", pulls)):
        for name in names - known:  # unpublished meanwhile
            try:
                (hubstate.sync_dir() / kind / name).unlink()
            except OSError:
                pass
    work = [g for g in graphs if g.get("hub") == config.get("hub") and (
        hubstate.marker_name(g["folder"]) in wanted | pulls or g.get("create")
        or (valid_id(g.get("id")) and (hubstate.load_state(g["id"]).get("put")
                                       or _notes_due(g["id"]))))]
    for g in graphs:
        if g.get("hub") != config.get("hub"):
            hubstate.unmark(g["folder"])  # published on another hub: waits for that one
            hubstate.unmark(g["folder"], "pull")
    if not work:
        return False
    try:
        sess = _session(config, user_agent, SYNC_TIMEOUT)
    except NotSignedIn as exc:
        _pause(str(exc), PAUSE_SIGNED_OUT, kind="signed_out")
        return False
    except HubFailure as exc:
        _pause(str(exc), PAUSE_MAX)
        return False
    context = _context()
    for entry in work:
        lock.touch()
        name = hubstate.marker_name(entry["folder"])
        kinds = [k for k, names in (("want", wanted), ("pull", pulls)) if name in names] \
            or ["want"]
        for kind in kinds:  # a write from now on marks it again
            hubstate.unmark(entry["folder"], kind)
        try:
            _sync_graph(sess, entry, graphs, context)
        except _Later as exc:
            _mark(entry["folder"], kinds)
            _pause(str(exc), exc.pause, exc.retry_after)
            return False
        except NotSignedIn as exc:
            _mark(entry["folder"], kinds)
            _pause(str(exc), PAUSE_SIGNED_OUT, kind="signed_out")
            return False
        except hubhome.HomeError:
            _mark(entry["folder"], kinds)  # ~/.flagman itself fails: pause them all
            raise
        except Exception as exc:  # this graph only: note it and go on with the others
            _note_failure(entry, exc)
    hubstate.save_backoff(None)
    return hubstate.requested()  # another pass only for what was asked for meanwhile


def _mark(folder, kinds: list) -> None:
    for kind in kinds:
        hubstate.mark(folder, kind)


def _note_failure(entry: dict, exc: Exception) -> None:
    """An unexpected error in one graph: shown by fm show and status, retried on its next
    write, and the other graphs still go."""
    if not valid_id(entry.get("id")):
        return
    try:
        state = hubstate.load_state(entry["id"])
        state["problem"] = {"code": "local", "message": "sync failed: %s"
                            % hubclient.clean(str(exc) or type(exc).__name__)}
        hubstate.save_state(entry["id"], state)
    except Exception:
        pass


def _context() -> dict:
    """local_context() with the full host name remembered in ~/.flagman/sync/host.json, so
    that a slow DNS does not send the company's domain."""
    path = hubstate.sync_dir() / "host.json"
    try:
        known = hubhome._read_json(path) or {}
    except hubhome.HomeError:
        known = {}
    name = hubprep.socket.gethostname()
    seen = known.get("fqdns") if known.get("name") == name else None
    seen = [f for f in seen if isinstance(f, str)][:HOST_NAMES] if isinstance(seen, list) else []
    context = hubprep.local_context(tuple(seen))
    # every full name seen lately: off the VPN DNS may give mypc.local, which must not
    # push out the company's name for the day DNS does not answer at all
    fqdn = context["fqdn"]
    if fqdn and seen[:1] != [fqdn]:  # the one seen last goes first
        try:
            hubstate._write(path, {"name": name, "fqdns": (
                [fqdn] + [f for f in seen if f != fqdn])[:HOST_NAMES]})
        except hubhome.HomeError:
            pass
    return context


def _pause(message: str, pause: float | None = None, retry_after: float | None = None,
           kind: str | None = None) -> None:
    back = hubstate.load_backoff()
    failures = int(back.get("failures") or 0) + 1 if isinstance(back.get("failures"), int) \
        else 1
    wait = pause if pause is not None else min(PAUSE_MAX, PAUSE_FIRST * 2 ** (failures - 1))
    if retry_after is not None:
        wait = max(wait, min(retry_after, PAUSE_MAX))
    data = {"failures": failures, "error": hubclient.clean(message),
            "since": back.get("since") or hubstate.now_iso(), "next_try": time.time() + wait}
    if kind:
        data["kind"] = kind
    hubstate.save_backoff(data)


# ---------------------------------------------------------------- commands


def _locked(fn, wait: float = LOCK_WAIT):
    def run(*args, **kwargs):
        lock = hubstate.Lock()
        if not lock.acquire(wait=wait):
            raise HubFailure("another fm hub command or sync is running; try again")
        try:
            return fn(*args, **kwargs)
        finally:
            lock.release()
    return run


def publish(args: list, cwd: str, root: str | None, out, err, user_agent: str) -> int:
    task, flags = _options(args, ("--overwrite",), "publish")
    folder = _resolve_folder(task, cwd, root)
    try:
        return _locked(_publish)(folder, "--overwrite" in flags, out, err, user_agent)
    finally:
        _spawn_if_marked()


def settle_now(folder: Path, user_agent: str) -> bool:
    try:
        return _locked(settle)(folder, user_agent)
    finally:
        _spawn_if_marked()


def _spawn_if_marked() -> None:
    """Writes made while a foreground command held the lock found it taken: sync them now."""
    try:
        if hubstate.requested() and not hubstate.in_backoff():
            hubstate.spawn()
    except Exception:
        pass


def _publish(folder: Path, overwrite: bool, out, err, user_agent: str,
             timeout: float = COMMAND_TIMEOUT) -> int:
    config = _config()
    hub = config["hub"]
    graphs = hubstate.load_registry()
    entry = hubstate.find(graphs, folder)
    name = folder.name
    if entry is not None and entry.get("hub") != hub:
        raise HubFailure("%s is published on %s; to publish it on %s, first run: "
                         "fm hub unpublish %s" % (name, entry.get("hub"), hub, name))
    if entry is not None and not entry.get("id") and not entry.get("create"):
        graphs.remove(entry)  # an earlier publish the hub refused: start over
        entry = None
    if entry is not None and entry.get("id") and not valid_id(entry["id"]):
        raise HubFailure("%s has a damaged entry in %s; run: fm hub unpublish %s"
                         % (name, hubstate.registry_path(), name))
    if entry is not None and entry.get("id"):
        state = hubstate.load_state(entry["id"])
        problem = state.get("problem") or {}
        if problem.get("code") == "conflict":
            if not overwrite:
                err.write("error: %s\n" % hubstate.describe_problem(problem, name))
                return 1
            if not _is_int(problem.get("rev")):
                raise HubFailure("the hub did not say which version it holds; try again later")
            state.update(rev=problem["rev"], problem=None, put=None, sent=None)
        elif problem.get("code") == "gone":
            hubstate.drop_state(entry["id"])
            graphs.remove(entry)
            entry = None
        elif problem.get("code") == "owner":
            raise HubFailure(hubstate.describe_problem(problem, name))
        elif problem:
            state["problem"] = None  # refused before: try again
        if entry is not None:
            hubstate.save_state(entry["id"], state)
    sess = _session(config, user_agent, timeout)
    context = _context()
    try:  # the first snapshot already carries what the subgraphs say
        _follow_subgraphs(sess, entry or {"folder": str(folder)})
    except _Later:
        pass  # the publish itself finds out; the statuses come with a later sync
    if entry is None:
        try:
            snapshot = _first_snapshot(folder, context)
        except hubprep.PrepareError as exc:
            err.write("error: %s\n" % exc)
            return 1
        entry = _new_entry(folder, hub, snapshot)
        graphs.append(entry)
        hubstate.save_registry(graphs)  # stored before it is sent
    hubstate.unmark(folder)  # a write from now on marks it again
    try:
        _push_graph(sess, entry, graphs, context)  # the journal comes with the next sync
    except _Later as exc:
        hubstate.mark(folder)
        raise Postponed("%s; it is sent again with the next fm write or fm hub publish %s"
                         % (exc, name)) from None
    except BaseException:  # signed out, a file that cannot be written: still to be sent
        hubstate.mark(folder)
        raise
    hubstate.save_backoff(None)  # the hub answers: paused syncs may go
    problem = entry.get("problem") or (
        hubstate.load_state(entry["id"]).get("problem") if entry.get("id") else None)
    if problem:
        err.write("error: %s\n" % hubstate.describe_problem(problem, name))
        return 1
    _mark_parents(folder)
    _say(out, "ok: %s is on the hub: %s" % (name, entry["url"]))
    return 0


class NotNow(HubFailure):
    """The hub cannot be reached, or not at the moment: the same command may work later."""


TOO_BIG = ("too_many", "too_large")  # the graph as a whole is over a limit of the hub


def settle(folder: Path, user_agent: str) -> bool:
    """Send and take now what a published graph and the hub hold for each other, before items
    leave the graph: an answer or a move that came for one of them later would find no item.
    HubFailure (NotNow when it may pass) or HomeError when it cannot be done. A graph that is too
    big for the hub is let through, since fewer items are what helps it: False, for answers are
    not applied to a graph the hub does not hold as it is."""
    graphs = hubstate.load_registry()
    entry = hubstate.find(graphs, folder)
    if entry is None:
        return True
    config = _config()
    if entry.get("hub") != config["hub"]:
        raise HubFailure("%s is published on %s, and fm uses %s now"
                         % (folder.name, entry.get("hub"), config["hub"]))
    for kind in ("want", "pull"):
        hubstate.unmark(folder, kind)
    try:
        refusal = _sync_graph(_session(config, user_agent, COMMAND_TIMEOUT), entry, graphs, _context())
    except BaseException as exc:
        _mark(folder, ["want", "pull"])
        if isinstance(exc, (_Later, HubUnreachable)):
            raise NotNow(str(exc)) from exc
        raise
    hubstate.save_backoff(None)  # the hub answers: paused syncs may go
    gid = entry.get("id")
    state = hubstate.load_state(gid) if valid_id(gid) else {}
    problem = entry.get("problem") or state.get("problem") or {}
    if problem.get("code") == "gone" or (refusal is not None and refusal.status == 404):
        return True  # a deleted graph has no answers
    if problem.get("code") == "refused" and problem.get("hub_code") in TOO_BIG and state:
        state["problem"] = None  # the next sync tries again, with fewer items
        hubstate.save_state(gid, state)
    elif problem and problem.get("why") not in TOO_BIG:
        raise HubFailure(hubstate.describe_problem(problem, folder.name))
    if refusal is not None:
        raise HubFailure("the hub did not give what people wrote: %s" % refusal)
    return not problem


def _first_snapshot(folder: Path, context: dict) -> dict:
    """What a publish stores and sends first. Without frames, since nobody has asked the hub
    yet whether it knows them: the sync that follows at once asks, and sends them."""
    return hubprep.prepare(hubprep.without_frames(store.load(folder)), context)


def _new_entry(folder: Path, hub: str, snapshot: dict) -> dict:
    """A registry entry with its POST /graphs stored before it is first sent."""
    return {"folder": str(folder.resolve()), "hub": hub, "id": None, "url": None,
            "published_at": hubstate.now_iso(), "problem": None,
            "create": {"key": secrets.token_urlsafe(24),
                       "body": hubprep.encode({"snapshot": snapshot}).decode("utf-8"),
                       "first_try_at": time.time(), "reached_at": None}}


def auto_publish(folder: Path, out, err, user_agent: str) -> None:
    """A graph command created a graph while publish=auto: put it on the hub now, or queue it
    for the next sync. Never fails the command, which already succeeded; says in one line
    what became of the graph."""
    name = folder.name
    try:
        config = hubhome.load_config()
        if not config or not config.get("hub") or hubhome.publish_policy(config) != "auto" \
                or hubstate.find(hubstate.load_registry(), folder) is not None:
            return
        if sandbox.in_codex_command() or hubstate.in_backoff():
            # no network in a Codex command (the hooks start the sync); a paused sync already
            # knows the hub does not answer: queue it rather than wait for a timeout
            _queue_or_say(folder, config, out, err, "the next sync sends it")
            return
        quiet = _Buffer()
        try:
            code = _locked(_publish, AUTO_LOCK_WAIT)(folder, False, quiet, quiet, user_agent,
                                                     SYNC_TIMEOUT)
        except NotSignedIn:
            _queue_or_say(folder, config, out, err, "it goes once you sign in: fm hub login")
            return
        except Postponed:
            _say(out, "hub: cannot reach %s now; %s is published with the next sync (fm hub "
                 "link %s prints the link then)" % (config["hub"], name, name))
            return
        if code == 0:
            entry = hubstate.find(hubstate.load_registry(), folder) or {}
            _say(out, "hub: published %s: %s (to take it off: fm hub unpublish %s --delete; "
                 "to publish only on request: fm hub config publish=manual)"
                 % (name, entry.get("url"), name))
            return
        why = quiet.text().strip()
        why = why[len("error: "):] if why.startswith("error: ") else why
        err.write("warning: %s is not on the hub: %s; fix it, then run: fm hub publish %s\n"
                  % (name, why, name))
    except Exception as exc:  # the graph is there all the same; publish can be run by hand
        err.write("warning: %s is not on the hub: %s; run: fm hub publish %s\n"
                  % (name, str(exc) or type(exc).__name__, name))
    finally:
        _spawn_if_marked()


AUTO_LOCK_WAIT = 10.0  # a new graph waits this long for a running sync, then says why not


def _queue_or_say(folder: Path, config: dict, out, err, when: str) -> None:
    """Queue the graph's publish, but only while this machine is signed in (the token may
    still need a refresh) or the hub is the local one: after fm hub logout nothing piles up
    to go out with the next sign-in."""
    name = folder.name
    if not config.get("local") and not hubhome.credentials_path().exists():
        err.write("warning: %s is not on the hub: not signed in; sign in (fm hub login), "
                  "then run: fm hub publish %s\n" % (name, name))
        return
    _locked(_queue, AUTO_LOCK_WAIT)(folder, config["hub"])
    _say(out, "hub: %s waits to be published; %s (fm hub link %s prints the link then)"
         % (name, when, name))


class _Buffer:
    def __init__(self) -> None:
        self.parts: list = []

    def write(self, text: str) -> None:
        self.parts.append(text)

    def text(self) -> str:
        return "".join(self.parts)


def _queue(folder: Path, hub: str) -> None:
    """Store the graph's publish without sending it: the sync sends it once it can."""
    graphs = hubstate.load_registry()
    if hubstate.find(graphs, folder) is not None:
        return
    snapshot = _first_snapshot(folder, _context())
    graphs.append(_new_entry(folder, hub, snapshot))
    hubstate.save_registry(graphs)
    hubstate.mark(folder)


def _mark_parents(folder: Path) -> None:
    """Published graphs next to this one that link to it by folder: their snapshots can
    carry its hub id now, so they sync (after the command, see _spawn_if_marked)."""
    graphs = hubstate.load_registry()
    for parent in subgraphs.local_parents(folder):
        if hubstate.find(graphs, parent) is not None:
            hubstate.mark(parent)


def link(args: list, cwd: str, root: str | None, out, err) -> int:
    task, _ = _options(args, (), "link")
    folder = _resolve_folder(task, cwd, root)
    entry = hubstate.find(hubstate.load_registry(), folder)
    if entry is None or not entry.get("url"):
        err.write("error: %s is not published%s; run: fm hub publish %s\n" % (
            folder.name, " yet" if entry is not None else "", folder.name))
        return 1
    _say(out, entry["url"])
    return 0


def status(args: list, cwd: str, root: str | None, out, err) -> int:
    task, _ = _options(args, (), "status")
    config = hubhome.load_config()
    if config is None or not config.get("hub"):
        _say(out, "the hub is off; turn it on with: fm hub login URL")
        return 0
    try:
        creds = hubhome.load_credentials()
        who = "signed in as @%s" % ((creds.get("user") or {}).get("login") or "?") \
            if creds else "not signed in (fm hub login)"
    except hubhome.HomeError as exc:
        who = "credentials unreadable: %s" % exc
    _say(out, "hub: %s, %s" % (config["hub"], who))
    from . import pluginversion
    found = pluginversion.newer_installed()
    if found is not None:
        _say(out, "plugin: " + pluginversion.restart_hint(found))
    if config.get("local"):
        from . import hublocal
        for line in hublocal.status_line():
            _say(out, line)
    back = hubstate.load_backoff()
    if back.get("error") and (hubstate.in_backoff() or not hubstate.signed_in_since(back)):
        when = time.strftime("%H:%M", time.localtime(back.get("next_try") or 0))
        _say(out, "sync: paused%s since %s: %s" % (
            " until %s" % when if hubstate.in_backoff() else "",
            str(back.get("since") or "?").replace("T", " "), back["error"]))
    graphs = hubstate.load_registry()
    if task is not None:
        entry = hubstate.find(graphs, _resolve_folder(task, cwd, root))
        if entry is None:
            err.write("error: %s is not published\n" % task)
            return 1
        graphs = [entry]
    if not graphs:
        _say(out, "no published graphs; publish one with: fm hub publish TASK")
    for entry in graphs:
        for line in _status_lines(entry, config["hub"]):
            _say(out, line)
    return 0


def _status_lines(entry: dict, hub: str) -> list:
    name = _task_name(entry)
    lines = ["%s: %s" % (name, entry.get("url") or "not published yet")]
    lines.append("  folder: %s" % entry["folder"])
    if entry.get("hub") != hub:
        lines.append("  published on %s, not synced while signed in to another hub"
                     % entry.get("hub"))
    if entry.get("create"):
        lines.append("  publish not answered yet; it is sent again")
    if entry.get("problem"):
        lines.append("  " + hubstate.describe_problem(entry["problem"], name))
    if valid_id(entry.get("id")):
        state = hubstate.load_state(entry["id"])
        lines.append("  rev %s, last synced %s" % (
            state.get("rev"), (state.get("synced_at") or "never").replace("T", " ")))
        drafts, queued = hubnotes.counts(entry["id"])
        if drafts:
            lines.append("  %d note draft%s, not sent until confirmed (fm %s note)"
                         % (drafts, "s" if drafts > 1 else "", name))
        if queued:
            lines.append("  %d note%s waiting to be sent" % (queued, "s" if queued > 1 else ""))
        if state.get("put"):
            lines.append("  a snapshot not answered yet; it is sent again")
        elif hubstate.sync_pending(entry["folder"]):
            lines.append("  changes waiting to be sent")
        if state.get("problem"):
            lines.append("  " + hubstate.describe_problem(state["problem"], name))
        elif state.get("frames_hidden"):
            lines.append("  " + hubstate.FRAMES_HIDDEN)
    return lines


def unpublish(args: list, cwd: str, root: str | None, out, err, user_agent: str) -> int:
    task, flags = _options(args, ("--delete",), "unpublish")
    folder = _resolve_folder(task, cwd, root)
    return _locked(_unpublish)(folder, "--delete" in flags, out, err, user_agent)


def _unpublish(folder: Path, delete: bool, out, err, user_agent: str) -> int:
    graphs = hubstate.load_registry()
    entry = hubstate.find(graphs, folder)
    name = folder.name
    if entry is None:
        err.write("error: %s is not published\n" % name)
        return 1
    gid = entry.get("id")
    if delete and valid_id(gid):
        config = _config()
        if entry.get("hub") != config["hub"]:
            raise HubFailure("%s is on %s; sign in there to delete it" % (name, entry.get("hub")))
        try:
            _session(config, user_agent, COMMAND_TIMEOUT).request(
                "DELETE", "/api/v1/graphs/%s" % gid)
        except HubError as exc:
            if exc.status != 404:
                raise
    graphs.remove(entry)
    hubstate.save_registry(graphs)
    hubstate.unmark(folder)
    hubstate.unmark(folder, "pull")
    unsent = sum(hubnotes.counts(gid)) if valid_id(gid) else 0
    if valid_id(gid):
        hubstate.drop_state(gid)
    if unsent:
        _say(out, "%d note%s not sent to the hub dropped" % (unsent, "s" if unsent > 1 else ""))
    if delete and valid_id(gid):
        _say(out, "ok: %s deleted from the hub and no longer synced" % name)
    elif gid:
        _say(out, "ok: %s is no longer synced; it stays on the hub at %s "
                  "(delete it with: fm hub unpublish %s --delete)" % (name, entry.get("url"), name))
    elif entry.get("create"):
        _say(out, "ok: %s is no longer published (a publish that got no answer may have "
                  "reached the hub; delete it there if it did)" % name)
    else:
        _say(out, "ok: %s is no longer published" % name)
    return 0
