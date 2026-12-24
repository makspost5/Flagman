"""The hub protocol fixtures (docs/hub/fixtures) agree with docs/hub/protocol.md.

This module holds a small reference of the protocol rules: the snapshot allow-list check
the hub runs, the preparation fm runs before sending, the entry rules and wait_since. The
fixtures are checked against it, so they cannot drift from the rules in the document. The
hub (Go) and fm (Python) implement the same rules and run the same fixtures.
"""
from __future__ import annotations

import copy
import io
import ipaddress
import json
import re
import shlex
import tempfile
import unittest
from pathlib import Path

from tests import helpers
from taskgraph import cli, model

FIXTURES = Path(__file__).resolve().parent.parent / "docs" / "hub" / "fixtures"
DOC = FIXTURES.parent / "protocol.md"


def load(name: str):
    with open(FIXTURES / name, encoding="utf-8") as fh:
        return json.load(fh)


FIELDS = load("snapshot-fields.json")
# control characters (tab and line feed allowed) and bidirectional overrides and isolates
CONTROL = re.compile("[\x00-\x08\x0b-\x1f\x7f-\x9f‪-‮⁦-⁩]")
# what does not count as text in an entry body: white space and zero-width characters
BLANK = re.compile(r"^[\s​-‍⁠﻿]*$")
# an absolute http(s) URL with a host and no user name or password
# re.ASCII: no Unicode case folding (U+017F matches s under re.I otherwise), ASCII \s
URL_FORM = re.compile(r"""(?i:https?)://
    (?:[A-Za-z0-9][A-Za-z0-9.-]*|\[(?P<ip6>[0-9A-Fa-f:.]+)\])   # ASCII host name or [IPv6]
    (?::[0-9]{1,5})?                                            # numeric port
    (?:[/?#](?:[^\s%]|%[0-9A-Fa-f]{2})*)?                       # path, query, fragment
    """, re.X | re.A)


def is_url(value: str) -> bool:
    """The URL grammar of fixtures/README.md."""
    m = URL_FORM.fullmatch(value)
    if not m or CONTROL.search(value):
        return False
    if m.group("ip6") is not None:
        try:
            ipaddress.IPv6Address(m.group("ip6"))
        except ValueError:
            return False
        # Python before 3.9.5 accepts IPv4 octets with leading zeros; Go does not
        tail = m.group("ip6").rsplit(":", 1)[-1]
        if "." in tail and any(len(o) > 1 and o[0] == "0" for o in tail.split(".")):
            return False
    return True
# an unpaired surrogate: fm check lets it through, but it cannot be encoded as UTF-8
SURROGATE = re.compile("[\ud800-\udfff]")
SNAPSHOT_BYTES = 1048576
GRAPH_ID = re.compile(r"[a-z0-9]{1,64}")
HOST_MIN = 4  # shorter host names are not replaced: they match ordinary words
ENTRY_KINDS = ("decision", "question", "answer", "handoff", "blocker", "comment", "move")
CHANNEL_KINDS = {"agent": {"decision", "question", "answer", "handoff", "blocker"},
                 "web": {"answer", "comment", "move"}}
STATUSES = ("todo", "doing", "wait-me", "review", "done")
MOVE_FIELDS = ("status", "stage", "base_rev")  # only in a move
ENTRY_BODY_BYTES = 4096


def resolve(node: dict) -> dict:
    ref = node.get("$ref")
    return FIELDS["definitions"][ref] if ref else node


def is_int(v) -> bool:
    """A JSON integer that fits in 64 bits (fixtures/README.md, int)."""
    return isinstance(v, int) and not isinstance(v, bool) and -2 ** 63 <= v < 2 ** 63


TYPES = {"object": lambda v: isinstance(v, dict), "list": lambda v: isinstance(v, list),
         "string": lambda v: isinstance(v, str), "int": is_int}


# --- the hub: validate a snapshot against snapshot-fields.json --------------------------

