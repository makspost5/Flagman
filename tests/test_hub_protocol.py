"""The hub protocol fixtures (docs/hub/fixtures) agree with docs/hub/protocol.md.

This module holds a small reference of the protocol rules: the snapshot allow-list check
the hub runs, the preparation fm runs before sending, the entry rules and wait_since. The
fixtures are checked against it, so they cannot drift from the rules in the document. The
hub (Go) and fm (Python) implement the same rules and run the same fixtures.
"""
from __future__ import annotations

import json
import re
import unittest
from pathlib import Path

from tests import helpers  # noqa: F401  (puts plugin/scripts on sys.path)
from taskgraph import model

FIXTURES = Path(__file__).resolve().parent.parent / "docs" / "hub" / "fixtures"
DOC = FIXTURES.parent / "protocol.md"


def load(name: str):
    with open(FIXTURES / name, encoding="utf-8") as fh:
        return json.load(fh)


FIELDS = load("snapshot-fields.json")
CONTROL = re.compile("[\x00-\x08\x0b-\x1f\x7f-\x9f]")
URL = re.compile(r"^https?://[^\s/?#]+\S*$", re.I)
ENTRY_KINDS = ("decision", "question", "answer", "handoff", "blocker", "comment")
CHANNEL_KINDS = {"agent": {"decision", "question", "answer", "handoff", "blocker"},
                 "web": {"answer", "comment"}}
ENTRY_BODY_BYTES = 4096


def resolve(node: dict) -> dict:
    ref = node.get("$ref")
    return FIELDS["definitions"][ref] if ref else node


def is_int(v) -> bool:
    return isinstance(v, int) and not isinstance(v, bool)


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
            elif node.get("url") and not URL.match(value):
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


def prepare(local: dict, context: dict) -> dict:
    """The snapshot fm sends for a local graph, per protocol.md "What the client must do"."""
    windows = context.get("os") == "windows"
    home = _home_pattern(context["home"], windows) if context.get("home") else None
    host = context.get("host")
    host_re = re.compile(r"(?<![A-Za-z0-9-])%s(?![A-Za-z0-9-])" % re.escape(host), re.I) \
        if host else None

    def text(value: str) -> str:
        if home:
            value = home.sub("~", value)
        if host_re:
            value = host_re.sub("<host>", value)
        value = value.replace("\r\n", "\n").replace("\r", "\n")
        return CONTROL.sub("", value)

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
            out = []
            for n, v in enumerate(value):
                got = walk(node["of"], v, "%s[%d]" % (path, n))
                if got is not None:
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
                ok = len(value) <= node["max"] and URL.match(value) and not CONTROL.search(value)
                return value if ok else None
            if "enum" in node and value not in node["enum"]:
                return None
            if len(value) > node.get("max", len(value)):
                raise PrepareError("too_long", path)
            return value
        low, high = node.get("min"), node.get("max")
        if ("enum" in node and value not in node["enum"]) \
                or (low is not None and value < low) or (high is not None and value > high):
            return None
        return value

    out = walk(FIELDS["snapshot"], local, "")
    if out is None:
        raise PrepareError("invalid", "")
    return out


# --- entries --------------------------------------------------------------------------

