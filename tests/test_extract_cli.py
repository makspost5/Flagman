"""`fm TASK extract GROUP [FOLDER] [--dry-run]`: the files, the messages and the hub."""
from __future__ import annotations

import io
import json
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from tests import helpers
from tests.fakehub import error
from tests.test_hub_client import run
from tests.test_hub_journal import JournalTestCase
from taskgraph import cli, extract, hubstate, model, store
from taskgraph.model import GraphError


def make() -> dict:
    def item(iid, group, *deps, **more):
        return dict({"id": iid, "title": "Item " + iid, "group": group, "session": None, "stage": -1,
                     "status": "todo", "deps": [{"id": d} for d in deps]}, **more)
    graph = model.new_graph("SHOP-1", "Shop", "en")
    graph.update(stages=["plan", "code", "done"],
                 groups=[{"id": "W1", "title": "One", "frame": 1},
                         {"id": "W2", "title": "Two", "frame": 1, "after": ["W1"]}, {"id": "a/b", "title": "Slash"}],
                 items=[item("A", "W1", status="done", stage=2), item("P1", "W2", "A", status="doing", stage=0),
                        item("P2", "W2", "P1"), item("Z", None, "P1"), item("S1", "a/b"), item("S2", "a/b")])
    return graph


class ExtractCommandTests(unittest.TestCase):
    def setUp(self):
        helpers.no_settings(self)
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.folder = helpers.make_task(Path(tmp.name), make())
        self.root, self.name = self.folder.parent, self.folder.name

    def fm(self, *args, task=None):
        out, err = io.StringIO(), io.StringIO()
        code = cli.main(["--root", str(self.root), task or self.name, *args], cwd=self.root, out=out, err=err)
        return code, out.getvalue(), err.getvalue()

    def files(self) -> dict:
        return {str(p.relative_to(self.root)): p.read_bytes() for p in self.root.rglob("*") if p.is_file()}

    def test_dry_run_changes_nothing(self):
        before = self.files()
        code, out, err = self.fm("extract", "W2", "--dry-run")
        self.assertEqual((code, err), (0, ""))
        new = self.name + "-W2"
        self.assertEqual(out.splitlines(), [
            "Two \u2192 subgraph %s, next to this graph" % new,
            "moves: P1, P2; one item stays here: W2",
            "dependencies between them stay as they are: 1",
            "become common: the whole subgraph waits for them, and it does not show them",
            "  P1 waits for A", "  Two waits for group One",
            "become stricter: they wait for the whole subgraph", "  Z waits for P1",
            "in progress: P1; tell their sessions that the commands are fm %s ... now" % new,
            "the subgraph counts as one item here, so the share of finished items changes",
            "nothing is changed; to do it: fm %s extract W2 %s" % (self.name, new)])
        self.assertEqual(self.files(), before)

    def test_extract(self):
        before = (self.folder / store.FILE).read_bytes()
        code, out, err = self.fm("extract", "W2", "wave-two")
        self.assertEqual((code, err), (0, ""))
        self.assertIn("ok: extract W2: 2 items to wave-two", out)
        self.assertEqual((self.folder / (store.FILE + ".bak")).read_bytes(), before)
        old, new = store.load(self.folder), store.load(self.root / "wave-two")
        self.assertEqual((model.validate(old), model.validate(new)), ([], []))
        self.assertEqual([it["id"] for it in old["items"]], ["A", "W2", "Z", "S1", "S2"])
        self.assertEqual([it["id"] for it in new["items"]], ["P1", "P2"])
        self.assertEqual(old["items"][1]["status"], "doing")
        self.assertNotIn("wave-two", old["history"][-1]["msg"])
        # the item follows the new graph from the first write on
        for iid in ("P1", "P2"):
            self.assertEqual(self.fm("done", iid, task="wave-two")[0], 0)
        self.assertEqual(self.fm("set", "Z", "summary=x")[0], 0)
        self.assertEqual(store.load(self.folder)["items"][1]["status"], "done")

    def test_the_old_command_names_the_new_graph(self):
        self.fm("extract", "W2", "wave-two")
        for args in (("start", "P2"), ("set", "P2", "summary=x"), ("done", "P2")):
            code, _, err = self.fm(*args)
            self.assertEqual(code, 1)
            self.assertIn("P2 is in the subgraph wave-two: fm wave-two %s P2" % args[0], err)
        self.assertIn("unknown item 'NOPE'", self.fm("start", "NOPE")[2])

    def test_refusals_change_nothing(self):
        (self.root / "taken").mkdir()
        before = self.files()
        for args, words in ((("W9",), "unknown group 'W9'"), (("W1",), "needs 2 or more"),
                            (("a/b",), "cannot be a folder name"), (("W2", "taken"), "taken exists already"),
                            (("W2", "../out"), "cannot be a folder name")):
            for more in ((), ("--dry-run",)):
                with self.subTest(args=args, more=more):
                    code, _, err = self.fm("extract", *args, *more)
                    self.assertEqual(code, 1, err)
                    self.assertIn(words, err)
        self.assertEqual(self.files(), before)
        self.assertEqual(sorted(p.name for p in self.root.iterdir()), sorted([self.name, "taken"]))

    def test_a_failed_write_leaves_no_new_graph(self):
        before = (self.folder / store.FILE).read_bytes()
        real = store._write

        def fail(path, text):
            if Path(path) == self.folder / store.FILE:
                raise GraphError("disk full")
            return real(path, text)
        with mock.patch.object(store, "_write", fail), self.assertRaises(GraphError):
            extract.run(self.folder, "W2", self.root / "wave-two")
        self.assertFalse((self.root / "wave-two").exists())
        self.assertEqual((self.folder / store.FILE).read_bytes(), before)


