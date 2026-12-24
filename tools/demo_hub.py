"""The live demo of the hub: its real pages (hub/web/static) on sample data, no server.

tools/demo_site.py calls build(OUT) to put it in OUT/hub. The data comes from
examples/hub-demo/hub.txt: people, graphs and journal entries. Every graph is built with the
real fm, and every revision is prepared as fm prepares a snapshot for the hub, so the pages
get what a hub would send. tools/demo_hub.js answers the pages' API calls in the browser from
that data; what a visitor changes stays in their browser tab.
"""
from __future__ import annotations

import contextlib
import io
import json
import os
import re
import shlex
import shutil
import tempfile
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parent.parent
STATIC = ROOT / "hub" / "web" / "static"
DATA = ROOT / "examples" / "hub-demo" / "hub.txt"
STUB = Path(__file__).resolve().parent / "demo_hub.js"
REV_GAP = 40      # minutes between two revisions of a graph
ENTRY_GAP = 3     # minutes between the entries after one revision
CONTEXT = {"os": "posix", "home": "/home/demo", "hosts": [], "fqdn": ""}
KINDS = {"decision", "question", "answer", "handoff", "blocker", "comment"}
GRAPH_ID = re.compile(r"^[a-z0-9]{1,64}$")


@contextlib.contextmanager
def empty_home(tmp: str):
    """Run fm as someone who has never set it up. With a hub, fm publishes each new graph by itself:
    the made-up graphs of the demo would land on the hub of whoever builds it."""
    with mock.patch.dict(os.environ, HOME=tmp, USERPROFILE=tmp):
        yield


