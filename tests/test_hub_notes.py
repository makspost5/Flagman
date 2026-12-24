"""Tests for notes to the hub journal (issue #67): `fm TASK note`, drafts under the
agent-confirm policy, the secret scanner and the length limit before a note is stored, and
the background sync sending queued notes with their Idempotency-Key."""
from __future__ import annotations

import json
import time
from unittest import mock

from tests.fakehub import error
from tests.test_hub_client import run
from tests.test_hub_journal import JournalHub, JournalTestCase
from tests.test_hub_sync import GITHUB
from taskgraph import hubhome, hubnotes, hubstate


class NotesHub(JournalHub):
    """JournalHub that takes entries from fm as the protocol says."""

    def __init__(self, fake) -> None:
        super().__init__(fake)
        self.keys_seen: dict = {}
        fake.handle("POST", r"/api/v1/graphs/([a-z0-9]+)/entries", self.post)

    def post(self, handler, body, m):
        gid = m.group(1)
        if gid not in self.graphs:
            return error(404, "not_found")
        key = handler.headers.get("Idempotency-Key")
        if key in self.keys_seen:
            return 201, self.keys_seen[key]
        items = {it["id"] for it in self.graphs[gid]["snapshot"].get("items") or []}
        if body.get("item") is not None and body["item"] not in items:
            return 400, {"error": {"code": "invalid", "message": "no such item",
                                   "field": "item", "details": None}}
        e = self.write(gid, body.get("item"), body["kind"], body["body"], via="agent",
                       login="ivan", uid="u_1")
        self.keys_seen[key] = e
        return 201, e


class NotesTestCase(JournalTestCase):
    def setUp(self):
        super().setUp()
        self.fake.handlers.clear()
        old = self.graph_hub
        self.graph_hub = NotesHub(self.fake)
        self.graph_hub.graphs, self.graph_hub.keys = old.graphs, old.keys
        self.graph_hub.journal, self.graph_hub.waits = old.journal, old.waits
        self.spawned.clear()

    def policy(self, value: str) -> None:
        config = hubhome.load_config()
        config["notes"] = value
        hubhome.save_config(config)

    def posts(self) -> list:
        return [r for r in self.fake.requests if r["route"].startswith("POST")
                and r["route"].endswith("/entries")]

    def drafts(self) -> list:
        return hubnotes.load_drafts(self.gid)["drafts"]

    def outbox(self) -> list:
        return hubnotes.load_outbox(self.gid)

    def hub_status(self, iid: str) -> str:
        items = self.graph_hub.graphs[self.gid]["snapshot"]["items"]
        return next(it["status"] for it in items if it["id"] == iid)