def entry_problems(case: dict, state: dict) -> list[tuple]:
    """Problems of a POST entries request in the given graph state, as (status, code, field)."""
    body, channel = case["request"], case["channel"]
    if not isinstance(body, dict):
        return [(400, "bad_json", None)]
    problems = [(400, "unknown_field", k) for k in body
                if k not in ("kind", "body", "item", "reply_to")]
    kind = body.get("kind")
    if kind not in ENTRY_KINDS:
        problems.append((400, "invalid", "kind"))
    elif kind not in CHANNEL_KINDS[channel] or (channel == "agent" and not case["owner"]):
        problems.append((403, "forbidden", None))
    text = body.get("body")
    if not isinstance(text, str) or not text.strip() or CONTROL.search(text):
        problems.append((400, "invalid", "body"))
    elif len(text.encode("utf-8")) > ENTRY_BODY_BYTES:
        problems.append((400, "too_long", "body"))
    items = {it["id"] for it in state["snapshot"]["items"]}
    if body.get("item") is not None and body["item"] not in items:
        problems.append((400, "invalid", "item"))
    open_seqs = {e["seq"] for e in state["entries"] if not e["hidden"] and e["kind"] != "hide"}
    reply = body.get("reply_to")
    if reply is not None and not (is_int(reply) and reply in open_seqs):
        problems.append((400, "invalid", "reply_to"))
    return problems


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
            old = self.waits.get(it["id"])
            same = old is not None and old[0] == it.get("wait", "")
            waits[it["id"]] = old if same else (it.get("wait", ""), self.last_seq)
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

    def test_allow_list_covers_the_v1_format(self):
        # A field of the local format that is not in the allow-list must be a deliberate
        # omission: the local paths.
        local = model.new_graph("K", "T")
        self.assertLessEqual(set(local), set(FIELDS["snapshot"]["fields"]))
        self.assertLessEqual(set(local["task"]), set(FIELDS["snapshot"]["fields"]["task"]["fields"]))

    def test_doc_limits_match_the_fields(self):
        doc = DOC.read_text(encoding="utf-8")
        self.assertIn('"entry_body_bytes": %d' % ENTRY_BODY_BYTES, doc)
        for kind in ENTRY_KINDS:
            self.assertIn("`%s`" % kind, doc)


class SnapshotTests(unittest.TestCase):
    def test_prepare_gives_the_sent_snapshot(self):
        for path in sorted((FIXTURES / "snapshot").glob("prepare-*.json")):
            case = load("snapshot/" + path.name)
            with self.subTest(path.name):
                self.assertEqual(model.validate(case["local"]), [], "local graph passes fm check")
                self.assertEqual(prepare(case["local"], case["context"]), case["sent"])
                self.assertEqual(snapshot_problems(case["sent"]), [], "the hub accepts it")
                self.assertEqual(model.validate(case["sent"]), [], "sent graph passes fm check")

    def test_prepare_refuses(self):
        for case in load("snapshot/refused.json"):
            with self.subTest(case["name"]):
                self.assertEqual(model.validate(case["local"]), [])
                with self.assertRaises(PrepareError) as cm:
                    prepare(case["local"], case["context"])
                self.assertEqual((cm.exception.code, cm.exception.field),
                                 (case["error"]["code"], case["error"]["field"]))

    def test_valid_snapshots(self):
        for case in load("snapshot/valid.json"):
            with self.subTest(case["name"]):
                self.assertEqual(request_problems(case["endpoint"], case["request"]), [])
                self.assertEqual(model.validate(case["request"]["snapshot"]), [])

    def test_invalid_requests(self):
        for case in load("snapshot/invalid.json"):
            with self.subTest(case["name"]):
                self.assertEqual(case["status"], 400)
                got = request_problems(case["endpoint"], case["request"])
                self.assertEqual(len(got), 1, got)
                code, field, details = got[0]
                self.assertEqual((code, field), (case["error"]["code"], case["error"]["field"]))
                self.assertEqual(details, case["error"].get("details"))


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
        for case in self.cases["valid"]:
            with self.subTest(case["name"]):
                self.assertEqual(entry_problems(case, self.state), [])
                stored = case["stored"]
                self.assertEqual(set(stored), set(self.cases["entry_fields"]))
                self.assertEqual(stored["via"], case["channel"])
                for key in ("kind", "body", "item", "reply_to"):
                    self.assertEqual(stored[key], case["request"].get(key))

    def test_invalid(self):
        for case in self.cases["invalid"]:
            with self.subTest(case["name"]):
                got = entry_problems(case, self.state)
                self.assertEqual(len(got), 1, got)
                self.assertEqual(got[0], (case["status"], case["error"]["code"],
                                          case["error"]["field"]))


class WaitSinceTests(unittest.TestCase):
    def test_scenario(self):
        fixture = load("wait-since.json")
        tracker = WaitTracker()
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
        token = responses["POST /api/v1/token (device_code)"]["body"]
        self.assertTrue(token["access_token"].startswith("fmh_at_"))
        self.assertTrue(token["refresh_token"].startswith("fmh_rt_"))


if __name__ == "__main__":
    unittest.main()
