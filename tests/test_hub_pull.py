"""Tests for `fm hub pull` (issue #100): a graph published from one machine taken into a task
folder on another, and a published graph taking the hub's version back, with the conflict
rules of publish."""
from __future__ import annotations

import copy
import time
from pathlib import Path

from tests.test_hub_client import TOKENS, run
from tests import helpers
from tests.test_hub_journal import JournalTestCase
from tests.test_hub_sync import load_info
from taskgraph import hubhome, hubjournal, hubprep, hubpull, hubstate, model, store


def sent_hash(folder) -> str:
    return hubprep.content_hash(hubprep.prepare(store.load(folder), hubprep.local_context()))


class PullCase(JournalTestCase):
    def hub_graph(self) -> dict:
        return self.graph_hub.graphs[self.gid]

    def change_on_hub(self, summary: str, item: str = "3") -> None:
        """What the other machine sends: an item with a new summary."""
        g = self.hub_graph()
        snap = copy.deepcopy(g["snapshot"])
        next(i for i in snap["items"] if i["id"] == item)["summary"] = summary
        g["snapshot"], g["rev"] = snap, g["rev"] + 1

    def pull(self, *args):
        return run(["hub", "pull", *[str(a) for a in args]])


class PullIntoFolderTests(PullCase):
    """The graph is on the hub; this machine does not sync it (as on a second machine)."""

    def setUp(self):
        super().setUp()
        code, _, err = run(["hub", "unpublish", str(self.folder)])
        self.assertEqual((code, err), (0, ""))
        (self.tmp / "m2").mkdir()
        self.other = self.tmp / "m2" / "K-1"

    def test_a_new_folder_gets_the_hubs_graph_and_its_writes_go_to_that_graph(self):
        rev = self.hub_graph()["rev"]
        code, out, err = self.pull(self.gid, self.other)
        self.assertEqual((code, err), (0, ""))
        self.assertIn("ok: K-1 holds the hub's version (rev %d)" % rev, out)
        self.assertIn("/g/%s" % self.gid, out)
        self.assertEqual(sent_hash(self.other), hubprep.content_hash(self.hub_graph()["snapshot"]))
        entry = hubstate.find(hubstate.load_registry(), self.other)
        self.assertEqual((entry["id"], entry["create"]), (self.gid, None))
        state = hubstate.load_state(self.gid)
        self.assertEqual((state["rev"], state["problem"], state["put"]), (rev, None, None))
        local = store.load(self.other)
        self.assertTrue(all("files" not in it for it in local["items"]))
        self.assertTrue(all("dir" not in s for s in local["sessions"]))
        self.assertFalse((self.other / "taskgraph.js.bak").exists())
        before = len(self.puts())
        code, _, err = run([str(self.other), "done", "3"])
        self.assertEqual((code, err), (0, ""))
        self.sync()
        put = self.puts()[before]
        self.assertEqual(put["path"], "/api/v1/graphs/%s/snapshot" % self.gid)
        self.assertEqual(put["body"]["base_rev"], rev)
        self.assertEqual(self.hub_graph()["rev"], rev + 1)
        self.assertIsNone(hubstate.load_state(self.gid)["problem"])

    def test_the_graph_link_works_and_a_link_into_another_hub_does_not(self):
        code, _, err = self.pull("https://hub.example.org/g/%s" % self.gid, self.other)
        self.assertEqual(code, 1)
        self.assertIn("the link is not on %s" % self.fake.url, err)
        self.assertFalse(self.other.exists())
        code, _, err = self.pull("%s/g/%s" % (self.fake.url, self.gid), self.other)
        self.assertEqual((code, err), (0, ""))

    def test_what_is_not_a_graph_id_and_a_graph_the_hub_does_not_have(self):
        code, _, err = self.pull("Not-An-Id", self.other)
        self.assertEqual(code, 2)
        self.assertIn("is not a graph id or link", err)
        code, _, err = self.pull("zzz", self.other)
        self.assertEqual(code, 1)
        self.assertIn("the hub has no graph zzz", err)
        self.assertFalse(self.other.exists())
        code, _, err = self.pull(self.gid, self.tmp / "nowhere" / "K-1")
        self.assertEqual(code, 2)
        self.assertIn("no folder", err)

    def test_a_graph_of_someone_else_is_refused(self):
        self.hub_graph().update(owner="maria", owner_id="u_2")
        code, _, err = self.pull(self.gid, self.other)
        self.assertEqual(code, 1)
        self.assertIn("the graph belongs to @maria", err)
        self.assertFalse(self.other.exists())
        self.assertEqual(hubstate.load_registry(), [])

    def test_a_folder_with_other_changes_is_replaced_only_with_overwrite(self):
        code, _, _ = run([str(self.folder), "set", "3", "summary=written here"])
        self.assertEqual(code, 0)
        code, _, err = self.pull(self.gid, self.folder)
        self.assertEqual(code, 1)
        self.assertIn("K-1 has changes the hub does not have", err)
        self.assertIn("fm hub pull %s %s --overwrite" % (self.gid, self.folder), err)
        self.assertNotIn("publish", err)  # not published: nothing of ours to send instead
        self.assertIn("written here", (self.folder / "taskgraph.js").read_text(encoding="utf-8"))
        self.assertEqual(hubstate.load_registry(), [])
        code, out, err = self.pull(self.gid, self.folder, "--overwrite")
        self.assertEqual((code, err), (0, ""))
        self.assertIn("the graph it replaced is in", out)
        self.assertIn("written here",
                      (self.folder / "taskgraph.js.bak").read_text(encoding="utf-8"))
        self.assertEqual(next(i for i in store.load(self.folder)["items"]
                              if i["id"] == "3")["summary"], "")

    def test_what_never_goes_to_the_hub_stays_from_the_graph_replaced(self):
        g = store.load(self.folder)
        g["items"][0]["files"] = ["src/a.py"]
        # no new rev: files are not sent, so the hub holds the same graph
        (self.folder / "taskgraph.js").write_text(model.dump(g), encoding="utf-8")
        code, _, err = self.pull(self.gid, self.folder)
        self.assertEqual((code, err), (0, ""))
        local = store.load(self.folder)
        self.assertEqual(local["items"][0]["files"], ["src/a.py"])
        self.assertEqual([s.get("dir") for s in local["sessions"]],
                         ["sessions/01-a", "sessions/02-x"])
        self.assertFalse((self.folder / "taskgraph.js.bak").exists())

    def test_one_graph_is_synced_from_one_folder(self):
        self.assertEqual(self.pull(self.gid, self.other)[0], 0)
        code, _, err = self.pull(self.gid, self.folder)
        self.assertEqual(code, 1)
        self.assertIn("this machine already syncs that graph from %s" % self.other.resolve(), err)

    def test_a_folder_published_as_another_graph_is_refused(self):
        self.publish()  # a new graph for the same folder
        other_id = hubstate.find(hubstate.load_registry(), self.folder)["id"]
        self.assertNotEqual(other_id, self.gid)
        code, _, err = self.pull(self.gid, self.folder)
        self.assertEqual(code, 1)
        self.assertIn("K-1 is published as another graph", err)
        self.assertIn("fm hub unpublish %s" % self.folder, err)

    def test_only_the_moves_the_hub_calls_open_are_applied(self):
        snap = self.hub_graph()["snapshot"]
        self.graph_hub.move(self.gid, "3", ("todo", -1), ("doing", 0))  # seq 1, taken back
        self.graph_hub.move(self.gid, "4", ("todo", -1), ("doing", 0))  # seq 2, still open
        self.fake.answer("GET /api/v1/graphs/%s/snapshot" % self.gid, (200, {
            "rev": self.hub_graph()["rev"], "updated_at": "2026-12-09T10:20:11.512Z",
            "wait_since": {}, "snapshot": snap,
            "moves": {"3": {"seq": 1, "open": False, "taken_rev": None},
                      "4": {"seq": 2, "open": True, "taken_rev": None}}}))
        code, _, err = self.pull(self.gid, self.other)
        self.assertEqual((code, err), (0, ""))
        items = {it["id"]: it for it in store.load(self.other)["items"]}
        self.assertEqual((items["3"]["status"], items["3"]["stage"]), ("todo", -1))
        self.assertEqual((items["4"]["status"], items["4"]["stage"]), ("doing", 0))
        self.assertEqual([e["seq"] for e in hubjournal.load_inbox(self.gid)], [1, 2])
        self.assertEqual(hubstate.load_state(self.gid)["seq"], 2)

    def test_a_move_written_after_the_metadata_is_applied_though_not_in_moves(self):
        snap = self.hub_graph()["snapshot"]
        self.graph_hub.move(self.gid, "3", ("todo", -1), ("doing", 0))  # seq 1, over

        def late(_handler, _body):  # seq 2 comes between the metadata and the snapshot
            self.graph_hub.move(self.gid, "4", ("todo", -1), ("doing", 0))
            return 200, {"rev": self.hub_graph()["rev"], "updated_at": "2026-12-09T10:20:11Z",
                         "wait_since": {}, "snapshot": snap,
                         "moves": {"3": {"seq": 1, "open": False, "taken_rev": None}}}
        self.fake.answer("GET /api/v1/graphs/%s/snapshot" % self.gid, late)
        self.assertEqual(self.pull(self.gid, self.other)[0], 0)
        items = {it["id"]: it for it in store.load(self.other)["items"]}
        self.assertEqual(items["3"]["status"], "todo")
        self.assertEqual(items["4"]["status"], "doing")

    def test_what_a_broken_hub_sends_beyond_the_allow_list_never_reaches_the_file(self):
        snap = copy.deepcopy(self.hub_graph()["snapshot"])
        snap["zzz"] = "unknown"
        snap["task"]["links"] = [{"label": "share", "href": "file://evil/share/x"}]
        snap["sessions"][0]["dir"] = "../../.."
        snap["items"][0]["files"] = ["\\\\evil\\share\\doc.md"]
        snap["items"][0]["links"] = [{"label": "x", "href": "javascript:alert(1)"},
                                     {"label": "ok", "href": "https://example.org/a"}]
        self.fake.answer("GET /api/v1/graphs/%s/snapshot" % self.gid, (200, {
            "rev": self.hub_graph()["rev"], "updated_at": "2026-12-09T10:20:11Z",
            "wait_since": {}, "snapshot": snap}))
        code, _, err = self.pull(self.gid, self.other)
        self.assertEqual((code, err), (0, ""))
        local = store.load(self.other)
        self.assertNotIn("zzz", local)
        self.assertEqual(local["task"]["links"], [])
        self.assertTrue(all("dir" not in s for s in local["sessions"]))
        self.assertNotIn("files", local["items"][0])
        self.assertEqual(local["items"][0]["links"],
                         [{"label": "ok", "href": "https://example.org/a"}])

    def answer_snapshot(self, snap: dict) -> None:
        self.fake.answer("GET /api/v1/graphs/%s/snapshot" % self.gid, (200, {
            "rev": self.hub_graph()["rev"], "updated_at": "2026-12-09T10:20:11Z",
            "wait_since": {}, "snapshot": snap}))

    def test_items_linked_to_hub_subgraphs_come_as_links(self):
        snap = copy.deepcopy(self.hub_graph()["snapshot"])
        snap["items"][2]["sub"] = "abc123"
        self.answer_snapshot(snap)
        code, _, err = self.pull(self.gid, self.other)
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(store.load(self.other)["items"][2]["sub"], {"hub": "abc123"})

    def test_a_subgraph_link_keeps_its_stage_before_while_the_hub_links_the_same_graph(self):
        g = store.load(self.folder)
        g["items"][2]["sub"] = {"hub": "abc123", "stage_before": 1}
        (self.folder / "taskgraph.js").write_text(model.dump(g), encoding="utf-8")
        snap = copy.deepcopy(self.hub_graph()["snapshot"])
        snap["items"][2]["sub"] = "abc123"
        self.answer_snapshot(snap)
        code, _, err = self.pull(self.gid, self.folder)
        self.assertEqual((code, err), (0, ""))  # the same as this machine would send
        self.assertEqual(store.load(self.folder)["items"][2]["sub"],
                         {"hub": "abc123", "stage_before": 1})
        run(["hub", "unpublish", str(self.folder)])
        snap["items"][2]["sub"] = "zzz999"
        self.answer_snapshot(snap)
        code, _, err = self.pull(self.gid, self.folder, "--overwrite")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(store.load(self.folder)["items"][2]["sub"], {"hub": "zzz999"})

    def test_text_that_looks_like_a_secret_on_the_hub_is_still_taken(self):
        snap = copy.deepcopy(self.hub_graph()["snapshot"])
        key = "AKIA" + "ABCDEFGHIJKLMNOP"  # made up, the shape of an AWS key (cut on the hub)
        snap["items"][2]["summary"] = "see " + key
        self.answer_snapshot(snap)
        self.answer_snapshot(snap)  # for the second pull too
        code, _, err = self.pull(self.gid, self.other)
        self.assertEqual((code, err), (0, ""))
        self.assertTrue(store.load(self.other)["items"][2]["summary"].endswith(key))
        code, out, err = self.pull(self.other)  # nothing changed here: no false conflict
        self.assertEqual((code, err), (0, ""))
        self.assertIn("is up to date with the hub", out)

    def test_a_snapshot_that_is_not_a_graph_leaves_no_folder(self):
        self.fake.answer("GET /api/v1/graphs/%s/snapshot" % self.gid, (200, {
            "rev": 3, "updated_at": "2026-12-09T10:20:11Z", "wait_since": {},
            "snapshot": {"version": 1, "items": ["not an item"]}}))
        code, _, err = self.pull(self.gid, self.other)
        self.assertEqual(code, 1)
        self.assertIn("error:", err)
        self.assertFalse(self.other.exists())
        self.assertEqual(hubstate.load_registry(), [])

    def test_without_knowing_who_is_signed_in_nothing_is_taken(self):
        hubhome.save_credentials(self.fake.url, None, TOKENS[1], TOKENS[0], time.time() + 3000)
        code, _, err = self.pull(self.gid, self.other)
        self.assertEqual(code, 1)
        self.assertIn("fm does not know who it is signed in as", err)
        self.assertFalse(self.other.exists())

    def test_a_folder_whose_publish_has_no_answer_yet(self):
        hubstate.save_registry([{"folder": str(self.folder.resolve()), "hub": self.fake.url,
                                 "id": None, "url": None, "problem": None,
                                 "create": {"key": "k", "body": "{}", "reached_at": None}}])
        code, _, err = self.pull(self.gid, self.folder)
        self.assertEqual(code, 1)
        self.assertIn("K-1 is being published as a new graph", err)

    def test_a_file_written_while_the_command_ran_is_not_replaced(self):
        text = (self.folder / "taskgraph.js").read_text(encoding="utf-8")
        with self.assertRaises(store.GraphError):
            store.replace(self.folder, helpers.make_graph(), expect=text + " ")
        self.assertEqual((self.folder / "taskgraph.js").read_text(encoding="utf-8"), text)

    def test_arguments_to_paste_back(self):
        self.assertEqual(hubpull._arg("K-1"), "K-1")
        self.assertEqual(hubpull._arg("C:\\tasks\\K-1"), "C:\\tasks\\K-1")
        self.assertEqual(hubpull._arg("my task"), '"my task"')
        self.assertEqual(hubpull._arg("a&b"), '"a&b"')

    def test_links_with_and_without_the_default_port_are_the_same_hub(self):
        self.assertTrue(hubpull._same_hub("https://hub.example:443/g/abc", "https://hub.example"))
        self.assertTrue(hubpull._same_hub("https://hub.example/x/g/abc", "https://hub.example/x/"))
        self.assertFalse(hubpull._same_hub("http://hub.example:8080/g/abc",
                                           "http://hub.example:8081"))
        self.assertFalse(hubpull._same_hub("https://hub.example/g/abc", "http://hub.example"))