def snapshot_problems(snap, prefix: str = "snapshot") -> list[tuple]:
    """Every problem as (code, field, details), in document order."""
    problems: list[tuple] = []
    if not isinstance(snap, dict):
        return [("invalid", prefix, None)]
    stages = snap.get("stages") if isinstance(snap.get("stages"), list) else []
    ids = {key: {r.get("id") for r in snap.get(key) or [] if isinstance(r, dict)}
           for key in ("items", "groups", "sessions") if isinstance(snap.get(key), list)}

    def check(node: dict, value, path: str) -> None:
        node = resolve(node)
        if not TYPES[node["type"]](value):
            problems.append(("invalid", path, None))
            return
        kind = node["type"]
        if kind == "object":
            for key in value:
                if key not in node["fields"]:
                    problems.append(("unknown_field", "%s.%s" % (path, key), None))
            for key in node.get("required", []):
                if value.get(key) is None:
                    problems.append(("invalid", "%s.%s" % (path, key), None))
            for key, sub in node["fields"].items():
                if value.get(key) is not None:
                    check(sub, value[key], "%s.%s" % (path, key))
        elif kind == "list":
            if len(value) > node.get("max", len(value)):
                problems.append(("too_many", path, {"max": node["max"]}))
            elif len(value) < node.get("min", 0):
                problems.append(("invalid", path, None))
            seen = set()
            for n, v in enumerate(value):
                check(node["of"], v, "%s[%d]" % (path, n))
                key = node.get("unique_key")
                mark = v.get(key) if key and isinstance(v, dict) else v if node.get("unique") else None
                if mark is not None and isinstance(mark, (str, int)):
                    if mark in seen:
                        problems.append(("invalid", "%s[%d]%s" % (path, n, "." + key if key else ""),
                                         None))
                    seen.add(mark)
        elif kind == "string":
            if CONTROL.search(value):
                problems.append(("invalid", path, None))
            elif "enum" in node and value not in node["enum"]:
                problems.append(("invalid", path, None))
            elif len(value) > node.get("max", len(value)):
                problems.append(("too_long", path, {"max": node["max"]}))
            elif len(value) < node.get("min", 0):
                problems.append(("invalid", path, None))
            elif node.get("url") and not is_url(value):
                problems.append(("invalid", path, None))
            elif node.get("format") == "graph-id" and not GRAPH_ID.fullmatch(value):
                problems.append(("invalid", path, None))
            elif node.get("ref") and value not in ids.get(node["ref"], set()):
                problems.append(("invalid", path, None))
        else:  # int
            low, high = node.get("min"), node.get("max")
            if node.get("stage"):
                low = -1 if node["stage"] == "item" else 0
                high = len(stages) - 1
            if ("enum" in node and value not in node["enum"]) \
                    or (low is not None and value < low) or (high is not None and value > high):
                problems.append(("invalid", path, None))

    check(FIELDS["snapshot"], snap, prefix)
    return problems


def request_problems(endpoint: str, body) -> list[tuple]:
    if not isinstance(body, dict):
        return [("bad_json", None, None)]
    allowed = {"PUT snapshot": ("base_rev", "snapshot"), "POST graphs": ("snapshot",)}[endpoint]
    problems = [("unknown_field", k, None) for k in body if k not in allowed]
    if "base_rev" in allowed and not (is_int(body.get("base_rev")) and body["base_rev"] >= 0):
        problems.append(("invalid", "base_rev", None))
    if body.get("snapshot") is None:
        problems.append(("invalid", "snapshot", None))
    else:
        problems += snapshot_problems(body["snapshot"])
    return problems


# --- fm: prepare a local graph for sending ------------------------------------------------

class PrepareError(Exception):
    def __init__(self, code: str, field: str):
        super().__init__("%s at %s" % (code, field))
        self.code, self.field = code, field


