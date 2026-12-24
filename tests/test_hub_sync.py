"""Tests for publishing graphs and the background sync (`fm hub publish | link | status |
unpublish | sync`), the snapshot preparation and the secret scanner, against a fake hub that
keeps graphs and revisions as docs/hub/protocol.md describes."""
from __future__ import annotations

import json
import os
import subprocess
import sys
import time
import unittest
from pathlib import Path
from unittest import mock

from tests import helpers
from tests.fakehub import error, serve_subgraphs
from tests.test_hub_client import TOKENS, HubTestCase, run
from taskgraph import (cli, hubclient, hubhome, hubprep, hubstate, hubsync, model, pluginversion,
                       sandbox, store)

FIXTURES = helpers.ROOT / "docs" / "hub" / "fixtures"
UA = "flagman-fm/test"
GITHUB = "ghp_" + "A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8"  # made up, the shape of a token


def load_info() -> dict:
    return json.loads(json.dumps(load("responses.json")["GET /api/v1/info"]["body"]))


def load(name: str):
    with open(FIXTURES / name, encoding="utf-8") as fh:
        return json.load(fh)


class GraphHub:
    """Graphs, snapshots and revisions on top of FakeHub, per the protocol."""

    def __init__(self, fake) -> None:
        self.fake = fake
        self.graphs: dict = {}
        self.keys: dict = {}
        fake.handle("POST", r"/api/v1/graphs", self.create)
        fake.handle("PUT", r"/api/v1/graphs/([a-z0-9]+)/snapshot", self.put)
        fake.handle("GET", r"/api/v1/graphs/([a-z0-9]+)", self.get)
        fake.handle("DELETE", r"/api/v1/graphs/([a-z0-9]+)", self.delete)
        serve_subgraphs(fake, self.graphs)

    def meta(self, gid: str) -> dict:
        g = self.graphs[gid]
        return {"id": gid, "url": "%s/g/%s" % (self.fake.url, gid),
                "owner": {"id": g.get("owner_id", "u_1"), "login": g["owner"], "name": None},
                "created_at": "2026-12-08T07:59:26.123Z", "rev": g["rev"],
                "updated_at": "2026-12-08T07:59:26.123Z",
                "owner_synced_at": "2026-12-08T07:59:26.123Z",
                "last_seq": len(getattr(self, "journal", {}).get(gid, []))}

    def create(self, handler, body, _m):
        key = handler.headers.get("Idempotency-Key")
        if key in self.keys:
            return 201, self.meta(self.keys[key])
        self.made = getattr(self, "made", 0) + 1
        gid = "g%011d" % self.made
        self.graphs[gid] = {"rev": 1, "snapshot": body["snapshot"], "owner": "ivan"}
        self.keys[key] = gid
        return 201, self.meta(gid)

    def put(self, _handler, body, m):
        g = self.graphs.get(m.group(1))
        if g is None:
            return error(404, "not_found")
        same = hubprep.without_nulls(body["snapshot"]) == hubprep.without_nulls(g["snapshot"])
        if body["base_rev"] != g["rev"] and not same:
            return 409, {"error": {"code": "rev_conflict", "message": "conflict", "field": None,
                                   "details": {"rev": g["rev"]}}}
        if not same:
            g["rev"] += 1
            g["snapshot"] = body["snapshot"]
        waits = {it["id"]: 0 for it in body["snapshot"].get("items") or []
                 if it.get("status") == "wait-me"}
        return 200, {"rev": g["rev"], "updated_at": "2026-12-08T10:16:40.007Z",
                     "changed": not same, "wait_since": waits}

    def get(self, _handler, _body, m):
        if m.group(1) not in self.graphs:
            return error(404, "not_found")
        return 200, self.meta(m.group(1))

    def delete(self, _handler, _body, m):
        if self.graphs.pop(m.group(1), None) is None:
            return error(404, "not_found")
        return 204, None


class SyncTestCase(HubTestCase):
    """Signed in to a fake hub; background syncs are recorded, not started."""

    def setUp(self):
        super().setUp()
        self.fake = self.hub()
        self.graph_hub = GraphHub(self.fake)
        hubhome.save_config({"hub": self.fake.url})
        hubhome.save_credentials(self.fake.url, {"id": "u_1", "login": "ivan", "name": None},
                                 TOKENS[1], TOKENS[0], time.time() + 3000)
        self.spawned = []
        p = mock.patch.object(hubstate, "spawn", lambda: self.spawned.append(1))
        p.start()
        self.addCleanup(p.stop)
        self.folder = helpers.make_task(self.tmp / "work", helpers.make_graph())

    def fm(self, *args):
        return run([str(self.folder), *args])

    def publish(self, *extra):
        code, out, err = run(["hub", "publish", str(self.folder), *extra])
        self.assertEqual((code, err), (0, ""))
        return out

    def entry(self) -> dict:
        return hubstate.find(hubstate.load_registry(), self.folder)

    def state(self) -> dict:
        return hubstate.load_state(self.entry()["id"])

    def puts(self) -> list:
        return [r for r in self.fake.requests if r["route"].startswith("PUT ")]

    def sync(self):
        return hubsync.run_sync(UA)