class PullPublishedTests(PullCase):
    """This machine syncs the graph; the other machine sent changes."""

    def test_the_hubs_newer_version_comes_when_nothing_changed_here(self):
        self.change_on_hub("from the other machine")
        rev = self.hub_graph()["rev"]
        code, out, err = self.pull(self.folder)
        self.assertEqual((code, err), (0, ""))
        self.assertIn("holds the hub's version (rev %d)" % rev, out)
        self.assertEqual(next(i for i in store.load(self.folder)["items"]
                              if i["id"] == "3")["summary"], "from the other machine")
        self.assertTrue((self.folder / "taskgraph.js.bak").exists())  # any file replaced
        self.assertEqual(self.state()["rev"], rev)
        before = len(self.puts())
        run([str(self.folder), "done", "3"])
        self.sync()
        self.assertEqual(self.puts()[before]["body"]["base_rev"], rev)
        self.assertIsNone(self.state()["problem"])

    def test_what_the_hub_holds_as_this_machine_sends_it_stays_as_written_here(self):
        home_path = str(Path.home() / "notes" / "x.md")

        def change(g):
            it = next(i for i in g["items"] if i["id"] == "3")
            it["summary"] = "see " + home_path
            it["links"] = [{"label": "plan", "href": "docs/plan.md"}]
            return "local"
        store.update(self.folder, change)
        self.sync()  # the hub holds what this machine sends: ~ for the home, no relative link
        self.assertIsNone(self.state()["problem"])
        self.change_on_hub("from the other machine", item="4")
        code, _, err = self.pull(self.folder)
        self.assertEqual((code, err), (0, ""))
        items = {it["id"]: it for it in store.load(self.folder)["items"]}
        self.assertEqual(items["3"]["summary"], "see " + home_path)
        self.assertEqual(items["3"]["links"], [{"label": "plan", "href": "docs/plan.md"}])
        self.assertEqual(items["4"]["summary"], "from the other machine")

    def test_frames_an_older_hub_does_not_hold_stay_here(self):
        info = (200, dict(load_info(), features=["item_moves"]))
        run([str(self.folder), "group", "H", "after=G"])
        self.fake.answer("GET /api/v1/info", info)
        self.sync()
        self.assertNotIn("frame", self.hub_graph()["snapshot"]["groups"][0])

        self.change_on_hub("from the other machine")
        code, _, err = self.pull(self.folder)
        self.assertEqual((code, err), (0, ""))
        graph = store.load(self.folder)
        self.assertEqual(graph["items"][2]["summary"], "from the other machine")
        self.assertEqual([(g["id"], g.get("frame"), g.get("after")) for g in graph["groups"]],
                         [("G", 1, None), ("H", 1, ["G"])])
        hubstate.mark(self.folder)
        self.sync()  # the hub was updated
        self.assertEqual(self.hub_graph()["snapshot"]["groups"][1].get("after"), ["G"])
        self.assertIsNone(self.state()["problem"])

    def test_frames_the_hubs_version_lacks_are_named(self):
        run([str(self.folder), "group", "H", "after=G"])
        self.sync()
        for g in self.hub_graph()["snapshot"]["groups"]:  # an older fm sent it from elsewhere
            g.pop("frame", None)
            g.pop("after", None)
        self.change_on_hub("from the other machine")
        code, _, err = self.pull(self.folder)
        self.assertEqual(code, 0)
        self.assertIn("no frame for G, H", err)
        self.assertEqual(model.frames(store.load(self.folder)), {})

    def test_frames_kept_here_that_do_not_go_with_the_hubs_version(self):
        for args in (["group", "H", "after=G"], ["add", "9", "Next", "group=H"]):
            self.assertEqual(run([str(self.folder), *args])[0], 0)
        self.fake.answer("GET /api/v1/info", (200, dict(load_info(), features=["item_moves"])))
        self.sync()
        self.hub_graph()["snapshot"]["items"][2]["deps"] = [{"id": "9"}]
        self.change_on_hub("from the other machine")
        before = store.load(self.folder)
        code, _, err = self.pull(self.folder, "--overwrite")
        self.assertEqual(code, 1)
        self.assertIn("does not go with the frames of the groups here", err)
        self.assertEqual(store.load(self.folder), before)
        self.assertEqual(run([str(self.folder), "group", "H", "after="])[0], 0)
        self.assertEqual(self.pull(self.folder, "--overwrite")[0], 0, "what the message says to do")

    def test_nothing_new_on_the_hub(self):
        code, out, err = self.pull(self.folder)
        self.assertEqual((code, err), (0, ""))
        self.assertIn("ok: K-1 is up to date with the hub (rev %d)" % self.hub_graph()["rev"],
                      out)

    def test_a_conflict_is_settled_by_taking_the_hubs_version(self):
        self.change_on_hub("from the other machine")
        run([str(self.folder), "set", "4", "summary=written here"])
        self.sync()
        self.assertEqual(self.state()["problem"]["code"], "conflict")
        code, out, _ = run([str(self.folder), "show"])
        self.assertIn("or take the hub's: fm hub pull K-1 --overwrite", out)
        code, _, err = self.pull(self.folder)
        self.assertEqual(code, 1)
        self.assertIn("fm hub pull %s --overwrite" % self.folder, err)
        self.assertIn("or replace the hub's with yours: fm hub publish %s --overwrite"
                      % self.folder, err)
        code, out, err = self.pull(self.folder, "--overwrite")
        self.assertEqual((code, err), (0, ""))
        self.assertIn("written here",
                      (self.folder / "taskgraph.js.bak").read_text(encoding="utf-8"))
        self.assertIsNone(self.state()["problem"])
        rev = self.hub_graph()["rev"]
        before = len(self.puts())
        run([str(self.folder), "done", "4"])
        self.sync()
        self.assertEqual(self.puts()[before]["body"]["base_rev"], rev)
        self.assertIsNone(self.state()["problem"])

    def test_a_folder_that_is_not_published(self):
        run(["hub", "unpublish", str(self.folder)])
        code, _, err = self.pull(self.folder)
        self.assertEqual(code, 1)
        self.assertIn("K-1 is not published; to take a graph from the hub into a folder: "
                      "fm hub pull GRAPH FOLDER", err)
