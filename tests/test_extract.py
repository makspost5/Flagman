"""The calculation behind `fm TASK extract`: taskgraph/extract.py."""
from __future__ import annotations

import copy
import json
import unittest

from tests.helpers import ROOT
from taskgraph import extract, model
from taskgraph.model import GraphError

CASES = json.loads((ROOT / "docs" / "hub" / "fixtures" / "extract-cases.json").read_text(encoding="utf-8"))


def graph_of(case: dict) -> dict:
    graph = model.new_graph("CKEY", "The old graph", "en")
    graph.update(stages=["plan", "code", "done"], groups=copy.deepcopy(case["groups"]),
                 conflicts=copy.deepcopy(case.get("conflicts_in") or []),
                 items=[dict({"title": "Item " + it["id"], "session": None}, **copy.deepcopy(it))
                        for it in case["items"]])
    return graph


class ExtractTests(unittest.TestCase):
    def test_cases(self):
        for case in CASES:
            with self.subTest(case["name"]):
                graph = graph_of(case)
                before = copy.deepcopy(graph)
                self.assertEqual(model.validate(graph), [])
                if "cycle" in case:
                    chain = case["cycle"]
                    with self.assertRaises(GraphError) as ctx:
                        extract.plan(graph, "W2", "NEW", "OLD")
                    self.assertEqual(str(ctx.exception), "cannot extract W2, the subgraph would wait for itself: "
                                     + ", ".join("%s waits for %s" % p for p in zip(chain, chain[1:])))
                    continue
                got = extract.plan(graph, "W2", "NEW", "OLD")
                self.assertEqual(graph, before, "the graph itself stays as it is")
                for name in ("item", "moved", "inside", "waves", "doing"):
                    self.assertEqual(getattr(got, name), case[name], name)
                for name in ("shared", "stricter", "conflicts"):
                    self.assertEqual([list(x) for x in getattr(got, name)], case[name], name)
                deps = {it["id"]: it.get("deps") for it in got.parent["items"]}
                self.assertEqual({i: deps[i] for i in case["deps"]}, case["deps"])
                self.assertEqual((model.validate(got.child), model.validate(got.parent)), ([], []))
                self.assertEqual([it["id"] for it in got.child["items"]], case["moved"])
                self.assertEqual({it["group"] for it in got.child["items"]}, {None})
                rest = [it["id"] for it in graph["items"] if it["id"] not in case["moved"]]
                self.assertEqual([i for i in deps if i != case["item"]], rest)

    def _graph(self) -> dict:
        def item(iid, group, **more):
            return dict({"id": iid, "title": iid, "group": group, "session": None, "stage": -1, "status": "todo", "deps": []}, **more)
        graph = model.new_graph("SHOP-1", "Shop", "ru")
        graph.update(
            stages=["plan", "done"], groups=[{"id": "W1", "title": "One"}, {"id": "W2", "title": "Волна 2", "frame": 1, "estimate": "2 days"}],
            sessions=[{"id": "01", "name": "pay", "dir": "sessions/01-pay", "note": "n", "queue": ["A", "P1", "B", "P2"]},
                      {"id": "02", "name": "cat", "queue": ["A"]}, {"id": "03", "name": "ops", "dir": "", "queue": []},
                      {"id": "04", "name": "abs", "dir": "D:\\notes", "queue": ["P2"]}],
            items=[item("A", "W1"), item("P1", "W2", session="03", status="doing", stage=0, summary="half", files=["notes/p1.md", "https://e.example/x", "/abs", "D:/x"],
                                         details=["Why"], links=[{"label": "PR", "href": "https://e.example/1"}, {"label": "Note", "href": "notes/n.md"}]),
                   item("B", None), item("P2", "W2", session="03", sub={"task": "OTHER"})],
            history=[{"rev": 1, "at": "2026-01-01T00:00:00", "msg": "init"}])
        self.assertEqual(model.validate(graph), [])
        return graph

    def test_the_new_graph(self):
        graph = self._graph()
        child = extract.plan(graph, "W2", "SHOP-1-W2", "SHOP-1").child
        self.assertEqual((child["task"]["key"], child["task"]["title"], child["lang"], child["stages"]), ("SHOP-1-W2", "Волна 2", "ru", ["plan", "done"]))
        self.assertEqual((child["groups"], child.get("history", [])), ([], []))
        p1, p2 = child["items"]
        self.assertEqual(p1["files"], ["../SHOP-1/notes/p1.md", "https://e.example/x", "/abs", "D:/x"])
        self.assertEqual((p1["summary"], p1["details"], p1["status"], p1["session"]), ("half", ["Why"], "doing", "03"))
        self.assertEqual(p2["sub"], {"task": "OTHER"})
        self.assertEqual([(s["id"], s["dir"], s["queue"]) for s in child["sessions"]], [
            ("01", "../SHOP-1/sessions/01-pay", ["P1", "P2"]), ("03", "../SHOP-1/sessions/ops", []), ("04", "D:\\notes", ["P2"])])

    def test_the_old_graph(self):
        graph = self._graph()
        got = extract.plan(graph, "W2", "SHOP-1-W2", "SHOP-1")
        self.assertEqual([it["id"] for it in got.parent["items"]], ["A", "W2", "B"])
        stand = got.parent["items"][1]
        self.assertEqual((stand["title"], stand["group"], stand["session"], stand["sub"], stand["status"]),
                         ("Волна 2", "W2", "03", {"task": "SHOP-1-W2"}, "doing"))
        self.assertEqual([s["queue"] for s in got.parent["sessions"]], [["A", "W2", "B"], ["A"], [], ["W2"]])
        self.assertEqual(got.parent["groups"], graph["groups"])

    def test_a_finished_group(self):
        graph = self._graph()
        for it in graph["items"]:
            it.update(status="done", stage=1)
        stand = extract.plan(graph, "W2", "NEW", "OLD").parent["items"][1]
        self.assertEqual((stand["status"], stand["stage"]), ("done", 1))

    def test_refusals(self):
        graph = self._graph()
        for gid, words in (("NO", "unknown group 'NO'"), ("W1", "group W1 has 1 item: a subgraph needs 2 or more")):
            with self.assertRaises(GraphError) as ctx:
                extract.plan(graph, gid, "NEW", "OLD")
            self.assertEqual(str(ctx.exception), words)
        graph["items"][0]["deps"] = [{"id": "B"}]
        graph["items"][2]["deps"] = [{"id": "A"}]
        with self.assertRaises(GraphError) as ctx:  # a file changed by hand
            extract.plan(graph, "W2", "NEW", "OLD")
        self.assertIn("A -> B -> A", str(ctx.exception))


if __name__ == "__main__":
    unittest.main()