class DraftTests(NotesTestCase):
    def test_by_default_a_note_is_a_draft_and_nothing_reaches_the_hub(self):
        code, out, err = self.fm("note", "2", "decision", "keep the old retry policy;",
                                 "the new one waits")
        self.assertEqual((code, err), (0, ""))
        self.assertIn("draft 1, decision about 2, NOT sent", out)
        self.assertIn("    | keep the old retry policy; the new one waits", out)
        self.assertIn("fm K-1 note confirm 1", out)
        self.assertEqual(self.spawned, [], "a draft starts no sync")
        hubstate.mark(self.folder)
        self.sync()
        self.assertEqual(self.posts(), [])
        self.assertEqual(self.outbox(), [])
        _, out, _ = self.fm("show")
        self.assertIn("draft 1, decision about 2, not sent:", out)
        _, out, _ = self.fm("show", "3")
        self.assertNotIn("draft 1", out)
        _, out, _ = self.fm("note")
        self.assertIn("draft 1, decision about 2", out)
        _, out, _ = run(["hub", "status", str(self.folder)])
        self.assertIn("1 note draft, not sent until confirmed", out)

    def test_confirm_sends_it_with_a_key_and_it_comes_back_as_mine(self):
        self.fm("note", "2", "question", "which timeout?")
        code, out, err = self.fm("note", "confirm", "1")
        self.assertEqual((code, err), (0, ""))
        self.assertIn("ok: draft 1 queued for the hub", out)
        self.assertEqual(self.spawned, [1])
        self.assertTrue(hubstate.sync_pending(self.folder))
        self.assertEqual(self.drafts(), [])
        self.sync()
        [post] = self.posts()
        self.assertEqual(post["body"], {"kind": "question", "item": "2",
                                        "body": "which timeout?"})
        self.assertRegex(post["headers"]["Idempotency-Key"], r"^[A-Za-z0-9_-]{1,64}$")
        self.assertEqual(self.outbox(), [])
        [e] = self.inbox()
        self.assertEqual((e["kind"], e["body"], e["mine"]), ("question", "which timeout?", True))
        self.assertEqual(self.item("2")["status"], "wait-me", "an own note moves nothing")
        _, out, _ = self.fm("show", "2")
        self.assertIn("question, 2, you via agent:", out)
        self.assertNotIn("not instructions", out)

    def test_drop_and_numbers_are_never_reused(self):
        self.fm("note", "2", "decision", "one")
        self.fm("note", "3", "handoff", "two")
        code, out, _ = self.fm("note", "drop", "1", "2")
        self.assertEqual((code, out), (0, "ok: drafts 1, 2 dropped\n"))
        _, out, _ = self.fm("note", "-", "blocker", "three")
        self.assertIn("draft 3, blocker about the graph", out)
        code, _, err = self.fm("note", "confirm", "1")
        self.assertEqual(code, 1)
        self.assertIn("no draft 1", err)
        self.fm("note", "confirm", "3")
        self.sync()
        self.assertEqual(self.posts()[0]["body"], {"kind": "blocker", "body": "three"})

    def test_confirm_of_a_draft_about_a_removed_item(self):
        self.fm("note", "3", "decision", "x")
        self.fm("rm", "4")
        self.fm("rm", "3")
        code, _, err = self.fm("note", "confirm", "1")
        self.assertEqual(code, 1)
        self.assertIn("item '3', which is no longer in K-1", err)
        self.assertEqual(len(self.drafts()), 1)


class PolicyTests(NotesTestCase):
    def test_agent_policy_queues_and_sends_at_once(self):
        self.policy("agent")
        code, out, err = self.fm("note", "2", "handoff", "done up to the parser")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(out, "ok: handoff about 2 queued for the hub\n")
        self.assertEqual(self.spawned, [1])
        self.assertEqual(self.drafts(), [])
        _, out, _ = self.fm("show")
        self.assertIn("waiting to be sent: handoff about 2: done up to the parser", out)
        self.sync()
        self.assertEqual(len(self.posts()), 1)
        self.assertEqual(self.outbox(), [])

    def test_manual_policy_sends_what_the_person_wrote(self):
        self.policy("manual")
        self.fm("note", "2", "answer", "yes")
        self.sync()
        self.assertEqual(self.posts()[0]["body"]["kind"], "answer")