def parse(text: str) -> tuple[list[dict], list[dict]]:
    """(people, graphs) from hub.txt; see the comment at its top."""
    people: list[dict] = []
    graphs: list[dict] = []
    for n, raw in enumerate(text.splitlines(), 1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        where = "hub.txt:%d: " % n
        if line.startswith("entry "):
            head, sep, body = line.partition(": ")
            words = head.split()
            if not sep or len(words) != 5 or words[2] not in KINDS or words[4] not in ("agent", "web") \
                    or not graphs or not graphs[-1]["revs"]:
                raise ValueError(where + "entry ITEM|- KIND LOGIN VIA: TEXT after a revision")
            graphs[-1]["revs"][-1]["entries"].append(
                {"item": None if words[1] == "-" else words[1], "kind": words[2],
                 "author": words[3], "via": words[4], "body": body.strip()})
            continue
        words = shlex.split(line)
        if words[0] == "person":
            if len(words) not in (3, 4) or (len(words) == 4 and words[3] != "me"):
                raise ValueError(where + 'person LOGIN "NAME" [me]')
            people.append({"login": words[1], "name": words[2], "me": len(words) == 4})
        elif words[0] == "graph":
            opts = dict(w.split("=", 1) for w in words[2:] if "=" in w)
            flags = [w for w in words[2:] if "=" not in w]
            if set(opts) != {"id", "owner", "ago"} or flags not in ([], ["archived"]) \
                    or not GRAPH_ID.match(opts["id"]):
                raise ValueError(where + "graph KEY id=ID owner=LOGIN ago=MIN [archived]")
            graphs.append({"key": words[1], "id": opts["id"], "owner": opts["owner"],
                           "ago": int(opts["ago"]), "archived": bool(flags), "revs": [], "subs": {},
                           "replay": 0})
        elif not graphs:
            raise ValueError(where + "a graph line first")
        elif words[0] == "replay":
            if graphs[-1]["revs"] or len(words) != 2:
                raise ValueError(where + "replay N right after the graph line")
            graphs[-1]["replay"] = int(words[1])
            graphs[-1]["revs"] = [{"commands": [], "entries": []} for _ in range(int(words[1]))]
        elif words[0] == ">":
            if graphs[-1]["replay"]:
                raise ValueError(where + "a replayed graph has no revisions of its own")
            graphs[-1]["revs"].append({"commands": [], "entries": []})
        elif words[0] == "fm":
            if not graphs[-1]["revs"] or len(words) < 3 or words[1] != graphs[-1]["key"]:
                raise ValueError(where + "fm KEY ... under a > revision of that graph")
            graphs[-1]["revs"][-1]["commands"].append(words)
        elif words[0] == "sub" and len(words) == 3:
            graphs[-1]["subs"][words[1]] = words[2]
        else:
            raise ValueError(where + "unexpected line: " + raw)
    mes = [p for p in people if p["me"]]
    if len(mes) != 1:
        raise ValueError("hub.txt: exactly one person is me")
    logins = {p["login"] for p in people}
    for g in graphs:
        if g["owner"] not in logins:
            raise ValueError("hub.txt: unknown owner " + g["owner"])
        for r in g["revs"]:
            for e in r["entries"]:
                if e["author"] not in logins:
                    raise ValueError("hub.txt: unknown author " + e["author"])
    return people, graphs


def _snapshots(g: dict, demo_frames: list[dict]) -> list[dict]:
    """The prepared snapshot after each revision of g."""
    from taskgraph import cli, hubprep, store

    if g["replay"]:
        locals_ = [f["graph"] for f in demo_frames[:g["replay"]]]
        if len(locals_) != g["replay"]:
            raise ValueError("hub.txt: the demo scenario has fewer than %d steps" % g["replay"])
    else:
        locals_ = []
        with tempfile.TemporaryDirectory() as tmp, empty_home(tmp):
            folder = Path(tmp) / ".tasks" / g["key"]
            folder.mkdir(parents=True)
            for rev in g["revs"]:
                for words in rev["commands"]:
                    err = io.StringIO()
                    if cli.main(words[1:], cwd=Path(tmp), out=io.StringIO(), err=err) != 0:
                        raise RuntimeError("hub.txt: %s failed: %s" % (" ".join(words), err.getvalue()))
                locals_.append(store.load(folder))
    snaps = []
    for local in locals_:
        snap = hubprep.prepare(local, CONTEXT)
        for item in snap["items"]:
            if item["id"] in g["subs"]:
                item["sub"] = g["subs"][item["id"]]
        snaps.append(snap)
    return snaps


def _wait(item: dict | None) -> str:
    """The question of an item: absent, null and empty are the same text (protocol)."""
    return (item or {}).get("wait") or ""


def _state(item: dict) -> dict:
    return {"status": item["status"], "stage": item.get("stage", -1)}


def build_data(demo_frames: list[dict], text: str | None = None) -> dict:
    """The data tools/demo_hub.js serves. Times are minutes before the demo opens."""
    people, graphs = parse(DATA.read_text(encoding="utf-8") if text is None else text)
    users = {p["login"]: {"id": "u_" + p["login"], "login": p["login"], "name": p["name"]} for p in people}
    out = []
    for g in graphs:
        snaps = _snapshots(g, demo_frames)
        n = len(snaps)
        if not n:
            raise ValueError("hub.txt: %s has no revision" % g["key"])
        revs, entries, history, wait_since = [], [], {}, {}
        prev: dict = {}
        for i, (snap, rev) in enumerate(zip(snaps, g["revs"])):
            ago = g["ago"] + (n - 1 - i) * REV_GAP
            number = i + 1
            items = {it["id"]: it for it in snap["items"]}
            if i:  # the first snapshot (POST /graphs) writes no history
                for iid in list(items) + [k for k in prev if k not in items]:
                    before = _state(prev[iid]) if iid in prev else None
                    after = _state(items[iid]) if iid in items else None
                    if before != after:
                        history.setdefault(iid, []).insert(0, {
                            "rev": number, "ago": ago, "from": before, "to": after,
                            "by": g["owner"], "move_seq": None})
            for iid, it in items.items():
                if it["status"] != "wait-me":
                    wait_since.pop(iid, None)
                elif iid not in wait_since or _wait(prev.get(iid)) != _wait(it) \
                        or prev.get(iid, {}).get("status") != "wait-me":
                    wait_since[iid] = len(entries)
            revs.append({"rev": number, "ago": ago})
            for j, e in enumerate(rev["entries"]):
                if e["item"] is not None and e["item"] not in items:
                    raise ValueError("hub.txt: %s has no item %s" % (g["key"], e["item"]))
                entries.append(dict(e, seq=len(entries) + 1, ago=max(ago - ENTRY_GAP * (j + 1), 0)))
            prev = items
        out.append({"id": g["id"], "owner": g["owner"], "archived": g["archived"],
                    "created_ago": revs[0]["ago"], "rev": n, "updated_ago": revs[-1]["ago"],
                    "snapshot": snaps[-1], "wait_since": wait_since, "entries": entries,
                    "history": history})
    ids = {g["id"] for g in out}
    for g in out:
        for it in g["snapshot"]["items"]:
            if it.get("sub") is not None and it["sub"] not in ids:
                raise ValueError("hub.txt: %s links to an unknown graph %s" % (g["id"], it["sub"]))
    me = next(p["login"] for p in people if p["me"])
    return {"me": me, "users": users, "graphs": out}


def _page(html: str, up: str) -> str:
    """A hub page for the demo: its paths relative to where it lies, the demo's scripts first."""
    html = html.replace('href="/', 'href="' + up).replace('src="/', 'src="' + up)
    scripts = '<script src="%shub-data.js"></script>\n<script src="%sdemo_hub.js"></script>\n' % (up, up)
    first = html.index("<script ")
    return html[:first] + scripts + html[first:]


def build(out: Path, demo_frames: list[dict]) -> dict:
    """Write the hub demo into out (normally _site/hub); return its data."""
    data = build_data(demo_frames)
    out.mkdir(parents=True, exist_ok=True)
    for f in STATIC.iterdir():
        if f.suffix in (".css", ".js", ".svg"):
            shutil.copy(f, out / f.name)
    shutil.copy(STUB, out / "demo_hub.js")
    payload = json.dumps(data, ensure_ascii=False, separators=(",", ":")).replace("</", "<\\/")
    with open(out / "hub-data.js", "w", encoding="utf-8", newline="\n") as f:
        f.write("// Sample data of the hub demo, built by tools/demo_hub.py from examples/hub-demo/hub.txt.\n")
        f.write("window.FM_HUB_DEMO = " + payload + ";\n")
    with open(out / "index.html", "w", encoding="utf-8", newline="\n") as f:
        f.write(_page((STATIC / "index.html").read_text(encoding="utf-8"), ""))
    graph = (STATIC / "graph.html").read_text(encoding="utf-8")
    for g in data["graphs"]:
        folder = out / "g" / g["id"]
        folder.mkdir(parents=True, exist_ok=True)
        with open(folder / "index.html", "w", encoding="utf-8", newline="\n") as f:
            f.write(_page(graph, "../../"))
    return data