class PublishTests(SyncTestCase):
    def test_publish_sends_the_prepared_snapshot_once_and_prints_the_link(self):
        before = sorted(p.name for p in self.folder.iterdir())
        out = self.publish()
        gid = self.entry()["id"]
        self.assertIn("ok: K-1 is on the hub: %s/g/%s" % (self.fake.url, gid), out)
        posts = [r for r in self.fake.requests if r["route"] == "POST /api/v1/graphs"]
        self.assertEqual(len(posts), 1)
        req = posts[0]
        self.assertRegex(req["headers"]["Idempotency-Key"], r"^[A-Za-z0-9_-]{1,64}$")
        self.assertTrue(req["headers"]["Content-Type"].startswith("application/json"))
        expected = hubprep.prepare(store.load(self.folder), hubprep.local_context())
        self.assertEqual(req["body"], {"snapshot": expected})
        self.assertEqual(req["raw"], hubprep.encode({"snapshot": expected}))  # compact
        self.assertNotIn("files", json.dumps(req["body"]))
        self.assertEqual(self.state()["rev"], 1)
        self.assertEqual(sorted(p.name for p in self.folder.iterdir()), before,
                         "nothing new in the task folder")
        self.assertEqual(self.puts(), [], "the first snapshot went with the publish")
        code, out, _ = run(["hub", "link", str(self.folder)])
        self.assertEqual((code, out.strip()), (0, "%s/g/%s" % (self.fake.url, gid)))

    def test_publish_again_does_not_make_a_second_graph(self):
        self.publish()
        self.publish()
        self.assertEqual(len(self.graph_hub.graphs), 1)

    def test_publish_from_inside_the_task_folder(self):
        old = os.getcwd()
        os.chdir(str(self.folder))
        self.addCleanup(os.chdir, old)
        code, out, err = run(["hub", "publish"])
        self.assertEqual((code, err), (0, ""))
        self.assertIn("is on the hub", out)

    def test_publish_refuses_a_secret_and_names_the_field(self):
        self.fm("set", "3", "summary=token " + GITHUB)
        code, out, err = run(["hub", "publish", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertIn("items[2].summary looks like a GitHub token", err)
        self.assertNotIn(GITHUB, err + out)
        self.assertEqual(self.fake.requests, [])
        self.assertIsNone(self.entry())

    def test_publish_needs_a_sign_in(self):
        hubhome.delete_credentials()
        code, _, err = run(["hub", "publish", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertIn("fm hub login", err)
        self.assertEqual(self.fake.requests, [])

    def test_publish_with_the_hub_off(self):
        hubhome.config_path().unlink()
        code, _, err = run(["hub", "publish", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertIn("the hub is off", err)

    def test_a_lost_answer_to_publish_resends_the_same_body_and_key(self):
        self.fake.answer("POST /api/v1/graphs", error(503, "unavailable"))
        code, _, err = run(["hub", "publish", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertIn("sent again", err)
        self.assertIsNotNone(self.entry()["create"])
        self.assertEqual(self.spawned, [1], "the background sync retries it")
        self.fm("start", "3")  # a change meanwhile goes in a later PUT
        self.assertEqual(self.spawned, [1, 1])
        self.sync()
        posts = [r for r in self.fake.requests if r["route"] == "POST /api/v1/graphs"]
        self.assertEqual(len(posts), 2)
        self.assertEqual(posts[0]["raw"], posts[1]["raw"])
        self.assertEqual(posts[0]["headers"]["Idempotency-Key"],
                         posts[1]["headers"]["Idempotency-Key"])
        self.assertEqual(len(self.puts()), 1)
        self.assertEqual(self.puts()[0]["body"]["base_rev"], 1)
        gid = self.entry()["id"]
        self.assertEqual(self.graph_hub.graphs[gid]["snapshot"]["items"][2]["status"], "doing")

    def test_unpublish_keeps_the_graph_on_the_hub_unless_asked(self):
        self.publish()
        gid = self.entry()["id"]
        code, out, err = run(["hub", "unpublish", str(self.folder)])
        self.assertEqual((code, err), (0, ""))
        self.assertIn("stays on the hub", out)
        self.assertIsNone(self.entry())
        self.assertFalse(hubstate.state_dir(gid).exists())
        self.assertIn(gid, self.graph_hub.graphs)
        self.fm("start", "3")
        self.assertEqual(self.spawned, [], "an unpublished graph is not synced")
        self.publish()
        gid2 = self.entry()["id"]
        code, out, _ = run(["hub", "unpublish", str(self.folder), "--delete"])
        self.assertEqual(code, 0)
        self.assertIn("deleted from the hub", out)
        self.assertNotIn(gid2, self.graph_hub.graphs)
        code, _, err = run(["hub", "unpublish", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertIn("not published", err)

    def test_a_write_while_publish_runs_is_not_lost(self):
        def write_then_create(handler, body):
            self.fm("start", "3")  # its own sync finds the lock taken by publish
            return self.graph_hub.create(handler, body, None)
        self.fake.answer("POST /api/v1/graphs", write_then_create)
        self.publish()
        self.assertTrue(hubstate.sync_pending(self.folder))
        self.assertEqual(len(self.spawned), 2, "the write, then publish once it let go")
        self.sync()
        gid = self.entry()["id"]
        self.assertEqual(self.graph_hub.graphs[gid]["snapshot"]["items"][2]["status"], "doing")

    def test_the_seven_days_count_from_the_first_attempt_that_reached_the_hub(self):
        self.fake.answer("POST /api/v1/graphs", error(503, "unavailable"))
        run(["hub", "publish", str(self.folder)])
        graphs = hubstate.load_registry()
        create = hubstate.find(graphs, self.folder)["create"]
        self.assertIsNotNone(create["reached_at"])
        create["first_try_at"] -= 30 * 86400  # tried long ago, but reached the hub just now
        hubstate.save_registry(graphs)
        hubstate.save_backoff(None)
        self.sync()
        self.assertIsNotNone(self.entry()["id"])
        self.fake.answer("POST /api/v1/graphs", error(503, "unavailable"))
        folder2 = helpers.make_task(self.tmp / "work2", helpers.make_graph())
        run(["hub", "publish", str(folder2)])
        graphs = hubstate.load_registry()
        hubstate.find(graphs, folder2)["create"]["reached_at"] -= 8 * 86400
        hubstate.save_registry(graphs)
        hubstate.save_backoff(None)
        n = len(self.fake.requests)
        self.sync()
        self.assertEqual(len(self.fake.requests), n, "not resent after 7 days")
        _, out, _ = run([str(folder2), "show"])
        self.assertIn("got no answer for 7 days", out)

    def test_a_publish_that_never_reached_the_hub_never_expires(self):
        self.fake.close()
        run(["hub", "publish", str(self.folder)])
        create = self.entry()["create"]
        self.assertIsNone(create["reached_at"], "connection refused: nothing was sent")

    def test_idempotency_key_reused_is_reported(self):
        self.fake.answer("POST /api/v1/graphs", (409, {"error": {
            "code": "idempotency_key_reused", "message": "m", "field": None, "details": None}}))
        code, _, err = run(["hub", "publish", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertIn("idempotency_key_reused", err)
        self.assertIsNone(self.entry()["create"])
        self.publish()  # starts over with a new key
        self.assertIsNotNone(self.entry()["id"])

    def test_the_field_from_the_hub_is_cleaned(self):
        self.fake.answer("POST /api/v1/graphs", (400, {"error": {
            "code": "invalid", "message": "m", "field": "items[0]\x1b[31m\n" + "x" * 500,
            "details": None}}))
        code, _, err = run(["hub", "publish", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertNotIn("\x1b", err)
        self.assertLess(len(err), 400)

    def test_a_reserved_graph_id_from_the_hub_is_not_used(self):
        meta = {"id": "con", "url": self.fake.url + "/g/con", "rev": 1}
        self.fake.answer("POST /api/v1/graphs", (201, meta))
        code, _, err = run(["hub", "publish", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertIn("without a graph id", err)
        self.assertFalse((hubstate.state_dir("con")).exists())

    def test_link_of_a_graph_that_is_not_published(self):
        code, _, err = run(["hub", "link", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertIn("fm hub publish K-1", err)

    def test_usage(self):
        self.assertEqual(run(["hub", "publish", "a", "b"])[0], 2)
        self.assertEqual(run(["hub", "publish", str(self.folder), "--force"])[0], 2)
        self.assertEqual(run(["hub", "sync", "x"])[0], 2)
        self.assertEqual(run(["--root", ".", "hub", "sync"])[0], 2)
        code, out, err = run(["--root", str(self.folder.parent), "hub", "publish", "K-1"])
        self.assertEqual((code, err), (0, ""))


class SyncTests(SyncTestCase):
    def setUp(self):
        super().setUp()
        self.publish()
        self.gid = self.entry()["id"]

    def hub_snapshot(self) -> dict:
        return self.graph_hub.graphs[self.gid]["snapshot"]

    def test_a_write_marks_the_graph_and_starts_a_sync(self):
        code, out, _ = self.fm("start", "3")
        self.assertEqual(code, 0)
        self.assertEqual(self.spawned, [1])
        self.assertTrue(hubstate.sync_pending(self.folder))
        self.assertEqual(self.puts(), [], "the write itself sends nothing")
        self.sync()
        self.assertFalse(hubstate.sync_pending(self.folder))
        put = self.puts()[0]
        self.assertEqual(put["body"]["base_rev"], 1)
        self.assertEqual(put["raw"], hubprep.encode(put["body"]))
        self.assertEqual(self.state()["rev"], 2)
        self.assertEqual(self.hub_snapshot()["items"][2]["status"], "doing")
        self.assertIsNone(self.state()["put"])
        self.assertEqual(self.state()["wait_since"], {"2": {"since": 0, "wait": "decide"}})

    def test_nothing_new_sends_nothing(self):
        hubstate.mark(self.folder)
        self.sync()
        self.assertEqual(self.puts(), [])

    def test_a_graph_without_a_request_is_not_synced(self):
        self.sync()
        self.assertEqual(self.puts(), [])

    def test_show_has_the_link(self):
        _, out, _ = self.fm("show")
        self.assertIn("hub: %s/g/%s" % (self.fake.url, self.gid), out)

    def test_status(self):
        self.fm("start", "3")
        code, out, _ = run(["hub", "status"])
        self.assertEqual(code, 0)
        self.assertIn("signed in as @ivan", out)
        self.assertNotIn("plugin:", out)
        self.assertIn("K-1: %s/g/%s" % (self.fake.url, self.gid), out)
        self.assertIn("changes waiting to be sent", out)
        self.sync()
        code, out, _ = run(["hub", "status", str(self.folder)])
        self.assertIn("rev 2, last synced", out)
        self.assertNotIn("waiting", out)

    def test_status_asks_to_restart_a_session_on_an_older_plugin(self):
        with mock.patch.object(pluginversion, "newer_installed", return_value=("2.0.0", "2.2.0")):
            _, out, _ = run(["hub", "status"])
        self.assertIn("plugin: this session runs Flagman 2.0.0, but 2.2.0 is installed", out)
        self.assertIn("claude --resume", out)

    def test_conflict_stops_the_graph_until_the_owner_decides(self):
        self.graph_hub.graphs[self.gid]["rev"] = 5  # someone else wrote it
        self.fm("start", "3")
        self.sync()
        self.assertEqual(self.state()["problem"], {"code": "conflict", "rev": 5})
        _, out, _ = self.fm("show")
        self.assertIn("the hub holds another version of this graph (rev 5)", out)
        self.assertIn("fm hub publish K-1 --overwrite", out)
        self.fm("start", "4")
        self.sync()
        self.assertEqual(len(self.puts()), 1, "no retry and no merge after a 409")
        code, _, err = run(["hub", "publish", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertIn("another version", err)
        self.publish("--overwrite")
        self.assertEqual(self.puts()[-1]["body"]["base_rev"], 5)
        self.assertEqual(self.state()["rev"], 6)
        self.assertIsNone(self.state()["problem"])
        self.assertEqual(self.hub_snapshot()["items"][3]["status"], "doing")

    def test_an_unreachable_hub_pauses_and_the_stored_put_goes_first(self):
        self.fake.answer("PUT /api/v1/graphs/%s/snapshot" % self.gid,
                         error(503, "unavailable"))
        self.fm("start", "3")
        self.sync()
        first = self.puts()[0]["raw"]
        self.assertIsNotNone(self.state()["put"])
        self.assertTrue(hubstate.in_backoff())
        self.assertTrue(hubstate.sync_pending(self.folder))
        _, out, _ = self.fm("show")
        self.assertIn("changes waiting to be sent", out)
        self.fm("start", "4")
        self.sync()
        self.assertEqual(len(self.puts()), 1, "paused: no request")
        hubstate.save_backoff(None)
        self.sync()
        puts = self.puts()
        self.assertEqual(len(puts), 3)
        self.assertEqual(puts[1]["raw"], first, "the unanswered PUT is resent as it was")
        self.assertEqual(puts[2]["body"]["base_rev"], 2)
        self.assertEqual(self.state()["rev"], 3)
        self.assertEqual(self.hub_snapshot()["items"][3]["status"], "doing")
        self.assertFalse(hubstate.in_backoff())

    def test_a_put_the_hub_stored_but_whose_answer_was_lost(self):
        def store_then_fail(handler, body):
            self.graph_hub.put(handler, body, mock.Mock(group=lambda n: self.gid))
            return error(500, "internal")
        self.fake.answer("PUT /api/v1/graphs/%s/snapshot" % self.gid, store_then_fail)
        self.fm("start", "3")
        self.sync()
        hubstate.save_backoff(None)
        self.sync()  # the repeat has the old base_rev and the same content: 200, no 409
        self.assertIsNone(self.state()["problem"])
        self.assertEqual(self.state()["rev"], 2)

    def test_backoff_grows_and_honours_retry_after(self):
        self.fake.answer("PUT /api/v1/graphs/%s/snapshot" % self.gid,
                         error(503, "unavailable"), error(503, "unavailable"),
                         (429, {"error": {"code": "rate_limited", "message": "slow",
                                          "field": None, "details": None}},
                          {"Retry-After": "600"}))
        self.fm("start", "3")
        waits = []
        for _ in range(3):
            self.sync()
            back = hubstate.load_backoff()
            waits.append(back["next_try"] - time.time())
            hubstate.save_backoff(dict(back, next_try=0))
        self.assertAlmostEqual(waits[0], hubsync.PAUSE_FIRST, delta=3)
        self.assertAlmostEqual(waits[1], 2 * hubsync.PAUSE_FIRST, delta=3)
        self.assertAlmostEqual(waits[2], 600, delta=3)
        code, out, _ = run(["hub", "status"])
        self.assertIn("sync: paused", out)

    def test_a_closed_hub(self):
        self.fake.close()
        self.fm("start", "3")
        self.sync()
        self.assertIn("cannot reach", hubstate.load_backoff()["error"])
        self.assertIsNotNone(self.state()["put"])

    def test_a_secret_written_later_is_not_sent(self):
        self.fm("set", "3", "summary=see " + GITHUB)
        self.sync()
        self.assertEqual(self.puts(), [])
        _, out, _ = self.fm("show")
        self.assertIn("not sent: items[2].summary looks like a GitHub token", out)
        self.assertNotIn(GITHUB, out)
        self.fm("set", "3", "summary=fixed")
        self.sync()
        self.assertEqual(self.puts(), [], "the history still holds the old message")
        self.assertRegex(self.state()["problem"]["message"], r"^history\[\d+\]\.msg looks like")
        graph = store.load(self.folder)
        for h in graph["history"]:
            h["msg"] = h["msg"].replace(GITHUB, "[removed]")
        (self.folder / store.FILE).write_text(model.dump(graph), encoding="utf-8")
        self.fm("start", "4")
        self.sync()
        self.assertEqual(len(self.puts()), 1)
        self.assertIsNone(self.state()["problem"])

    def test_gone_owner_and_refused(self):
        route = "PUT /api/v1/graphs/%s/snapshot" % self.gid
        for answer, code, words in (
                (error(404, "not_found"), "gone", "gone from the hub"),
                (error(403, "forbidden"), "owner", "belongs to @ivan"),
                (error(400, "invalid"), "refused", "refused the snapshot (invalid)")):
            with self.subTest(code):
                state = self.state()
                state["problem"] = None
                hubstate.save_state(self.gid, state)
                self.fake.answer(route, answer)
                self.fm("start", "3")
                self.sync()
                self.assertEqual(self.state()["problem"]["code"], code)
                self.assertIsNone(self.state()["put"])
                _, out, _ = self.fm("show")
                self.assertIn(words, out)
                n = len(self.puts())
                self.fm("done", "3")
                self.sync()
                self.assertEqual(len(self.puts()), n, "stopped")

    def test_publish_after_the_graph_is_gone_makes_a_new_one(self):
        self.graph_hub.graphs.pop(self.gid)
        self.fm("start", "3")
        self.sync()
        self.publish()
        self.assertNotEqual(self.entry()["id"], self.gid)
        self.assertEqual(len(self.graph_hub.graphs), 1)

    def test_a_running_sync_holds_the_lock(self):
        lock = hubstate.Lock()
        self.assertTrue(lock.acquire())
        self.addCleanup(lock.release)
        self.fm("start", "3")
        self.sync()
        self.assertEqual(self.puts(), [])
        self.assertTrue(hubstate.sync_pending(self.folder), "left for the running sync")
        self.assertFalse(hubstate.Lock().acquire(wait=0.2))
        os.utime(str(lock.path), (time.time() - 300, time.time() - 300))
        self.sync()  # a lock left by a dead sync is taken over
        self.assertEqual(len(self.puts()), 1)

    def test_publish_keeps_the_request_when_the_sign_in_has_expired(self):
        self.fm("start", "3")
        creds = hubhome.load_credentials()
        hubhome.save_credentials(self.fake.url, None, creds["refresh_token"], None, 0)
        self.fake.answer("POST /api/v1/token", (400, {"error": {
            "code": "invalid_grant", "message": "m", "field": None, "details": None}}))
        code, _, err = run(["hub", "publish", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertIn("fm hub login", err)
        self.assertTrue(hubstate.sync_pending(self.folder))

    def test_an_unexpected_error_in_one_graph_does_not_stop_the_sync(self):
        self.fm("start", "3")
        with mock.patch.object(hubsync, "_sync_graph", side_effect=ValueError("boom")):
            self.sync()
        self.assertIn("sync failed: boom", self.state()["problem"]["message"])
        self.assertFalse(hubstate.in_backoff())
        self.fm("start", "4")
        self.sync()
        self.assertIsNone(self.state()["problem"])
        self.assertEqual(len(self.puts()), 1)

    def test_a_lock_taken_over_is_not_removed_by_its_old_holder(self):
        old = hubstate.Lock()
        self.assertTrue(old.acquire())
        os.utime(str(old.path), (time.time() - 300, time.time() - 300))
        new = hubstate.Lock()
        self.assertTrue(new.acquire())
        old.release()
        self.assertTrue(new.path.exists())
        new.release()
        self.assertFalse(new.path.exists())

    def test_an_error_in_the_sync_keeps_the_request(self):
        self.fm("start", "3")
        with mock.patch.object(hubstate, "save_state", side_effect=hubhome.HomeError("disk")):
            self.sync()
        self.assertTrue(hubstate.sync_pending(self.folder))
        self.assertIn("disk", hubstate.load_backoff()["error"])

    def test_the_background_sync_waits_out_the_pause(self):
        self.fake.answer("PUT /api/v1/graphs/%s/snapshot" % self.gid,
                         error(503, "unavailable"))
        self.fm("start", "3")
        slept = []

        def sleep(seconds):
            slept.append(seconds)
            back = hubstate.load_backoff()
            hubstate.save_backoff(dict(back, next_try=time.time() - 1))
        with mock.patch.object(hubsync, "_sleep", sleep):
            hubsync.run_sync(UA, wait=True)
        self.assertEqual(len(slept), 1)
        self.assertLessEqual(slept[0], 30)
        self.assertEqual(len(self.puts()), 2)
        self.assertEqual(self.state()["rev"], 2)
        self.assertFalse(hubstate.Lock("sleeper").path.exists())

    def test_a_second_sleeper_does_not_wait(self):
        sleeper = hubstate.Lock("sleeper")
        self.assertTrue(sleeper.acquire())
        self.addCleanup(sleeper.release)
        self.fake.answer("PUT /api/v1/graphs/%s/snapshot" % self.gid,
                         error(503, "unavailable"))
        self.fm("start", "3")
        with mock.patch.object(hubsync, "_sleep", side_effect=AssertionError("slept")):
            hubsync.run_sync(UA, wait=True)
        self.assertTrue(hubstate.in_backoff())  # so the sleeper branch was reached
        self.assertTrue(hubstate.marked())

    def test_the_full_host_name_is_remembered(self):
        path = hubstate.sync_dir() / "host.json"
        if path.exists():  # publish in setUp stored this machine's own name, if DNS has one
            path.unlink()
        name = hubprep.socket.gethostname()
        with mock.patch.object(hubprep, "_fqdn", lambda n: "box9.corp.example.com"):
            hubsync._context()
        self.assertEqual(json.loads(path.read_text(encoding="utf-8")),
                         {"name": name, "fqdns": ["box9.corp.example.com"]})
        for dns in ("box9", "box9.local", ""):  # off the VPN, then DNS does not answer
            with mock.patch.object(hubprep, "_fqdn", lambda n: dns):
                ctx = hubsync._context()
            self.assertIn("box9.corp.example.com", ctx["hosts"], dns)
        self.assertEqual(json.loads(path.read_text(encoding="utf-8"))["fqdns"],
                         ["box9.local", "box9.corp.example.com"])
        with mock.patch.object(hubprep, "_fqdn", lambda n: "box9.corp.example.com"):
            hubsync._context()  # seen again: first, so five other names do not push it out
        self.assertEqual(json.loads(path.read_text(encoding="utf-8"))["fqdns"],
                         ["box9.corp.example.com", "box9.local"])
        path.write_text(json.dumps({"name": "other", "fqdns": ["x.corp.example.com"]}),
                        encoding="utf-8")
        with mock.patch.object(hubprep, "_fqdn", lambda n: ""):
            ctx = hubsync._context()
        self.assertNotIn("x.corp.example.com", ctx["hosts"], "another machine's name")

    def test_signed_out_pauses(self):
        hubhome.delete_credentials()
        self.fm("start", "3")
        self.sync()
        self.assertIn("fm hub login", hubstate.load_backoff()["error"])
        self.assertTrue(hubstate.sync_pending(self.folder))

    def test_a_sign_in_after_the_pause_ends_it(self):
        creds = hubhome.load_credentials()
        hubhome.delete_credentials()
        self.fm("start", "3")
        self.sync()
        back = hubstate.load_backoff()
        self.assertEqual(back["kind"], "signed_out")
        self.assertTrue(hubstate.in_backoff())
        self.assertIn("sync: paused until", run(["hub", "status"])[1])
        # another fm signs in (or refreshes the tokens) after the pause was written
        hubhome.save_credentials(self.fake.url, creds.get("user"), creds["refresh_token"],
                                 creds["access_token"], creds["access_expires_at"])
        later = os.stat(str(hubstate.sync_dir() / "backoff.json")).st_mtime + 5
        os.utime(str(hubhome.credentials_path()), (later, later))
        self.assertFalse(hubstate.in_backoff())
        self.assertNotIn("sync: paused", run(["hub", "status"])[1])
        self.sync()
        self.assertEqual(len(self.puts()), 1)
        self.assertEqual(hubstate.load_backoff(), {})

    def test_a_pause_from_an_older_fm_is_known_by_its_message(self):
        # fm 2.0 writes no "kind"; a session still running it may pause every session
        hubstate.save_backoff({"failures": 1, "since": hubstate.now_iso(),
                               "error": "your sign-in has expired or was revoked; "
                                        "run: fm hub login",
                               "next_try": time.time() + 1800})
        self.assertTrue(hubstate.in_backoff(), "credentials written before the pause")
        later = os.stat(str(hubstate.sync_dir() / "backoff.json")).st_mtime + 5
        os.utime(str(hubhome.credentials_path()), (later, later))
        self.assertFalse(hubstate.in_backoff())

    def test_newer_credentials_do_not_end_other_pauses(self):
        hubstate.save_backoff({"failures": 1, "since": hubstate.now_iso(),
                               "error": "the hub is unreachable", "next_try": time.time() + 60})
        later = os.stat(str(hubstate.sync_dir() / "backoff.json")).st_mtime + 5
        os.utime(str(hubhome.credentials_path()), (later, later))
        self.assertTrue(hubstate.in_backoff())

    def test_a_graph_published_on_another_hub_is_left_alone(self):
        hubhome.save_config({"hub": "https://other.example.com"})
        self.fm("start", "3")
        self.sync()
        self.assertEqual(self.puts(), [])
        code, _, err = run(["hub", "publish", str(self.folder)])
        self.assertEqual(code, 1)
        self.assertIn("fm hub unpublish K-1", err)

    def test_a_damaged_state_file_starts_over_from_the_hub(self):
        (hubstate.state_dir(self.gid) / "cursor.json").write_text("{", encoding="utf-8")
        self.fm("start", "3")
        self.sync()  # base_rev 0: the hub answers 409, which stops the graph
        self.assertEqual(self.state()["problem"]["code"], "conflict")
        self.publish("--overwrite")
        self.assertIsNone(self.state()["problem"])


class SubgraphSyncTests(SyncTestCase):
    """Items linked to graphs on the hub follow them in `fm hub sync`, before the snapshot."""
    CHILD = "c00000000001"

    def hub_graph(self, gid: str, statuses: list, title: str = "Payments retry") -> dict:
        g = {"rev": 1, "owner": "maria", "snapshot": {
            "version": 1, "lang": "en", "task": {"key": "T-2", "title": title},
            "stages": ["plan", "code"],
            "items": [{"id": "A%d" % n, "title": "x", "stage": -1 if s == "todo" else 0,
                       "status": s} for n, s in enumerate(statuses, 1)]}}
        self.graph_hub.graphs[gid] = g
        return g

    def sibling(self, name: str = "SIB", key: str | None = None) -> Path:
        graph = helpers.make_graph()
        graph["task"]["key"] = key or name
        folder = self.folder.parent / name
        folder.mkdir()
        (folder / store.FILE).write_bytes(model.dump(graph).encode("utf-8"))
        return folder

    def hub_item(self, gid: str, n: int = 2) -> dict:
        return self.graph_hub.graphs[gid]["snapshot"]["items"][n]

    def test_a_hub_subgraph_moves_its_item_before_the_snapshot_goes(self):
        child = self.hub_graph(self.CHILD, ["done", "doing"])
        self.assertEqual(self.fm("sub", "3", self.CHILD)[0], 0)
        self.publish()
        gid = self.entry()["id"]
        self.assertEqual(store.load(self.folder)["items"][2]["status"], "doing",
                         "publish follows the link first")
        self.assertEqual((self.hub_item(gid)["status"], self.hub_item(gid)["sub"]),
                         ("doing", self.CHILD))
        child["snapshot"]["items"][1]["status"] = "done"
        child["rev"] += 1
        hubstate.mark(self.folder)
        self.fake.requests.clear()
        self.sync()
        graph = store.load(self.folder)
        item = graph["items"][2]
        self.assertEqual(item["status"], "done")
        self.assertEqual(item["stage"], len(graph["stages"]) - 1)
        self.assertEqual(item["sub"]["stage_before"], -1)
        self.assertIn("3: done ← subgraph Payments retry", graph["history"][-1]["msg"])
        self.assertEqual(self.hub_item(gid)["status"], "done", "the snapshot carries it")
        routes = self.fake.routes()
        self.assertEqual(routes.count("GET /api/v1/graphs/%s/subgraphs" % gid), 1)
        self.assertNotIn("GET /api/v1/graphs/%s/snapshot" % self.CHILD, routes)
        self.assertEqual(len(self.puts()), 1, "one snapshot, with the new status")
        self.assertFalse(hubstate.sync_pending(self.folder))
        _, out, _ = self.fm("show")
        self.assertIn("3 ▸ subgraph Payments retry: 2 of 2", out)
        self.fake.requests.clear()
        hubstate.mark(self.folder)
        self.sync()
        self.assertEqual(self.puts(), [], "nothing moved: nothing written or sent")

    def test_a_subgraph_the_hub_does_not_have_keeps_the_status(self):
        # linked while the hub could not say (it would refuse a graph it does not have)
        self.fake.answer("GET /api/v1/graphs/zz9q4m1x0c2b", error(503, "unavailable"))
        self.assertEqual(self.fm("sub", "3", "zz9q4m1x0c2b")[0], 0)
        self.publish()
        hubstate.mark(self.folder)
        self.sync()
        self.assertEqual(store.load(self.folder)["items"][2]["status"], "todo")
        _, out, _ = self.fm("show")
        self.assertIn("3 ▸ subgraph zz9q4m1x0c2b: unavailable since ", out)
        self.hub_graph("zz9q4m1x0c2b", ["review"])
        hubstate.mark(self.folder)
        self.sync()
        self.assertEqual(store.load(self.folder)["items"][2]["status"], "review")
        _, out, _ = self.fm("show")
        self.assertNotIn("unavailable", out)

    def test_a_local_subgraph_goes_to_the_hub_once_published(self):
        sib = self.sibling()
        self.assertEqual(self.fm("sub", "3", "SIB")[0], 0)
        self.publish()
        gid = self.entry()["id"]
        self.assertNotIn("sub", self.hub_item(gid))
        _, out, _ = self.fm("show")
        self.assertIn("3 ▸ subgraph SIB: 1 of 4 · waiting: 1 · subgraph not published", out)
        code, _, err = run(["hub", "publish", str(sib)])
        self.assertEqual((code, err), (0, ""))
        sib_id = hubstate.find(hubstate.load_registry(), sib)["id"]
        self.assertTrue(hubstate.sync_pending(self.folder), "its parent is asked to sync")
        self.sync()
        self.assertEqual(store.load(self.folder)["items"][2]["sub"],
                         {"task": "SIB", "hub": sib_id})
        self.assertEqual(self.hub_item(gid)["sub"], sib_id)
        _, out, _ = self.fm("show")
        self.assertNotIn("not published", out)

    def test_a_stale_hub_id_of_a_local_subgraph_is_replaced(self):
        sib = self.sibling()
        self.assertEqual(self.fm("sub", "3", "SIB")[0], 0)
        self.publish()
        self.assertEqual(run(["hub", "publish", str(sib)])[0], 0)
        old_id = hubstate.find(hubstate.load_registry(), sib)["id"]
        self.sync()
        self.assertEqual(store.load(self.folder)["items"][2]["sub"]["hub"], old_id)
        # SIB is unpublished and published again: a new graph on the hub
        code, _, err = run(["hub", "unpublish", str(sib), "--delete"])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(run(["hub", "publish", str(sib)])[0], 0)
        new_id = hubstate.find(hubstate.load_registry(), sib)["id"]
        self.assertNotEqual(new_id, old_id)
        hubstate.mark(self.folder)
        self.sync()
        graph = store.load(self.folder)
        self.assertEqual(graph["items"][2]["sub"], {"task": "SIB", "hub": new_id})
        self.assertEqual(self.hub_item(self.entry()["id"])["sub"], new_id)
        msg = graph["history"][-1]["msg"]
        self.assertIn("3: subgraph → hub %s" % new_id, msg)
        self.assertNotIn("SIB", msg)

    def test_no_folder_name_reaches_the_hub(self):
        sib = self.sibling("PAY-FOLDER", key="T-9")
        self.assertEqual(self.fm("sub", "3", "PAY-FOLDER")[0], 0)
        self.publish()
        graph = store.load(sib)
        for it in graph["items"]:
            it["status"] = "done"
        (sib / store.FILE).write_bytes(model.dump(graph).encode("utf-8"))
        self.fm("show")  # the local link moves item 3: a write, and a sync
        self.sync()
        self.assertEqual(self.hub_item(self.entry()["id"])["status"], "done")
        code, _, err = run(["hub", "publish", str(sib)])
        self.assertEqual((code, err), (0, ""))
        self.sync()  # the hub id is written back and sent
        sib_id = hubstate.find(hubstate.load_registry(), sib)["id"]
        self.assertEqual(self.hub_item(self.entry()["id"])["sub"], sib_id)
        sent = [r["body"] for r in self.fake.requests if r["body"] is not None
                and r["route"].split()[0] in ("PUT", "POST")]
        self.assertGreaterEqual(len(sent), 4)
        self.assertNotIn("PAY-FOLDER", json.dumps(sent, ensure_ascii=False))
        self.assertIn("3: subgraph → hub %s" % sib_id,
                      store.load(self.folder)["history"][-1]["msg"])

    def test_a_graph_never_published_says_when_its_hub_links_move(self):
        self.hub_graph(self.CHILD, ["doing"])
        self.fm("sub", "3", self.CHILD)
        _, out, _ = self.fm("show")
        self.assertIn("3 ▸ subgraph %s: the status updates once this graph is published" % self.CHILD,
                      out)
        self.publish()
        _, out, _ = self.fm("show")
        self.assertNotIn("once this graph is published", out)

    def test_a_local_link_wins_over_the_hub(self):
        sib = self.sibling()
        run(["hub", "publish", str(sib)])
        sib_id = hubstate.find(hubstate.load_registry(), sib)["id"]
        for it in self.graph_hub.graphs[sib_id]["snapshot"]["items"]:
            it["status"] = "done"  # an older or other copy on the hub
        self.fm("sub", "3", "SIB")
        self.publish()
        hubstate.mark(self.folder)
        self.sync()
        item = store.load(self.folder)["items"][2]
        self.assertEqual((item["status"], item["sub"]), ("doing", {"task": "SIB", "hub": sib_id}))
        self.assertEqual(self.hub_item(self.entry()["id"])["status"], "doing")

    def old_hub(self, gid: str) -> None:
        self.fake.answer("PUT /api/v1/graphs/%s/snapshot" % gid, (400, {"error": {
            "code": "unknown_field", "message": "the hub does not know this field",
            "field": "snapshot.items[2].sub", "details": None}}))

    def test_an_old_hub_stops_the_graph_until_the_hub_or_the_plugin_changes(self):
        self.hub_graph(self.CHILD, ["doing"])
        self.publish()
        gid = self.entry()["id"]
        self.old_hub(gid)
        self.fm("sub", "3", self.CHILD)
        self.sync()
        self.assertEqual(self.state()["problem"]["code"], "old_hub")
        self.assertIsNone(self.state()["put"])
        self.assertIn("the hub is older than this plugin", run(["hub", "status"])[1])
        shown = self.fm("show")[1]
        self.assertIn("the hub is older than this plugin", shown)
        self.assertIn("Update the hub", shown)  # and how the stop clears
        self.assertNotRegex(shown, "[а-яё]")  # problem messages are English, like the others
        n = len(self.puts())
        self.fm("set", "3", "summary=again")
        self.sync()
        self.sync()
        self.assertEqual(len(self.puts()), n, "the same hub and plugin: not sent again")
        self.assertFalse(hubstate.in_backoff())
        hubstate.mark(self.folder)
        hubsync.run_sync("flagman-fm/9.9.9")  # a new plugin tries again
        self.assertEqual(len(self.puts()), n + 1)
        self.assertIsNone(self.state()["problem"])
        self.assertEqual(self.hub_item(gid)["sub"], self.CHILD)

        self.old_hub(gid)
        self.fm("set", "3", "summary=once more")
        self.sync()
        self.assertEqual(self.state()["problem"]["code"], "old_hub")
        info = dict(load_info(), hub_version="2.0.1")
        self.fake.answer("GET /api/v1/info", (200, info))
        self.fm("set", "3", "summary=the hub was updated")
        self.sync()
        self.assertEqual(len(self.puts()), n + 3)
        self.assertIsNone(self.state()["problem"])


class FrameTests(SyncTestCase):
    """Frames of groups go only to a hub that names them in `features`."""

    def setUp(self):
        super().setUp()
        self.assertEqual(self.fm("group", "H", "title=Next", "after=G")[0], 0)

    def infos(self) -> int:
        return sum(r["route"] == "GET /api/v1/info" for r in self.fake.requests)

    def old_hub(self) -> None:
        self.fake.answer("GET /api/v1/info", (200, dict(load_info(), features=["item_moves"])))

    def frames(self) -> list:
        groups = self.graph_hub.graphs[self.entry()["id"]]["snapshot"]["groups"]
        return [(g["id"], g.get("frame"), g.get("after")) for g in groups]

    def said(self) -> list:
        return ["does not show the frames" in text for text in
                (self.fm("show")[1], run(["hub", "status"])[1])]

    def test_a_hub_that_knows_frames_gets_them(self):
        self.publish()
        self.assertEqual(self.frames(), [("G", 1, None), ("H", 1, ["G"])])
        self.assertEqual(self.said(), [False, False])
        asked, sent = self.infos(), len(self.puts())
        hubstate.mark(self.folder)
        self.sync()
        self.assertEqual((self.infos(), len(self.puts())), (asked, sent), "nothing new")

    def test_an_older_hub_gets_the_graph_without_frames_until_it_is_updated(self):
        self.old_hub()
        self.publish()
        self.assertEqual(self.frames(), [("G", None, None), ("H", None, None)])
        self.assertEqual(self.said(), [True, True])
        self.old_hub()
        self.fm("start", "3")
        self.sync()
        self.assertEqual(self.graph_hub.graphs[self.entry()["id"]]["snapshot"]["items"][2]["status"],
                         "doing", "the graph stays in sync")
        self.assertIsNone(self.state()["problem"])
        sent = len(self.puts())
        self.old_hub()
        hubstate.mark(self.folder, "pull")
        self.sync()
        self.assertEqual(len(self.puts()), sent, "nothing new")
        self.assertEqual(self.said(), [True, True])
        hubstate.mark(self.folder, "pull")  # any later sync finds the updated hub
        self.sync()
        self.assertEqual(self.frames(), [("G", 1, None), ("H", 1, ["G"])])
        self.assertEqual(self.said(), [False, False])
        self.assertEqual([g.get("frame") for g in store.load(self.folder)["groups"]], [1, 1])

    def test_an_unreachable_hub_is_asked_again(self):
        self.publish()
        self.fake.answer("GET /api/v1/info", error(503, "unavailable"))
        self.fm("start", "3")
        self.sync()
        self.assertTrue(hubstate.in_backoff())
        self.assertIsNone(self.state()["put"])
        hubstate.save_backoff(None)
        self.sync()
        self.assertEqual(self.frames(), [("G", 1, None), ("H", 1, ["G"])])

    def test_a_graph_without_frames_asks_nothing(self):
        self.fm("group", "H", "after=", "frame=off")
        self.fm("group", "G", "frame=off")
        self.publish()
        self.fm("start", "3")
        self.sync()
        self.assertEqual(self.infos(), 0)


class SubTargetCheckTests(SyncTestCase):
    """`fm sub` asks the hub once whether a hub graph exists, and refuses this graph itself."""

    def gets(self, gid: str) -> list:
        return [r for r in self.fake.requests if r["route"] == "GET /api/v1/graphs/%s" % gid]

    def sub(self):
        return store.load(self.folder)["items"][2].get("sub")

    def test_a_graph_the_hub_has_is_linked(self):
        self.graph_hub.graphs["abc123"] = {"rev": 1, "owner": "maria", "snapshot": {}}
        code, _, err = self.fm("sub", "3", self.fake.url + "/g/abc123")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.sub(), {"hub": "abc123"})
        self.assertEqual(len(self.gets("abc123")), 1)

    def test_a_graph_the_hub_does_not_have_is_refused(self):
        before = (self.folder / store.FILE).read_bytes()
        code, _, err = self.fm("sub", "3", "abc123")
        self.assertEqual(code, 1)
        self.assertIn("the hub has no graph abc123; check the id or link", err)
        self.assertEqual((self.folder / store.FILE).read_bytes(), before)

    def test_a_hub_that_cannot_answer_only_warns(self):
        self.fake.answer("GET /api/v1/graphs/abc123", error(503, "unavailable"))
        code, _, err = self.fm("sub", "3", "abc123")
        self.assertEqual(code, 0)
        self.assertIn("warning: could not check graph abc123 on the hub", err)
        self.assertEqual(self.sub(), {"hub": "abc123"})

    def test_an_unreachable_hub_only_warns(self):
        config = hubhome.load_config()
        config["hub"] = "http://127.0.0.1:9"  # nothing listens there
        hubhome.save_config(config)
        hubhome.save_credentials(config["hub"], {"id": "u_1", "login": "ivan", "name": None},
                                 TOKENS[1], TOKENS[0], time.time() + 3000)
        code, _, err = self.fm("sub", "3", "abc123")
        self.assertEqual(code, 0)
        self.assertIn("warning: could not check graph abc123 on the hub", err)
        self.assertEqual(self.sub(), {"hub": "abc123"})

    def test_in_a_sandbox_the_warning_says_how_to_check(self):
        self.fake.answer("GET /api/v1/graphs/abc123", error(503, "unavailable"))
        quiet = {k: "" for k in ("CODEX_SANDBOX_NETWORK_DISABLED", "CODEX_SANDBOX")}
        with mock.patch.dict(os.environ, quiet):
            code, _, err = self.fm("sub", "3", "abc123")
        self.assertEqual(code, 0)
        self.assertIn("warning: could not check graph abc123 on the hub", err)
        self.assertNotIn(sandbox.HUB_HINT, err)
        self.fm("sub", "3", "-")
        self.fake.answer("GET /api/v1/graphs/abc123", error(503, "unavailable"))
        with mock.patch.dict(os.environ, CODEX_SANDBOX_NETWORK_DISABLED="1"):
            code, _, err = self.fm("sub", "3", "abc123")
        self.assertEqual(code, 0)
        self.assertIn("warning: could not check graph abc123 on the hub", err)
        self.assertIn(sandbox.HUB_HINT, err)

    def test_hub_files_closed_to_a_sandbox_say_the_link_is_unchecked(self):
        with mock.patch.object(store, "hub_on", return_value=False), \
                mock.patch.object(store, "hub_hidden", return_value=True):
            code, _, err = self.fm("sub", "3", "abc123")
        self.assertEqual(code, 0)
        self.assertIn("could not check graph abc123 on the hub (its settings are not "
                      "readable here)", err)
        self.assertEqual(self.sub(), {"hub": "abc123"})
        self.assertEqual(self.gets("abc123"), [])

    def test_not_signed_in_links_without_asking(self):
        hubhome.credentials_path().unlink()
        code, _, err = self.fm("sub", "3", "abc123")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.gets("abc123"), [])

    def test_the_graph_itself_is_refused_offline(self):
        self.publish()
        gid = self.entry()["id"]
        self.fake.requests.clear()
        for target in (gid, self.fake.url + "/g/" + gid):
            code, _, err = self.fm("sub", "3", target)
            self.assertEqual(code, 1, target)
            self.assertIn("cannot link to its own graph", err)
        self.assertEqual(self.gets(gid), [])
        self.assertIsNone(self.sub())

    def test_a_sibling_folder_is_not_asked_about(self):
        folder = self.folder.parent / "SIB"
        folder.mkdir()
        (folder / store.FILE).write_bytes(model.dump(helpers.make_graph()).encode("utf-8"))
        code, _, err = self.fm("sub", "3", "SIB")
        self.assertEqual((code, err), (0, ""))
        self.assertFalse([r for r in self.fake.requests if r["route"].startswith("GET /api/v1/graphs/")])


class HubAddressOnPageTests(SyncTestCase):
    """The hub address reaches the local page through the page copy, never the graph file:
    the task folder may be kept in git and opened on machines with another hub or none."""

    def raw(self) -> str:
        return (self.folder / "taskgraph.js").read_text(encoding="utf-8")

    def page(self) -> str:
        return (self.folder / "taskgraph.html").read_text(encoding="utf-8")

    def test_the_graph_file_never_holds_the_hub_address(self):
        base = self.fake.url.rstrip("/")
        self.graph_hub.graphs["abc123"] = {"rev": 1, "owner": "maria", "snapshot": {}}
        code, _, err = self.fm("sub", "3", "abc123")
        self.assertEqual((code, err), (0, ""))
        self.assertNotIn(base, self.raw())
        self.assertNotIn("hub", {k for k in model.parse(self.raw())})
        code, _, err = self.fm("open", "--no-browser")
        self.assertEqual((code, err), (0, ""))
        self.assertIn('<meta name="flagman-hub" content="%s">' % base, self.page())
        self.assertNotIn(base, self.raw())

    def test_a_key_left_by_an_older_build_goes_on_the_next_write(self):
        g = model.parse(self.raw())
        g["hub"] = "https://hub.example.com"
        (self.folder / "taskgraph.js").write_bytes(model.dump(g).encode("utf-8"))
        code, _, err = self.fm("set", "3", "summary=x")
        self.assertEqual((code, err), (0, ""))
        self.assertNotIn("hub.example.com", self.raw())

    def test_the_page_copy_follows_the_config(self):
        code, _, err = self.fm("open", "--no-browser")
        self.assertEqual((code, err), (0, ""))
        config = hubhome.load_config()
        config["hub"] = "https://other.example.com/"
        hubhome.save_config(config)
        self.fm("set", "3", "summary=x")  # any write refreshes a page copy that is out of date
        self.assertIn('content="https://other.example.com"', self.page())
        config["hub"] = "javascript:alert(1)"
        hubhome.save_config(config)
        self.fm("set", "3", "summary=y")
        self.assertIn('<meta name="flagman-hub" content="">', self.page())

    def test_the_address_is_not_sent_to_the_hub(self):
        g = helpers.make_graph()
        g["hub"] = "https://hub.example.com"
        self.assertNotIn("hub", hubprep.prepare(g, hubprep.local_context()))


class HubOffTests(HubTestCase):
    def test_writes_with_the_hub_off_touch_nothing(self):
        folder = helpers.make_task(self.tmp / "work", helpers.make_graph())
        with mock.patch.object(hubstate, "spawn") as spawn:
            self.assertEqual(run([str(folder), "start", "3"])[0], 0)
        spawn.assert_not_called()
        self.assertFalse((self.home / ".flagman").exists())

    def test_hub_on_agrees_with_hubhome(self):
        self.assertFalse(store.hub_on())
        hubhome.save_config({"hub": "https://h"})
        self.assertTrue(store.hub_on())
        self.assertEqual(store.hub_on(), hubhome.hub_enabled())

    def test_a_write_to_a_graph_that_is_not_published_starts_nothing(self):
        hubhome.save_config({"hub": "https://h"})
        folder = helpers.make_task(self.tmp / "work", helpers.make_graph())
        with mock.patch.object(hubstate, "spawn") as spawn:
            self.assertEqual(run([str(folder), "start", "3"])[0], 0)
        spawn.assert_not_called()

    def test_a_failing_spawn_does_not_fail_the_write(self):
        hubhome.save_config({"hub": "https://h"})
        folder = helpers.make_task(self.tmp / "work", helpers.make_graph())
        hubstate.save_registry([{"folder": str(folder), "hub": "https://h", "id": "abc",
                                 "url": "https://h/g/abc", "create": None}])
        with mock.patch.object(hubstate, "spawn", side_effect=OSError("no")):
            code, out, err = run([str(folder), "start", "3"])
        self.assertEqual((code, err), (0, ""))

    def test_status_with_the_hub_off(self):
        code, out, _ = run(["hub", "status"])
        self.assertEqual(code, 0)
        self.assertIn("the hub is off", out)


class BackgroundTests(HubTestCase):
    """The real detached process: a write returns at once and the hub gets the snapshot."""

    def test_a_write_reaches_the_hub_in_the_background(self):
        fake = self.hub()
        graph_hub = GraphHub(fake)
        hubhome.save_config({"hub": fake.url})
        hubhome.save_credentials(fake.url, None, TOKENS[1], TOKENS[0], time.time() + 3000)
        folder = helpers.make_task(self.tmp / "work", helpers.make_graph())
        with mock.patch.object(hubstate, "spawn"):
            self.assertEqual(run(["hub", "publish", str(folder)])[0], 0)
        gid = next(iter(graph_hub.graphs))

        def let_the_sync_finish():  # before the temporary home goes, also when this fails
            end = time.monotonic() + 30
            while time.monotonic() < end and (hubstate.Lock().path.exists()
                                              or hubstate.Lock("sleeper").path.exists()):
                time.sleep(0.1)
            time.sleep(0.5)  # the process ends a moment after it lets go
        self.addCleanup(let_the_sync_finish)
        start = time.monotonic()
        self.assertEqual(run([str(folder), "start", "3"])[0], 0)
        self.assertLess(time.monotonic() - start, 3.0)
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline and graph_hub.graphs[gid]["rev"] < 2:
            time.sleep(0.1)
        self.assertEqual(graph_hub.graphs[gid]["rev"], 2)
        self.assertEqual(graph_hub.graphs[gid]["snapshot"]["items"][2]["status"], "doing")


class PrepareTests(unittest.TestCase):
    def test_the_allow_list_is_a_copy_of_the_fixture(self):
        self.assertEqual(hubprep.FIELDS_FILE.read_bytes(),
                         (FIXTURES / "snapshot-fields.json").read_bytes())

    def test_prepare_gives_the_sent_snapshot(self):
        for name in ("prepare-full.json", "prepare-minimal.json"):
            case = load("snapshot/" + name)
            with self.subTest(name):
                self.assertEqual(hubprep.prepare(case["local"], case["context"]), case["sent"])

    def test_only_the_hub_id_of_a_subgraph_is_sent(self):
        g = helpers.make_graph()
        g["items"][0]["sub"] = {"hub": "abc123", "stage_before": 2}
        g["items"][1]["sub"] = {"task": "SIB"}
        g["items"][2]["sub"] = {"task": "SIB", "hub": "def456"}
        snap = hubprep.prepare(g, hubprep.local_context())
        self.assertEqual([it.get("sub") for it in snap["items"]],
                         ["abc123", None, "def456", None])
        self.assertNotIn("SIB", json.dumps(snap))
        self.assertEqual(g["items"][0]["sub"], {"hub": "abc123", "stage_before": 2},
                         "the local graph is left as it was")

    def test_prepare_refuses(self):
        for case in load("snapshot/refused.json"):
            with self.subTest(case["name"]):
                with self.assertRaises(hubprep.PrepareError) as cm:
                    hubprep.prepare(case["local"], case["context"])
                self.assertEqual((cm.exception.code, cm.exception.field),
                                 (case["error"]["code"], case["error"]["field"]))

    def test_the_size_limit_counts_the_put_body(self):
        items = [{"id": "A%d" % n, "stage": -1, "status": "todo", "summary": "s" * 3990}
                 for n in range(250)]
        local = {"version": 1, "lang": "en", "stages": ["a", "b"], "items": items}
        body = len(hubprep.encode({"snapshot": hubprep.prepare(local, {})}))
        self.assertLess(body, hubprep.SNAPSHOT_BYTES)
        with self.assertRaises(hubprep.PrepareError) as cm:
            more = [dict(it, id="B" + it["id"]) for it in items]
            hubprep.prepare(dict(local, items=items + more), {})
        self.assertEqual(cm.exception.code, "too_large")

    def test_secrets_are_found_in_every_kind_of_field(self):
        cases = [
            ("task.title", lambda g: g["task"].update(title="x " + GITHUB)),
            ("items[0].id", lambda g: g["items"][0].update(id="fmh_rt_" + "a" * 20)),
            ("items[1].links[0].href", lambda g: g["items"][1].update(
                links=[{"label": "l", "href": "https://h.example.com/?k=" + GITHUB}])),
            ("items[1].details[0]", lambda g: g["items"][1].update(
                details=["-----BEGIN OPENSSH PRIVATE KEY-----"])),
            ("stages[1]", lambda g: g["stages"].__setitem__(1, "AKIA" + "ABCDEFGHIJKLMNOP")),
            ("sessions[0].note", lambda g: g["sessions"][0].update(
                note="Server=db;User Id=sa;Password=hunter22;")),
        ]
        for field, change in cases:
            with self.subTest(field):
                graph = helpers.make_graph()
                change(graph)
                with self.assertRaises(hubprep.PrepareError) as cm:
                    hubprep.prepare(graph, {})
                self.assertEqual((cm.exception.code, cm.exception.field), ("secret", field))

    def test_a_secret_split_by_the_cut_is_still_found(self):
        graph = helpers.make_graph()
        graph["items"][0]["summary"] = "x" * 3990 + " " + GITHUB  # past the 4000 limit
        with self.assertRaises(hubprep.PrepareError):
            hubprep.prepare(graph, {})

    def test_patterns(self):
        found = {
            "a Flagman hub token": "fmh_at_EXAMPLEnotARealToken000",
            "a GitHub token": "github_pat_" + "a1" * 20,
            "a GitLab token": "glpat-" + "x" * 20,
            "an AWS access key": "AKIA" + "IOSFODNN7EXAMPLE",
            "an AWS secret key": "aws_secret_access_key = " + "wJalrXUtnFEMI/K7MDENG"
                                 + "/bPxRfiCYEXAMPLEKEY",
            "a Slack token": "xoxb-1234567890-abcdefghij",
            "a Slack webhook": "https://hooks.slack.com/services/T000/B000/XXXXXXXXXXXXXXXX",
            "a Google API key": "AIza" + "S" * 35,
            "a private key": "-----BEGIN RSA PRIVATE KEY-----",
            "a password in a URL": "postgres://app:s3cret@db.internal:5432/app",
            "a password in a connection string": "Host=db;Password=s3cret;",
            "a JSON Web Token": "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.abcdefghijk",
            "an authorization header": "Authorization: Bearer abcdefghijklmnop",
        }
        for name, text in found.items():
            with self.subTest(name):
                self.assertEqual(hubprep.scan("see " + text + " here"), name)
        for text in ("ghp_short", "fix the password reset form", "https://example.com/a:b@c",
                     "AKIA is a prefix", "Password=", "set pwd = ?", "glpat-", "sk-learn",
                     "-----BEGIN CERTIFICATE-----", "C:\\Users\\dev\\repo", "fmh_"):
            with self.subTest(text):
                self.assertIsNone(hubprep.scan(text))

    def test_local_names_are_replaced_with_this_machines(self):
        ctx = hubprep.local_context()
        graph = helpers.make_graph()
        graph["items"][0]["summary"] = "logs in %s" % os.path.join(ctx["home"], "x.log")
        sent = hubprep.prepare(graph, ctx)
        self.assertNotIn(ctx["home"], json.dumps(sent, ensure_ascii=False))
        self.assertTrue(sent["items"][0]["summary"].startswith("logs in ~"))

    def test_a_slow_dns_does_not_hold_the_sync(self):
        release = __import__("threading").Event()

        def slow():
            release.wait(10)
            return "late.example.com"
        with mock.patch.object(hubprep.socket, "getfqdn", slow), \
                mock.patch.object(hubprep, "FQDN_WAIT", 0.2):
            start = time.monotonic()
            self.assertEqual(hubprep._fqdn("box-slow-test"), "")
            self.assertEqual(hubprep._fqdn("box-slow-test"), "", "waits only once")
            self.assertLess(time.monotonic() - start, 1)
            release.set()
            hubprep._ASKING["box-slow-test"].join(5)
        self.assertEqual(hubprep._fqdn("box-slow-test"), "late.example.com", "a late answer is kept")

    def test_the_remembered_full_name_is_always_replaced(self):
        for dns in ("", "box9"):  # timed out, or failed fast with the short name
            with self.subTest(dns=dns), mock.patch.object(hubprep, "_fqdn", lambda n: dns):
                ctx = hubprep.local_context(("box9.corp.example.com",))
                self.assertIn("box9.corp.example.com", ctx["hosts"])
                self.assertEqual(ctx["fqdn"], "")

    def test_content_hash(self):
        a = {"version": 1, "task": {"key": "K", "due": None}, "stages": ["a", "b"]}
        b = {"stages": ["a", "b"], "task": {"key": "K"}, "version": 1}
        self.assertEqual(hubprep.content_hash(a), hubprep.content_hash(b))
        self.assertNotEqual(hubprep.content_hash(a),
                            hubprep.content_hash(dict(b, stages=["b", "a"])))

    def test_entry_body(self):
        self.assertEqual(hubprep.prepare_entry_body("a\r\nb", {}), "a\nb")
        with self.assertRaises(hubprep.PrepareError):
            hubprep.prepare_entry_body("x" * 4097, {})
        with self.assertRaises(hubprep.PrepareError) as cm:
            hubprep.prepare_entry_body("token " + GITHUB, {})
        self.assertEqual(cm.exception.code, "secret")


class ClientTests(unittest.TestCase):
    def test_retry_after(self):
        self.assertEqual(hubclient._retry_after("120"), 120)
        self.assertIsNone(hubclient._retry_after("Wed, 21 Oct 2015 07:28:00 GMT"))
        self.assertIsNone(hubclient._retry_after(None))

    def test_cli_and_hubcli_list_the_same_commands(self):
        from taskgraph import hubcli
        self.assertEqual(cli.HUB_GRAPH_COMMANDS, hubcli.GRAPH_COMMANDS)


if __name__ == "__main__":
    unittest.main()
