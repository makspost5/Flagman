"""fm: the `sub` item field, `fm TASK sub ID TARGET|-`, and the refusal to set a linked
item's status by hand."""
from __future__ import annotations

import io
import tempfile
import unittest
from pathlib import Path

from tests import helpers
from tests.helpers import make_graph
from taskgraph import cli, model, store, subgraphs


def run(argv, cwd=None):
    out, err = io.StringIO(), io.StringIO()
    code = cli.main(argv, cwd=cwd, out=out, err=err)
    return code, out.getvalue(), err.getvalue()


def write_graph(tmp: Path, name: str, graph: dict | None = None) -> Path:
    graph = graph or make_graph()
    graph["task"]["key"] = name
    folder = tmp / ".tasks" / name
    folder.mkdir(parents=True, exist_ok=True)
    (folder / "taskgraph.js").write_text(model.dump(graph), encoding="utf-8", newline="\n")
    return folder


class ValidateSubTests(unittest.TestCase):
    def check(self, sub):
        g = make_graph()
        g["items"][0]["sub"] = sub
        return model.validate(g)

    def test_valid(self):
        for sub in ({"task": "SIB"}, {"hub": "abc123"}, {"task": "SIB", "hub": "a1"},
                    {"hub": "a1", "stage_before": 2}):
            self.assertEqual(self.check(sub), [], sub)

    def test_invalid(self):
        for sub in ({}, "x", {"stage_before": 1}, {"task": "a/b"}, {"task": "a\\b"},
                    {"task": ".."}, {"task": "C:foo"}, {"task": "a:b"}, {"task": "x..y"}, {"task": ""}, {"hub": "ABC"},
                    {"hub": "a" * 65}, {"hub": 5}, {"task": "S", "stage_before": "1"},
                    {"task": "S", "stage_before": True}):
            problems = self.check(sub)
            self.assertTrue(problems and "sub" in problems[0], (sub, problems))


class ParseTargetTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.tmp = Path(self._tmp.name)
        self.me = write_graph(self.tmp, "T")
        write_graph(self.tmp, "SIB")

    def test_sibling(self):
        self.assertEqual(subgraphs.sibling(self.me, "SIB"), self.me.parent / "SIB")
        self.assertIsNone(subgraphs.sibling(self.me, "NOPE"))
        self.assertIsNone(subgraphs.sibling(self.me, "../T"))
        for bad in ("C:foo", "a:b"):
            self.assertIsNone(subgraphs.sibling(self.me, bad))
        (self.me.parent / "EMPTY").mkdir()
        self.assertIsNone(subgraphs.sibling(self.me, "EMPTY"))

    def test_targets(self):
        self.assertEqual(subgraphs.parse_target("SIB", self.me), {"task": "SIB"})
        self.assertEqual(subgraphs.parse_target("https://h.example/g/abc123", self.me),
                         {"hub": "abc123"})
        self.assertEqual(subgraphs.parse_target("http://h.example:8080/x/g/abc123", self.me),
                         {"hub": "abc123"})
        self.assertEqual(subgraphs.parse_target("abc123", self.me), {"hub": "abc123"})

    def test_bad(self):
        for t in ("NOPE", "https://h.example/g/ABC", "ftp://h/g/abc", "https://h/x", ""):
            with self.assertRaises(model.GraphError, msg=t):
                subgraphs.parse_target(t, self.me)


class SubCommandTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.tmp = Path(self._tmp.name)
        self.me = write_graph(self.tmp, "T")
        self.sib = write_graph(self.tmp, "SIB")

    def item(self, iid, folder=None):
        g = store.load(folder or self.me)
        return next(i for i in g["items"] if i["id"] == iid)

    def raw(self, folder=None):
        return ((folder or self.me) / "taskgraph.js").read_bytes()

    def link(self, iid="3", target="SIB", task="T"):
        code, out, err = run([task, "sub", iid, target], cwd=str(self.tmp))
        self.assertEqual((code, err), (0, ""), out)
        return out

    def test_link_sibling(self):
        out = self.link()
        self.assertIn("ok:", out)
        self.assertEqual(self.item("3")["sub"], {"task": "SIB"})
        hist = store.load(self.me)["history"][-1]["msg"]
        self.assertIn("3", hist)
        self.assertIn("SIB", hist)

    def test_link_hub_url(self):
        self.link(target="https://hub.example/g/abc123")
        self.assertEqual(self.item("3")["sub"], {"hub": "abc123"})

    def test_relink_replaces(self):
        self.link(target="https://hub.example/g/abc123")
        self.link(target="SIB")
        self.assertEqual(self.item("3")["sub"], {"task": "SIB"})

    def refused(self, argv, before):
        code, out, err = run(argv, cwd=str(self.tmp))
        self.assertEqual(code, 1, (out, err))
        self.assertEqual(self.raw(), before)
        return err

    def test_self_and_cycle_refused(self):
        before = self.raw()
        self.refused(["T", "sub", "3", "T"], before)
        # SIB.3 -> T would be fine alone; then T.3 -> SIB closes a loop
        code, _, err = run(["SIB", "sub", "3", "T"], cwd=str(self.tmp))
        self.assertEqual(code, 0, err)
        before = self.raw()
        self.refused(["T", "sub", "3", "SIB"], before)

    def test_deep_cycle_refused(self):
        write_graph(self.tmp, "C")
        for task, target in (("SIB", "C"), ("C", "T")):
            self.assertEqual(run([task, "sub", "3", target], cwd=str(self.tmp))[0], 0)
        self.refused(["T", "sub", "3", "SIB"], self.raw())

    def test_unknown_target_refused(self):
        self.refused(["T", "sub", "3", "NOPE"], self.raw())

    def test_unknown_item_refused(self):
        self.refused(["T", "sub", "99", "SIB"], self.raw())

    def test_unlink_keeps_status(self):
        self.link()
        before_status = self.item("3")["status"]
        code, out, err = run(["T", "sub", "3", "-"], cwd=str(self.tmp))
        self.assertEqual((code, err), (0, ""), out)
        it = self.item("3")
        self.assertNotIn("sub", it)
        self.assertEqual(it["status"], before_status)
        self.assertEqual(store.load(self.me)["history"][-1]["msg"], "3: связь с подграфом снята")

    def test_unlink_without_link_refused(self):
        self.refused(["T", "sub", "3", "-"], self.raw())

    def test_status_changes_refused(self):
        self.link()
        before = self.raw()
        for argv in (["T", "done", "3"], ["T", "set", "3", "status=doing"],
                     ["T", "start", "3"], ["T", "next", "3"], ["T", "ask", "3", "why?"]):
            err = self.refused(argv, before)
            self.assertIn("fm T sub 3 -", err, argv)

    def test_refusal_uses_task_as_typed(self):
        self.link()
        code, _, err = run([str(self.me), "done", "3"], cwd=str(self.tmp))
        self.assertEqual(code, 1)
        self.assertIn("fm %s sub 3 -" % self.me, err)

    def test_other_fields_still_work(self):
        self.link()
        code, _, err = run(["T", "set", "3", "summary=x"], cwd=str(self.tmp))
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.item("3")["summary"], "x")
        code, _, err = run(["T", "dep", "3", "+2"], cwd=str(self.tmp))
        self.assertEqual((code, err), (0, ""))

    def test_usage_errors(self):
        code, _, _ = run(["T", "sub", "3"], cwd=str(self.tmp))
        self.assertEqual(code, 2)


if __name__ == "__main__":
    unittest.main()