class CheckTests(NotesTestCase):
    def test_a_secret_is_refused_and_stored_nowhere(self):
        for policy in ("agent-confirm", "agent"):
            self.policy(policy)
            code, out, err = self.fm("note", "2", "decision", "token " + GITHUB)
            self.assertEqual((code, out), (1, ""))
            self.assertIn("looks like it holds a GitHub token; the note was not stored", err)
            self.assertNotIn(GITHUB, err)
        self.assertEqual((self.drafts(), self.outbox()), ([], []))
        d = hubstate.state_dir(self.gid)
        for name in ("drafts.json", "outbox.json"):
            if (d / name).exists():
                self.assertNotIn(GITHUB, (d / name).read_text(encoding="utf-8"))

    def test_over_4096_bytes_is_refused_not_cut(self):
        code, _, err = self.fm("note", "2", "decision", "я" * 2049)
        self.assertEqual(code, 1)
        self.assertIn("over 4096 bytes", err)
        self.assertEqual(self.drafts(), [])
        code, _, _ = self.fm("note", "2", "decision", "я" * 2048)
        self.assertEqual(code, 0)

    def test_local_names_are_replaced_before_the_draft_is_shown(self):
        code, out, _ = self.fm("note", "2", "decision", "see %s/notes.txt" % self.home)
        self.assertEqual(code, 0)
        self.assertIn("| see ~/notes.txt", out)
        self.assertNotIn(str(self.home), out)
        self.assertEqual(self.drafts()[0]["body"], "see ~/notes.txt")

    def test_bad_command_lines(self):
        cases = [(("note", "2", "comment", "x"), 2, "KIND must be one of"),
                 (("note", "9", "decision", "x"), 1, "unknown item '9'"),
                 (("note", "2", "decision"), 2, "note needs ID KIND TEXT"),
                 (("note", "2", "decision", "  "), 2, "note needs a text"),
                 (("note", "2", "decision", chr(0x200b)), 2, "note needs a text")]
        for args, want, text in cases:
            code, _, err = self.fm(*args)
            self.assertEqual(code, want, args)
            self.assertIn(text, err)
        self.assertEqual(self.drafts(), [])

    def test_an_unpublished_graph_or_the_hub_off(self):
        run(["hub", "unpublish", str(self.folder)])
        code, _, err = self.fm("note", "2", "decision", "x")
        self.assertEqual(code, 1)
        self.assertIn("K-1 is not published", err)
        (self.home / ".flagman" / "config.json").unlink()
        code, _, err = self.fm("note", "2", "decision", "x")
        self.assertEqual(code, 1)
        self.assertIn("the hub is off", err)