def _home_pattern(home: str, windows: bool):
    parts = re.split(r"[\\/]", home.rstrip("\\/")) if windows else home.rstrip("/").split("/")
    sep = r"[\\/]" if windows else "/"
    return re.compile(sep.join(re.escape(p) for p in parts) + r"(?![A-Za-z0-9_.-])", re.I)


def encode(body: dict) -> bytes:
    """The bytes fm sends: compact JSON in UTF-8, non-ASCII characters as they are."""
    return json.dumps(body, ensure_ascii=False, separators=(",", ":")).encode("utf-8")


def prepare(local: dict, context: dict, base_rev: int | None = None) -> dict:
    """The snapshot fm sends for a local graph, per protocol.md "What the client must do".
    base_rev None measures the body of POST /graphs; a number, the body of a PUT."""
    windows = context.get("os") == "windows"
    home = _home_pattern(context["home"], windows) if context.get("home") else None
    # the fully qualified name first, so that its domain goes with it
    hosts = sorted((h for h in context.get("hosts", []) if len(h) >= HOST_MIN), key=len, reverse=True)
    # whole words: letters, digits, _ and - around the name make a longer word; a dot does
    # not, so pc.lan becomes <host>.lan
    host_re = [re.compile(r"(?<![A-Za-z0-9_-])%s(?![A-Za-z0-9_-])" % re.escape(h), re.I | re.A)
               for h in hosts]

    def text(value: str) -> str:
        if home:
            value = home.sub("~", value)
        for pattern in host_re:
            value = pattern.sub("<host>", value)
        value = value.replace("\r\n", "\n").replace("\r", "\n")
        return SURROGATE.sub("\ufffd", CONTROL.sub("", value))

    def walk(node: dict, value, path: str):
        """The prepared value, or None when the value must be dropped."""
        node = resolve(node)
        if not TYPES[node["type"]](value):
            return None
        kind = node["type"]
        if kind == "object":
            out = {}
            for key, sub in node["fields"].items():
                if key not in value:
                    continue
                if value[key] is None:
                    out[key] = None
                    continue
                got = walk(sub, value[key], "%s.%s" % (path, key) if path else key)
                if got is not None:
                    out[key] = got
            if any(out.get(k) is None for k in node.get("required", [])):
                return None
            return out
        if kind == "list":
            out, seen = [], set()
            for n, v in enumerate(value):
                got = walk(node["of"], v, "%s[%d]" % (path, n))
                if got is None:
                    continue
                # fm check does not catch duplicate group or session ids; the hub does
                key = node.get("unique_key")
                mark = got.get(key) if key else got if node.get("unique") else None
                if mark is not None:
                    if mark in seen:
                        raise PrepareError("invalid", "%s[%d]%s" % (path, n, "." + key if key else ""))
                    seen.add(mark)
                out.append(got)
            if len(out) > node.get("max", len(out)):
                raise PrepareError("too_many", path)
            return out
        if kind == "string":
            if node.get("cut"):
                value = text(value)
                if len(value) > node["max"]:
                    value = value[:node["max"] - 1] + "…"
                return value
            if node.get("url"):
                ok = len(value) <= node["max"] and is_url(value) and not SURROGATE.search(value)
                return value if ok else None
            if "enum" in node and value not in node["enum"]:
                return None
            # ids and stage names are never changed: refuse instead
            if CONTROL.search(value) or SURROGATE.search(value) or "\r" in value:
                raise PrepareError("invalid", path)
            if len(value) > node.get("max", len(value)):
                raise PrepareError("too_long", path)
            if node.get("format") == "graph-id" and not GRAPH_ID.fullmatch(value):
                raise PrepareError("invalid", path)
            return value
        low, high = node.get("min"), node.get("max")
        if ("enum" in node and value not in node["enum"]) \
                or (low is not None and value < low) or (high is not None and value > high):
            return None
        return value

    out = walk(FIELDS["snapshot"], local, "")
    if out is None:
        raise PrepareError("invalid", "")
    body = {"snapshot": out} if base_rev is None else {"base_rev": base_rev, "snapshot": out}
    if len(encode(body)) > SNAPSHOT_BYTES:
        raise PrepareError("too_large", "")
    return out


