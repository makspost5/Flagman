"""Tests for publish=auto: a graph created while the hub is on goes to the hub by itself
(`fm TASK init`, `fm TASK import` into a folder without a graph), and `fm TASK open` opens
the hub page of a published graph."""
from __future__ import annotations

import io
import json
import os
from unittest import mock

from tests.fakehub import error
from tests.test_hub_client import TOKENS, run
from tests.test_hub_sync import GITHUB, SyncTestCase
from taskgraph import cli, hubcli, hubhome, hubstate, hubsync, sandbox, store

MINIMAL = {"version": 1, "lang": "en", "task": {"key": "IMP-1", "title": "Imported"},
           "stages": ["plan", "code", "done"],
           "items": [{"id": "A1", "title": "first", "stage": -1, "status": "todo"}]}


class AutoPublishTests(SyncTestCase):
    def setUp(self):
        super().setUp()
        self.new = self.tmp / "work" / ".tasks" / "NEW-1"
        self.new.mkdir(parents=True)

    def init(self):
        return run([str(self.new), "init", "New task"])

    def new_entry(self):
        return hubstate.find(hubstate.load_registry(), self.new)

    def posts(self):
        return [r for r in self.fake.requests if r["route"] == "POST /api/v1/graphs"]

    def test_init_publishes_the_new_graph_and_prints_its_link(self):
        code, out, err = self.init()
        self.assertEqual((code, err), (0, ""))
        entry = self.new_entry()
        self.assertTrue(entry["url"].startswith(self.fake.url + "/g/"))
        self.assertIn("ok: created taskgraph.js", out)
        self.assertIn("hub: published NEW-1: %s" % entry["url"], out)
        self.assertIn("fm hub config publish=manual", out)
        self.assertEqual(len(self.posts()), 1)

    def test_a_later_write_is_synced_as_usual(self):
        self.init()
        self.spawned.clear()
        run([str(self.new), "add", "A1", "First"])
        self.assertEqual(self.spawned, [1])
        self.sync()
        gid = self.new_entry()["id"]
        self.assertEqual([it["id"] for it in self.graph_hub.graphs[gid]["snapshot"]["items"]],
                         ["A1"])

    def test_import_into_a_new_folder_publishes_it(self):
        src = self.tmp / "g.json"
        src.write_text(json.dumps(MINIMAL), encoding="utf-8")
        code, out, err = run([str(self.new), "import", str(src)])
        self.assertEqual((code, err), (0, ""))
        self.assertIn("hub: published NEW-1", out)
        self.assertIsNotNone(self.new_entry()["id"])

    def test_import_over_a_graph_does_not_publish_it(self):
        src = self.tmp / "g.json"
        src.write_text(json.dumps(MINIMAL), encoding="utf-8")
        code, out, err = run([str(self.folder), "import", str(src)])
        self.assertEqual((code, err), (0, ""))
        self.assertNotIn("hub:", out)
        self.assertEqual(self.fake.requests, [])
        self.assertIsNone(self.entry())

    def test_manual_publishes_nothing(self):
        hubhome.save_config({"hub": self.fake.url, "publish": "manual"})
        code, out, err = self.init()
        self.assertEqual((code, err), (0, ""))
        self.assertNotIn("hub:", out)
        self.assertEqual(self.fake.requests, [])
        self.assertIsNone(self.new_entry())

    def test_hub_off_publishes_nothing(self):
        hubhome.config_path().unlink()
        code, out, err = self.init()
        self.assertEqual((code, err), (0, ""))
        self.assertNotIn("hub", out)
        self.assertEqual(self.fake.requests, [])

    def test_after_logout_the_graph_stays_local(self):
        hubhome.delete_credentials()
        code, out, err = self.init()
        self.assertEqual(code, 0)
        self.assertIn("warning: NEW-1 is not on the hub: not signed in", err)
        self.assertIn("fm hub publish NEW-1", err)
        self.assertNotIn("hub:", out)
        self.assertIsNone(self.new_entry())
        self.assertEqual(self.fake.requests, [])

    def test_a_local_hub_queues_it_without_a_sign_in(self):
        hubhome.save_config({"hub": self.fake.url, "local": True})
        hubhome.delete_credentials()
        with mock.patch("taskgraph.hublocal.is_local", lambda _c: False):
            code, out, err = self.init()
        self.assertEqual(code, 0)
        self.assertIn("hub: NEW-1 waits to be published; it goes once you sign in", out)
        self.assertIsNotNone(self.new_entry()["create"])

    def test_a_sign_in_to_renew_queues_it_and_it_goes_after_login(self):
        with mock.patch.object(hubsync, "_session",
                               side_effect=hubsync.NotSignedIn("sign in again")):
            code, out, err = self.init()
        self.assertEqual((code, err), (0, ""))
        self.assertIn("hub: NEW-1 waits to be published; it goes once you sign in", out)
        self.assertEqual(self.fake.requests, [])
        entry = self.new_entry()
        self.assertIsNone(entry["id"])
        self.assertIsNotNone(entry["create"])
        self.assertIn(hubstate.marker_name(self.new), hubstate.marked())
        hubhome.save_credentials(self.fake.url, {"id": "u_1", "login": "ivan", "name": None},
                                 TOKENS[1], TOKENS[0], 10 ** 10)
        self.sync()
        self.assertTrue(self.new_entry()["url"].startswith(self.fake.url + "/g/"))
        self.assertEqual(len(self.posts()), 1)

    def test_an_unreachable_hub_leaves_the_graph_queued(self):
        self.fake.answer("POST /api/v1/graphs", error(503, "unavailable"))
        code, out, err = self.init()
        self.assertEqual((code, err), (0, ""))
        self.assertIn("published with the next sync", out)
        self.assertIsNotNone(self.new_entry()["create"])
        self.assertEqual(self.spawned, [1], "the background sync retries it")
        self.sync()
        self.assertIsNotNone(self.new_entry()["id"])

    def test_a_secret_keeps_the_graph_local_and_says_why(self):
        graph = dict(MINIMAL, items=[dict(MINIMAL["items"][0], summary="token " + GITHUB)])
        src = self.tmp / "g.json"
        src.write_text(json.dumps(graph), encoding="utf-8")
        code, out, err = run([str(self.new), "import", str(src)])
        self.assertEqual(code, 0)
        self.assertIn("warning: NEW-1 is not on the hub: items[0].summary looks like a GitHub "
                      "token", err)
        self.assertIn("fm hub publish NEW-1", err)
        self.assertNotIn(GITHUB, out + err)
        self.assertTrue((self.new / store.FILE).exists())
        self.assertIsNone(self.new_entry())
        self.assertEqual(self.fake.requests, [])

    def test_a_running_sync_does_not_fail_the_command(self):
        with mock.patch.object(hubsync, "AUTO_LOCK_WAIT", 0.0):
            lock = hubstate.Lock()
            self.assertTrue(lock.acquire())
            try:
                code, out, err = self.init()
            finally:
                lock.release()
        self.assertEqual(code, 0)
        self.assertIn("warning: NEW-1 is not on the hub", err)
        self.assertIn("fm hub publish NEW-1", err)

    def test_in_a_codex_command_it_is_only_queued(self):
        with mock.patch.dict(os.environ, {"CODEX_THREAD_ID": "t"}):
            code, out, err = self.init()
        self.assertEqual((code, err), (0, ""))
        self.assertIn("waits to be published; the next sync sends it", out)
        self.assertEqual(self.fake.requests, [])
        self.assertIsNotNone(self.new_entry()["create"])

    def test_a_paused_sync_queues_it_without_waiting(self):
        hubstate.save_backoff({"failures": 1, "error": "down", "next_try": 10 ** 10})
        code, out, err = self.init()
        self.assertEqual((code, err), (0, ""))
        self.assertIn("waits to be published; the next sync sends it", out)
        self.assertEqual(self.fake.requests, [])
        self.assertIsNotNone(self.new_entry()["create"])

    def test_a_sandbox_that_cannot_read_the_hub_says_so(self):
        with mock.patch.object(store, "hub_on", lambda: False), \
                mock.patch.object(store, "hub_hidden", lambda: True), \
                mock.patch.object(sandbox, "active", lambda: True):
            code, out, err = self.init()
        self.assertEqual(code, 0)
        self.assertIn("run fm hub publish NEW-1 with approval to leave the sandbox", err)

    def test_open_ignores_a_link_to_another_site(self):
        self.init()
        graphs = hubstate.load_registry()
        hubstate.find(graphs, self.new)["url"] = "https://elsewhere.example/g/x"
        hubstate.save_registry(graphs)
        code, out, _ = run([str(self.new), "open", "--no-browser"])
        self.assertEqual(code, 0)
        self.assertTrue(out.strip().endswith("taskgraph.html"))

    def test_open_goes_to_the_hub_page_once_published(self):
        self.init()
        url = self.new_entry()["url"]
        with mock.patch.object(cli.webbrowser, "open") as browser:
            code, out, _ = run([str(self.new), "open"])
        self.assertEqual((code, out.strip()), (0, url))
        browser.assert_called_once_with(url)
        code, out, _ = run([str(self.new), "open", "--local", "--no-browser"])
        self.assertEqual(code, 0)
        self.assertTrue(out.strip().endswith("taskgraph.html"))

    def test_open_of_an_unpublished_graph_is_the_local_page(self):
        hubhome.save_config({"hub": self.fake.url, "publish": "manual"})
        self.init()
        code, out, _ = run([str(self.new), "open", "--no-browser"])
        self.assertEqual(code, 0)
        self.assertTrue(out.strip().endswith("taskgraph.html"))