class ExtractOnHubTests(JournalTestCase):
    """Items 1 to 3 of the test graph: 2 waits for an answer from the hub."""

    def setUp(self):
        super().setUp()
        self.new = self.folder.parent / "moved-here"
        self.assertEqual(self.fm("add", "Z", "Outside", "after=2")[0], 0)
        self.assertEqual(self.fm("group", "N", "title=New part")[0], 0)
        for iid in ("2", "3"):
            self.assertEqual(self.fm("set", iid, "group=N")[0], 0)

    def new_entry(self):
        return hubstate.find(hubstate.load_registry(), self.new)

    def test_both_graphs_get_to_the_hub(self):
        code, out, err = self.fm("extract", "N", "moved-here")
        self.assertEqual((code, err), (0, ""))
        self.assertIn("notes and history of these items on the hub stay with the old graph", out)
        self.sync()
        snap = self.graph_hub.graphs[self.gid]["snapshot"]
        self.assertEqual([it["id"] for it in snap["items"]], ["1", "N", "4", "Z"])
        self.assertEqual(snap["items"][1]["sub"], self.new_entry()["id"])
        self.assertNotIn("moved-here", json.dumps(snap))
        self.assertEqual([it["id"] for it in self.graph_hub.graphs[self.new_entry()["id"]]["snapshot"]["items"]],
                         ["2", "3"])

    def test_a_graph_published_by_hand(self):
        self.assertEqual(run(["hub", "config", "publish=manual"])[0], 0)
        code, out, _ = self.fm("extract", "N", "moved-here")
        self.assertEqual(code, 0)
        self.assertIn("hub: moved-here is not on the hub; to publish it: fm hub publish moved-here", out)
        self.assertIsNone(self.new_entry())

    def test_an_answer_that_waited_on_the_hub_goes_along(self):
        self.sync()
        self.graph_hub.write(self.gid, "2", "answer", "go with 72 h")
        self.assertEqual(self.item("2")["status"], "wait-me")
        self.assertEqual(self.fm("extract", "N", "moved-here")[0], 0)
        self.assertEqual([(it["id"], it["status"]) for it in store.load(self.new)["items"]][0], ("2", "doing"))

    def test_dry_run_does_not_ask_the_hub(self):
        asked = len(self.fake.requests)
        self.assertEqual(self.fm("extract", "N", "moved-here", "--dry-run")[0], 0)
        self.assertEqual(len(self.fake.requests), asked)

    def test_no_change_while_the_hub_does_not_answer(self):
        self.fm("start", "3")
        before = (self.folder / store.FILE).read_bytes()
        self.fake.answer("PUT /api/v1/graphs/%s/snapshot" % self.gid, error(503, "unavailable"))
        code, _, err = self.fm("extract", "N", "moved-here")
        self.assertEqual(code, 1)
        self.assertIn("nothing is changed, try again later", err)
        self.assertEqual((self.folder / store.FILE).read_bytes(), before)
        self.assertFalse(self.new.exists())
        self.assertTrue(hubstate.requested(), "what waited is still queued")

    def test_no_change_while_the_hub_holds_another_version(self):
        self.graph_hub.graphs[self.gid]["rev"] += 5
        self.graph_hub.graphs[self.gid]["snapshot"] = dict(self.graph_hub.graphs[self.gid]["snapshot"], items=[])
        code, _, err = self.fm("extract", "N", "moved-here")
        self.assertEqual(code, 1, err)
        self.assertFalse(self.new.exists())


if __name__ == "__main__":
    unittest.main()