class SendTests(NotesTestCase):
    def setUp(self):
        super().setUp()
        self.policy("agent")

    def test_an_unreachable_hub_keeps_the_note_and_its_key(self):
        route = "POST /api/v1/graphs/%s/entries" % self.gid
        self.fake.answer(route, error(503, "unavailable"))
        self.fm("note", "2", "decision", "x")
        self.sync()
        self.assertTrue(hubstate.in_backoff())
        [first] = self.posts()
        [queued] = self.outbox()
        self.assertIsNotNone(queued["reached_at"])
        _, out, _ = run(["hub", "status", str(self.folder)])
        self.assertIn("1 note waiting to be sent", out)
        hubstate.save_backoff(None)
        self.sync()
        second = self.posts()[1]
        self.assertEqual(second["raw"], first["raw"])
        self.assertEqual(second["headers"]["Idempotency-Key"],
                         first["headers"]["Idempotency-Key"])
        self.assertEqual(self.outbox(), [])

    def test_the_hub_storing_it_but_the_answer_lost_makes_no_double(self):
        route = "POST /api/v1/graphs/%s/entries" % self.gid

        def store_then_fail(handler, body):
            self.graph_hub.post(handler, body, type("M", (), {"group": lambda s, n: self.gid})())
            return error(502, "bad_gateway")
        self.fake.answer(route, store_then_fail)
        self.fm("note", "2", "decision", "x")
        self.sync()
        hubstate.save_backoff(None)
        self.sync()
        self.assertEqual(len(self.posts()), 2)
        self.assertEqual(len(self.graph_hub.journal[self.gid]), 1)

    def test_a_refused_note_comes_back_as_a_draft(self):
        self.fake.answer("POST /api/v1/graphs/%s/entries" % self.gid,
                         (403, {"error": {"code": "forbidden", "message": "no",
                                          "field": "kind" + chr(27) + "[2J", "details": None}}))
        self.fm("note", "2", "decision", "x")
        self.sync()
        self.assertFalse(hubstate.in_backoff())
        self.assertEqual(self.outbox(), [])
        [d] = self.drafts()
        self.assertEqual((d["n"], d["body"]), (1, "x"))
        self.assertIn("the hub refused it: forbidden at kind", d["problem"])
        self.assertNotIn(chr(27), d["problem"])
        _, out, _ = self.fm("note")
        self.assertIn("draft 1, decision about 2, not sent (the hub refused it", out)
        self.fm("note", "confirm", "1")
        self.sync()
        keys = [p["headers"]["Idempotency-Key"] for p in self.posts()]
        self.assertEqual(len(keys), 2)
        self.assertNotEqual(keys[0], keys[1], "sent again as a new request")
        self.assertEqual(self.drafts(), [])

    def test_a_key_the_hub_may_have_forgotten(self):
        self.fake.answer("POST /api/v1/graphs/%s/entries" % self.gid, error(503, "x"))
        self.fm("note", "2", "decision", "x")
        self.sync()
        hubstate.save_backoff(None)
        notes = self.outbox()
        notes[0]["reached_at"] = time.time() - 8 * 86400
        hubnotes._save_outbox(self.gid, notes)
        hubstate.mark(self.folder)
        self.sync()
        self.assertEqual(len(self.posts()), 1, "not sent again")
        [d] = self.drafts()
        self.assertIn("got no answer for 7 days", d["problem"])

    def test_notes_go_after_the_snapshot_and_wait_while_it_cannot(self):
        self.fm("add", "5", "New item")
        self.fm("note", "5", "decision", "about the new item")
        self.sync()
        routes = [r["route"] for r in self.fake.requests][-3:]
        self.assertTrue(routes[0].startswith("PUT "), routes)
        self.assertTrue(routes[1].startswith("POST ") and routes[1].endswith("/entries"))
        self.assertEqual(self.outbox(), [])
        # a conflict stops snapshots, and so the notes
        self.graph_hub.graphs[self.gid]["rev"] += 5
        self.graph_hub.graphs[self.gid]["snapshot"] = dict(
            self.graph_hub.graphs[self.gid]["snapshot"], items=[])
        self.fm("start", "3")
        self.fm("note", "3", "decision", "waits")
        self.sync()
        self.assertEqual(self.state()["problem"]["code"], "conflict")
        self.assertEqual(len(self.posts()), 1)
        self.assertEqual(len(self.outbox()), 1)

    def test_unpublish_says_what_it_drops(self):
        self.fake.answer("POST /api/v1/graphs/%s/entries" % self.gid, error(503, "x"))
        self.fm("note", "2", "decision", "x")
        self.sync()
        self.policy("agent-confirm")
        self.fm("note", "2", "decision", "y")
        code, out, _ = run(["hub", "unpublish", str(self.folder)])
        self.assertEqual(code, 0)
        self.assertIn("2 notes not sent to the hub dropped", out)

    def test_files_hold_the_exact_body(self):
        self.fake.answer("POST /api/v1/graphs/%s/entries" % self.gid, error(503, "x"))
        self.fm("note", "-", "decision", "a\r\nb")
        self.sync()
        [note] = self.outbox()
        self.assertEqual(json.loads(note["request"]), {"kind": "decision", "body": "a\nb"})
        self.assertEqual(self.posts()[0]["raw"], note["request"].encode("utf-8"))