# --- entries --------------------------------------------------------------------------

def entry_problems(case: dict, state: dict) -> list[tuple]:
    """Problems of a POST entries request in the given graph state, as (status, code, field)."""
    body, channel = case["request"], case["channel"]
    if not isinstance(body, dict):
        return [(400, "bad_json", None)]
    # in the order of checks of protocol.md: permission that does not depend on the body,
    # the body, then permission that does
    problems = []
    if channel == "agent" and not case["owner"]:
        problems.append((403, "forbidden", None))
    kind = body.get("kind")
    move = kind == "move"
    problems += [(400, "unknown_field", k) for k in body
                 if k not in ("kind", "body", "item", "reply_to") + (MOVE_FIELDS if move else ())]
    if kind not in ENTRY_KINDS:
        problems.append((400, "invalid", "kind"))
    text = body.get("body")
    if move and text is None:
        if body.get("status") == "wait-me":  # the question
            problems.append((400, "invalid", "body"))
    elif not isinstance(text, str) or BLANK.match(text) or CONTROL.search(text):
        problems.append((400, "invalid", "body"))
    elif len(text.encode("utf-8")) > ENTRY_BODY_BYTES:
        problems.append((400, "too_long", "body"))
    if move:
        problems += move_problems(body, state)
    items = {it["id"] for it in state["snapshot"]["items"]}
    if body.get("item") is not None and body["item"] not in items and not move:
        problems.append((400, "invalid", "item"))
    open_seqs = {e["seq"] for e in state["entries"] if not e["hidden"] and e["kind"] != "hide"}
    reply = body.get("reply_to")
    if reply is not None and not (is_int(reply) and reply in open_seqs):
        problems.append((400, "invalid", "reply_to"))
    if kind in ENTRY_KINDS and kind not in CHANNEL_KINDS[channel]:
        problems.append((403, "forbidden", None))
    return problems


def move_problems(body: dict, state: dict) -> list[tuple]:
    """Problems of the fields of a move (protocol "Moves from the web"): first those of the
    body alone, then base_rev against the graph's rev, then the item, its stage and whether
    anything changes against the current snapshot."""
    problems = []
    item, status, stage, base = (body.get(k) for k in ("item", "status", "stage", "base_rev"))
    if not isinstance(item, str):
        problems.append((400, "invalid", "item"))
    if status is not None and status not in STATUSES:
        problems.append((400, "invalid", "status"))
    if stage is not None and not is_int(stage):
        problems.append((400, "invalid", "stage"))
    if status is None and stage is None:
        problems.append((400, "invalid", "status"))
    if not is_int(base) or base < 0:
        problems.append((400, "invalid", "base_rev"))
    if problems:
        return problems
    if base != state["rev"]:
        return [(409, "rev_conflict", None)]
    stages = state["snapshot"]["stages"]
    cur = next((it for it in state["snapshot"]["items"] if it["id"] == item), None)
    if cur is None:
        return [(400, "invalid", "item")]
    if stage is not None and not -1 <= stage < len(stages):
        return [(400, "invalid", "stage")]
    to = (status if status is not None else cur["status"], stage if stage is not None else cur["stage"])
    if to == (cur["status"], cur["stage"]):
        return [(400, "invalid", "status")]
    return []


def stored_move(body: dict, state: dict) -> dict:
    """The move the hub stores for a valid move request."""
    cur = next(it for it in state["snapshot"]["items"] if it["id"] == body["item"])
    frm = {"status": cur["status"], "stage": cur["stage"]}
    to = {"status": body["status"] if body.get("status") is not None else cur["status"],
          "stage": body["stage"] if body.get("stage") is not None else cur["stage"]}
    return {"from": frm, "to": to, "rev": state["rev"]}


# --- answers and wait-me ------------------------------------------------------------------