class PublishConfigTests(SyncTestCase):
    def test_default_is_auto_and_manual_is_kept(self):
        self.assertIn("publish=auto", run(["hub", "config"])[1])
        code, out, err = run(["hub", "config", "publish=manual"])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(hubhome.load_config()["publish"], "manual")
        self.assertIn("publish=manual", run(["hub", "config"])[1])

    def test_a_bad_value_is_refused(self):
        code, _, err = run(["hub", "config", "publish=always"])
        self.assertEqual(code, 2)
        self.assertIn("publish must be one of: auto, manual", err)

    def test_login_says_new_graphs_go_to_the_hub(self):
        out = io.StringIO()
        hubcli._publish_notice(out)
        self.assertIn(hubhome.PUBLISH_AUTO_LINE, out.getvalue())
        hubhome.save_config({"hub": self.fake.url, "publish": "manual"})
        out = io.StringIO()
        hubcli._publish_notice(out)
        self.assertEqual(out.getvalue(), "")

    def test_team_install_says_new_graphs_go_to_the_hub(self):
        code, out, _ = run(["hub", "install", "--team", "https://hub.example.com"])
        self.assertEqual(code, 0)
        self.assertIn(hubhome.PUBLISH_AUTO_LINE, out)
        hubhome.save_config({"hub": "https://hub.example.com", "publish": "manual"})
        code, out, _ = run(["hub", "install", "--team", "https://hub.example.com"])
        self.assertNotIn(hubhome.PUBLISH_AUTO_LINE, out)



class OriginTests(SyncTestCase):
    def test_the_same_hub_spelled_differently_is_the_same_origin(self):
        self.assertEqual(cli._origin("https://Hub.Example:443/g/x"),
                         cli._origin("https://hub.example"))
        self.assertNotEqual(cli._origin("http://hub.example/g/x"),
                            cli._origin("https://hub.example"))
        self.assertIsNone(cli._origin("javascript:alert(1)"))