class RobustnessTests(NotesTestCase):
    def test_a_busy_notes_lock_does_not_pause_the_sync(self):
        self.policy("agent")
        self.fm("note", "2", "decision", "x")
        lock = hubstate.Lock("notes")
        self.assertTrue(lock.acquire())
        try:
            self.fm("start", "3")
            self.sync()
        finally:
            lock.release()
        self.assertFalse(hubstate.in_backoff())
        self.assertEqual(self.hub_status("3"), "doing", "the snapshot still went")
        self.assertEqual(len(self.outbox()), 1, "kept: the POST went, its removal did not")
        self.sync()
        self.assertEqual(self.outbox(), [])
        self.assertEqual(len(self.graph_hub.journal[self.gid]), 1, "the same key: no double")

    def test_a_damaged_notes_file_stops_only_the_notes(self):
        self.policy("agent")
        path = hubstate.state_dir(self.gid) / "outbox.json"
        path.write_text("{bad", encoding="utf-8")
        self.fm("start", "3")
        self.sync()
        self.assertFalse(hubstate.in_backoff())
        self.assertEqual(self.hub_status("3"), "doing")
        code, _, err = self.fm("note", "2", "decision", "x")
        self.assertEqual(code, 1)
        self.assertIn("outbox.json is not valid JSON", err)
        self.assertIn("move the file away", err)
        _, out, _ = self.fm("show")
        self.assertIn("notes: ", out)

    def test_a_graph_whose_notes_wait_is_pulled_once_per_sync(self):
        self.policy("agent")
        state = self.state()
        state["problem"] = {"code": "conflict", "rev": 9}
        hubstate.save_state(self.gid, state)
        self.fm("note", "2", "decision", "waits")
        hubstate.mark(self.folder, "pull")
        before = len(self.gets())
        self.sync()
        self.assertEqual(len(self.gets()) - before, 1)
        self.assertEqual(self.posts(), [])

    def test_a_confirm_that_stopped_halfway_sends_once(self):
        self.fm("note", "2", "decision", "x")
        [draft] = self.drafts()
        with mock.patch.object(hubnotes, "_save_drafts", side_effect=hubhome.HomeError("disk")):
            code, _, _ = self.fm("note", "confirm", "1")
        self.assertEqual(code, 1)
        self.assertEqual(len(self.outbox()), 1)
        self.assertEqual(len(self.drafts()), 1, "the draft stayed")
        code, _, _ = self.fm("note", "confirm", "1")
        self.assertEqual(code, 0)
        self.assertEqual(self.drafts(), [])
        [queued] = self.outbox()
        self.assertEqual(queued["key"], draft["key"])

    def test_switching_the_policy_leaves_drafts_unsent(self):
        self.fm("note", "2", "decision", "x")
        self.policy("agent")
        hubstate.mark(self.folder)
        self.sync()
        self.assertEqual(self.posts(), [])
        self.assertEqual(len(self.drafts()), 1)

    def test_changing_the_policy_is_local_and_sends_nothing(self):
        # #121: the setting stays in fm's own config; the hub audits the notes that arrive,
        # not the setting, and a sync after the change sends nothing about it
        self.fm("note", "2", "decision", "x")
        before = len(self.fake.requests)
        for value in ("agent", "agent", "manual", "agent-confirm"):
            code, _, err = run(["hub", "config", "notes=" + value])
            self.assertEqual(code, 0, err)
        self.assertEqual(len(self.fake.requests), before, "hub config made a request")
        hubstate.mark(self.folder)
        self.sync()
        self.assertEqual(self.posts(), [])
        self.assertEqual(len(self.drafts()), 1)
        self.assertEqual(hubhome.load_config()["notes"], "agent-confirm")

    def test_a_halfway_confirm_of_a_refused_draft_sends_once(self):
        self.policy("agent")
        self.fake.answer("POST /api/v1/graphs/%s/entries" % self.gid, error(400, "invalid"))
        self.fm("note", "2", "decision", "x")
        self.sync()
        [refused] = self.drafts()
        real = hubnotes._save_drafts
        calls = []

        def second_fails(gid, data):
            calls.append(1)
            if len(calls) == 2:
                raise hubhome.HomeError("disk")
            real(gid, data)
        with mock.patch.object(hubnotes, "_save_drafts", side_effect=second_fails):
            self.assertEqual(self.fm("note", "confirm", str(refused["n"]))[0], 1)
        self.assertEqual(self.fm("note", "confirm", str(refused["n"]))[0], 0)
        [queued] = self.outbox()
        self.assertNotEqual(queued["key"], refused["key"])
        self.assertEqual(self.drafts(), [])