class WaitTracker:
    """wait_since as protocol.md "Answers and wait-me" defines it."""

    def __init__(self):
        self.last_seq = 0
        self.waits: dict[str, tuple[str, int]] = {}  # item -> (wait text, since)
        self.entries: list[dict] = []

    def put(self, items: list[dict]) -> dict:
        waits = {}
        for it in items:
            if it["status"] != "wait-me":
                continue
            wait = it.get("wait") or ""  # absent, null and "" are the same question
            old = self.waits.get(it["id"])
            waits[it["id"]] = old if old is not None and old[0] == wait else (wait, self.last_seq)
        self.waits = waits
        return {k: v[1] for k, v in waits.items()}

    def add(self, entry: dict) -> None:
        self.last_seq += 1
        entry = dict(entry, seq=self.last_seq, hidden=False)
        if entry["kind"] == "hide":
            target = next(e for e in self.entries if e["seq"] == entry["reply_to"])
            target["hidden"] = True
        self.entries.append(entry)

    def answered(self) -> list[str]:
        return sorted(item for item, (_, since) in self.waits.items()
                      if any(e["kind"] == "answer" and e["item"] == item and e["via"] == "web"
                             and not e["hidden"] and e["seq"] > since for e in self.entries))


# --- tests ---------------------------------------------------------------------------------

def paths(value, prefix: str = "") -> set:
    """Field paths of a JSON value, lists written as []: items[].deps[].id."""
    out = set()
    if isinstance(value, dict):
        for k, v in value.items():
            p = "%s.%s" % (prefix, k) if prefix else k
            out |= {p} | paths(v, p)
    elif isinstance(value, list):
        for v in value:
            out |= paths(v, prefix + "[]")
    return out


def schema_paths(node: dict, prefix: str = "") -> set:
    node = resolve(node)
    out = set()
    if node["type"] == "object":
        for k, sub in node["fields"].items():
            p = "%s.%s" % (prefix, k) if prefix else k
            out |= {p} | schema_paths(sub, p)
    elif node["type"] == "list":
        out |= schema_paths(node["of"], prefix + "[]")
    return out


class FixtureFilesTests(unittest.TestCase):
    def test_every_fixture_is_listed_in_the_readme(self):
        readme = (FIXTURES / "README.md").read_text(encoding="utf-8")
        for path in FIXTURES.rglob("*.json"):
            name = path.relative_to(FIXTURES).as_posix()
            self.assertIn("`%s`" % name, readme, name)

    def test_fixtures_are_valid_utf8_json(self):
        for path in FIXTURES.rglob("*.json"):
            with open(path, encoding="utf-8") as fh:
                json.load(fh)

    def test_allow_list_has_no_local_paths(self):
        node = FIELDS["snapshot"]["fields"]
        self.assertNotIn("files", node["items"]["of"]["fields"])
        self.assertNotIn("dir", node["sessions"]["of"]["fields"])

    def test_allow_list_covers_what_fm_writes(self):
        helpers.no_settings(self)
        # Every field fm writes is in the allow-list, except the local paths: a new field in
        # the local format must be added to the protocol or left out on purpose here.
        with tempfile.TemporaryDirectory() as tmp:
            (Path(tmp) / ".tasks" / "K-1").mkdir(parents=True)
            for line in (
                    'init "Task" due=2026-12-20 link=Jira|https://jira.example.com/K-1',
                    "group G title=Group estimate=2d",
                    "group H title=Next after=G",
                    "session S name=one note=n",
                    'add A1 "First" group=G session=S summary=s detail=d file=a.py '
                    "link=PR|https://git.example.com/1",
                    "session S queue=A1",
                    'add A2 "Second" after=A1@code:part',
                    "dep A2 +A1 note=n",
                    "conflict A1 A2 same-file",
                    'ask A1 "Which one?"'):
                code = cli.main(["K-1"] + shlex.split(line), cwd=Path(tmp),
                                out=io.StringIO(), err=io.StringIO())
                self.assertEqual(code, 0, line)
            local = model.parse((Path(tmp) / ".tasks" / "K-1" / "taskgraph.js")
                                .read_text(encoding="utf-8"))
        self.assertEqual(paths(local) - schema_paths(FIELDS["snapshot"]),
                         {"items[].files", "sessions[].dir"})

    def test_doc_limits_match_the_fields(self):
        doc = DOC.read_text(encoding="utf-8")
        self.assertIn('"entry_body_bytes": %d' % ENTRY_BODY_BYTES, doc)
        self.assertIn('"snapshot_bytes": %d' % SNAPSHOT_BYTES, doc)
        for kind in ENTRY_KINDS:
            self.assertIn("`%s`" % kind, doc)
        # the table under "Format" lists exactly the fields of each object of the allow-list
        table = {}
        for line in doc.split("### Format", 1)[1].split("**Never sent:**", 1)[0].splitlines():
            cells = [c.strip() for c in line.strip().strip("|").split("|")]
            if len(cells) == 2 and "`" in cells[1]:
                names = {n for n in re.findall(r"`([a-z_]+)`", cells[1]) if n not in ("http", "https")}
                table[cells[0].strip("`")] = names
        objects = {}

        def walk(node, label):
            if "$ref" in node:
                label = node["$ref"] + "s[]"
            node = resolve(node)
            if node["type"] == "object":
                objects[label] = set(node["fields"])
                for k, sub in node["fields"].items():
                    walk(sub, k if label == "top level" else "%s.%s" % (label, k))
            elif node["type"] == "list":
                walk(node["of"], label + "[]")

        walk(FIELDS["snapshot"], "top level")
        self.assertEqual(table, objects)


