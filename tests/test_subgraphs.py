"""fm: the `sub` item field, `fm TASK sub ID TARGET|-`, and the refusal to set a linked
item's status by hand."""
from __future__ import annotations

import io
import os
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from tests import helpers
from tests.helpers import make_graph
from taskgraph import cli, model, store, subgraphs


_HOME: list = []


def setUpModule():
    # a home of its own: the user's ~/.flagman (a hub, published graphs, subgraph state)
    # must neither change these tests nor be changed by them
    home = tempfile.TemporaryDirectory()
    env = mock.patch.dict(os.environ, {"HOME": home.name, "USERPROFILE": home.name})
    env.start()
    _HOME.extend([env, home])


def tearDownModule():
    env, home = _HOME
    env.stop()
    home.cleanup()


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
        self.assertIn("3: subgraph → local folder", hist)
        self.assertNotIn("SIB", hist, "the history goes to the hub; folder names never do")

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
        self.assertEqual(store.load(self.me)["history"][-1]["msg"], "3: subgraph unlinked")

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


def sub_graph(statuses, key="S"):
    """A graph whose items have the given statuses (stage 0 for started ones)."""
    g = make_graph()
    g["items"] = []
    for n, st in enumerate(statuses, 1):
        g["items"].append({"id": str(n), "title": "I%d" % n, "group": "G", "session": "01",
                           "stage": -1 if st == "todo" else (5 if st == "done" else 0),
                           "status": st, "wait": "q" if st == "wait-me" else "", "deps": [],
                           "summary": "", "details": [], "links": [], "files": []})
    return g