class SnapshotTests(unittest.TestCase):
    def test_prepare_gives_the_sent_snapshot(self):
        files = sorted((FIXTURES / "snapshot").glob("prepare-*.json"))
        self.assertEqual(len(files), 2)
        for path in files:
            case = load("snapshot/" + path.name)
            with self.subTest(path.name):
                self.assertEqual(model.validate(case["local"]), [], "local graph passes fm check")
                self.assertEqual(prepare(case["local"], case["context"]), case["sent"])
                self.assertEqual(snapshot_problems(case["sent"]), [], "the hub accepts it")
                self.assertEqual(model.validate(case["sent"]), [], "sent graph passes fm check")

    def test_prepare_refuses(self):
        cases = load("snapshot/refused.json")
        self.assertGreater(len(cases), 5)
        for case in cases:
            with self.subTest(case["name"]):
                self.assertEqual(model.validate(case["local"]), [])
                with self.assertRaises(PrepareError) as cm:
                    prepare(case["local"], case["context"])
                self.assertEqual((cm.exception.code, cm.exception.field),
                                 (case["error"]["code"], case["error"]["field"]))

    def test_valid_snapshots(self):
        cases = load("snapshot/valid.json")
        self.assertGreater(len(cases), 5)
        for case in cases:
            with self.subTest(case["name"]):
                self.assertEqual(request_problems(case["endpoint"], case["request"]), [])
                # in a snapshot `sub` is the hub graph id (a string), not the local object
                snap = copy.deepcopy(case["request"]["snapshot"])
                for it in snap.get("items") or []:
                    it.pop("sub", None)
                self.assertEqual(model.validate(snap), [])

    def test_invalid_requests(self):
        cases = load("snapshot/invalid.json")
        self.assertGreater(len(cases), 40)
        for case in cases:
            with self.subTest(case["name"]):
                self.assertEqual(case["status"], 400)
                got = request_problems(case["endpoint"], case["request"])
                self.assertEqual(len(got), 1, got)
                code, field, details = got[0]
                self.assertEqual((code, field), (case["error"]["code"], case["error"]["field"]))
                self.assertEqual(details, case["error"].get("details"))

    def test_prepare_refuses_a_snapshot_over_the_size_limit(self):
        items = [{"id": "A%d" % n, "stage": -1, "status": "todo", "summary": "s" * 4000}
                 for n in range(300)]
        local = {"version": 1, "lang": "en", "stages": ["a", "b"], "items": items}
        self.assertEqual(model.validate(local), [])
        with self.assertRaises(PrepareError) as cm:
            prepare(local, {})
        self.assertEqual(cm.exception.code, "too_large")
        local["items"] = items[:200]
        prepare(local, {})


class EntryTests(unittest.TestCase):
    def setUp(self):
        self.cases = load("entries/cases.json")
        self.state = self.cases["state"]

    def test_state_is_consistent(self):
        self.assertEqual(snapshot_problems(self.state["snapshot"]), [])
        for n, e in enumerate(self.state["entries"], 1):
            self.assertEqual(e["seq"], n)
            self.assertEqual(set(e), set(self.cases["entry_fields"]))

    def test_valid(self):
        self.assertGreater(len(self.cases["valid"]), 5)
        for case in self.cases["valid"]:
            with self.subTest(case["name"]):
                self.assertEqual(entry_problems(case, self.state), [])
                stored = case["stored"]
                self.assertEqual(set(stored), set(self.cases["entry_fields"]))
                self.assertEqual(stored["via"], case["channel"])
                for key in ("kind", "body", "item", "reply_to"):
                    self.assertEqual(stored[key], case["request"].get(key))
                want = stored_move(case["request"], self.state) \
                    if case["request"]["kind"] == "move" else None
                self.assertEqual(stored["move"], want)

    def test_invalid(self):
        self.assertGreater(len(self.cases["invalid"]), 15)
        for case in self.cases["invalid"]:
            with self.subTest(case["name"]):
                got = entry_problems(case, self.state)
                # a case has one problem, or says how many; the first one answers
                self.assertEqual(len(got), case.get("problems", 1), got)
                self.assertEqual(got[0], (case["status"], case["error"]["code"],
                                          case["error"]["field"]))


class WaitSinceTests(unittest.TestCase):
    def test_scenario(self):
        fixture = load("wait-since.json")
        tracker = WaitTracker()
        self.assertGreater(len(fixture["steps"]), 10)
        for n, step in enumerate(fixture["steps"], 1):
            with self.subTest(step=n, note=step.get("note")):
                if "put" in step:
                    snap = dict(fixture["base"], items=step["put"])
                    self.assertEqual(snapshot_problems(snap), [])
                    self.assertEqual(tracker.put(step["put"]), step["wait_since"])
                else:
                    tracker.add(step["entry"])
                    self.assertEqual(tracker.last_seq, step["seq"])
                self.assertEqual(tracker.answered(), step["answered"])


class ResponseTests(unittest.TestCase):
    def test_examples_follow_the_rules(self):
        responses = load("responses.json")
        fields = load("entries/cases.json")["entry_fields"]
        for name, r in responses.items():
            with self.subTest(name):
                body = r.get("body")
                if r["status"] >= 400:
                    self.assertEqual(set(body), {"error"})
                    self.assertEqual(set(body["error"]), {"code", "message", "field", "details"})
                if name.startswith("GET /api/v1/graphs/{id}/entries"):
                    for e in body["entries"]:
                        self.assertEqual(set(e), set(fields))
                if "snapshot" in (body or {}) and name.startswith("GET"):
                    self.assertEqual(snapshot_problems(body["snapshot"]), [])
        archive = responses["PUT /api/v1/graphs/{id}/archive"]
        self.assertEqual(archive["status"], 204)
        self.assertIsNone(archive["body"])
        token = responses["POST /api/v1/token (device_code)"]["body"]
        self.assertTrue(token["access_token"].startswith("fmh_at_"))
        self.assertTrue(token["refresh_token"].startswith("fmh_rt_"))


if __name__ == "__main__":
    unittest.main()