class LocalStatusTests(unittest.TestCase):
    def setUp(self):
        from taskgraph import hubhome
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.tmp = Path(self._tmp.name)
        home = self.tmp / "home"
        self._orig = hubhome.flagman_dir
        hubhome.flagman_dir = lambda: home
        self.addCleanup(setattr, hubhome, "flagman_dir", self._orig)
        self.me = write_graph(self.tmp, "T")

    def put(self, name, statuses):
        return write_graph(self.tmp, name, sub_graph(statuses))

    def link(self, iid, target, task="T"):
        code, _, err = run([task, "sub", iid, target], cwd=str(self.tmp))
        self.assertEqual((code, err), (0, ""))

    def item(self, iid, folder=None):
        return next(i for i in store.load(folder or self.me)["items"] if i["id"] == iid)

    def show(self, *args):
        code, out, err = run(["T", "show", *args], cwd=str(self.tmp))
        self.assertEqual((code, err), (0, ""))
        return out

    def test_partial_then_done_then_reopened(self):
        sib = self.put("PAY", ["done", "todo"])
        self.link("3", "PAY")
        self.assertEqual(self.item("3")["status"], "doing")
        # all done: status done, stage last, previous stage remembered
        g = sub_graph(["done", "done"])
        write_graph(self.tmp, "PAY", g)
        self.show()
        it = self.item("3")
        self.assertEqual((it["status"], it["stage"]), ("done", 5))
        self.assertEqual(it["sub"]["stage_before"], -1)
        msg = store.load(self.me)["history"][-1]["msg"]
        self.assertIn("3: done ← subgraph", msg)
        self.assertNotIn("PAY", msg, "the history goes to the hub; folder names never do")
        # reopened: doing again, stage back, dependent item blocked again
        write_graph(self.tmp, "PAY", sub_graph(["done", "doing"]))
        self.show()
        it = self.item("3")
        self.assertEqual((it["status"], it["stage"]), ("doing", -1))
        self.assertNotIn("stage_before", it["sub"])
        g = store.load(self.me)
        self.assertEqual(model.item_states(g)["3"], "doing")

    def test_dependent_blocked_again(self):
        self.put("PAY", ["done"])
        g = store.load(self.me)
        g["items"][3]["deps"] = [{"id": "3", "note": ""}]
        (self.me / "taskgraph.js").write_text(model.dump(g), encoding="utf-8", newline="\n")
        self.link("3", "PAY")
        self.assertEqual(model.item_states(store.load(self.me))["4"], "ready")
        write_graph(self.tmp, "PAY", sub_graph(["done", "todo"]))
        self.show()
        self.assertEqual(model.item_states(store.load(self.me))["4"], "blocked")

    def test_wait_me_in_subgraph(self):
        self.put("PAY", ["done", "wait-me", "doing"])
        self.link("3", "PAY")
        self.assertEqual(self.item("3")["status"], "doing")
        self.assertIn("3 ▸ subgraph PAY: 1 of 3 · waiting: 1", self.show())

    def test_three_levels_one_command(self):
        self.put("S2", ["done"])
        self.put("S1", ["todo", "todo"])
        self.link("2", "S2", task="S1")
        self.link("3", "S1")
        self.assertEqual(self.item("3")["status"], "doing")
        # S1.2 follows S2 (done); S1.1 done too -> T.3 done, via one command on T
        s1 = store.load(self.me.parent / "S1")
        s1["items"][0]["status"], s1["items"][0]["stage"] = "done", 5
        (self.me.parent / "S1" / "taskgraph.js").write_text(model.dump(s1), encoding="utf-8",
                                                             newline="\n")
        s1_before = (self.me.parent / "S1" / "taskgraph.js").read_bytes()
        self.show()
        self.assertEqual(self.item("3")["status"], "done")
        self.assertEqual((self.me.parent / "S1" / "taskgraph.js").read_bytes(), s1_before)

    def test_unavailable_keeps_status(self):
        sib = self.put("PAY", ["done", "todo"])
        self.link("3", "PAY")
        import shutil
        shutil.rmtree(sib)
        self.assertEqual(self.item("3")["status"], "doing")
        out = self.show()
        self.assertIn("3 ▸ subgraph PAY: unavailable since " + time_today(), out)
        self.assertEqual(self.item("3")["status"], "doing")
        # back again: the mark is cleared
        self.put("PAY", ["done", "todo"])
        self.assertNotIn("unavailable", self.show())
        self.assertEqual(subgraphs.unavailable(self.me), {})

    def test_show_without_change_keeps_rev(self):
        self.put("PAY", ["done", "todo"])
        self.link("3", "PAY")
        raw = (self.me / "taskgraph.js").read_bytes()
        rev = store.load(self.me)["task"]["rev"]
        self.show()
        self.show("3")
        self.assertEqual((self.me / "taskgraph.js").read_bytes(), raw)
        self.assertEqual(store.load(self.me)["task"]["rev"], rev)

    def test_cycle_marked(self):
        self.put("PAY", ["todo"])
        g = store.load(self.me.parent / "PAY")
        g["items"][0]["sub"] = {"task": "T"}
        (self.me.parent / "PAY" / "taskgraph.js").write_text(model.dump(g), encoding="utf-8",
                                                              newline="\n")
        g = store.load(self.me)
        g["items"][2]["sub"] = {"task": "PAY"}
        (self.me / "taskgraph.js").write_text(model.dump(g), encoding="utf-8", newline="\n")
        # T.3 -> PAY, PAY.1 -> T: the walk stops at T and marks every summary above the stop
        sums: dict = {}
        subgraphs.refresh_local(store.load(self.me), self.me, sums=sums)
        self.assertIs(sums["3"].get("cycle"), True)
        self.assertEqual(sums["3"]["total"], 1)
        self.assertIn("3 ▸ subgraph PAY: 0 of 1 · cycle", self.show())

    def test_no_cycle_no_mark(self):
        self.put("S2", ["done"])
        self.put("S1", ["todo"])
        self.link("1", "S2", task="S1")
        self.link("3", "S1")
        sums: dict = {}
        subgraphs.refresh_local(store.load(self.me), self.me, sums=sums)
        self.assertNotIn("cycle", sums["3"])
        self.assertNotIn("cycle", self.show())

    def test_too_deep_marked(self):
        # a chain longer than model.SUB_DEPTH: the deepest link is taken as recorded
        names = ["D%d" % n for n in range(model.SUB_DEPTH + 2)]
        for n in names:
            self.put(n, ["todo"])
        for upper, lower in zip(names, names[1:]):
            self.link("1", lower, task=upper)
        self.link("3", names[0])
        self.assertIn("3 ▸ subgraph D0: 0 of 1 · cycle", self.show())

    def test_texts_follow_the_graph_language(self):
        ru = write_graph(self.tmp, "R", make_graph("ru"))
        self.put("PAY", ["done", "wait-me", "doing"])
        self.link("3", "PAY", task="R")
        self.assertIn("3: подграф → локальная папка", store.load(ru)["history"][-1]["msg"])
        code, out, err = run(["R", "show"], cwd=str(self.tmp))
        self.assertEqual((code, err), (0, ""))
        self.assertIn("3 ▸ подграф PAY: 1 из 3 · ждут: 1", out)
        write_graph(self.tmp, "PAY", sub_graph(["done"]))
        run(["R", "show"], cwd=str(self.tmp))
        self.assertIn("3: done ← подграф", store.load(ru)["history"][-1]["msg"])
        self.assertEqual(run(["R", "sub", "3", "-"], cwd=str(self.tmp))[0], 0)
        self.assertEqual(store.load(ru)["history"][-1]["msg"], "3: связь с подграфом снята")
        # the English graph next to it says the same in English
        self.put("PAY", ["done", "wait-me", "doing"])
        self.link("3", "PAY")
        self.assertIn("3 ▸ subgraph PAY: 1 of 3 · waiting: 1", self.show())
        g = make_graph("ru")
        self.assertEqual(subgraphs.text(g, "to_hub") % ("3", "abc123"), "3: подграф → хаб abc123")
        g["lang"] = "xx"  # an unknown language: English
        self.assertEqual(subgraphs.text(g, "to_hub") % ("3", "abc123"), "3: subgraph → hub abc123")

    def test_apply_unit(self):
        it = {"id": "A", "status": "todo", "stage": -1, "sub": {"task": "X"}}
        self.assertTrue(subgraphs.apply(it, {"status": "done"}, 3))
        self.assertEqual((it["status"], it["stage"], it["sub"]["stage_before"]), ("done", 3, -1))
        self.assertFalse(subgraphs.apply(it, {"status": "done"}, 3))
        self.assertTrue(subgraphs.apply(it, {"status": "review"}, 3))
        self.assertEqual((it["stage"], it["sub"]), (-1, {"task": "X"}))


def time_today():
    import time
    return time.strftime("%Y-%m-%d")


if __name__ == "__main__":
    unittest.main()
