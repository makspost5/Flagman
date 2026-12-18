"""Tests for fm hub backup and fm hub restore: copies of the local hub's database, and a copy
of another hub (a Docker hub of the same person) moved into the local hub."""
from __future__ import annotations

import io
import json
import subprocess
from unittest import mock

from tests.test_hub_client import run
from tests.test_hub_local import ProcessTestCase

from taskgraph import hubhome, hubjournal, hublocal, hubstate

OLD = "http://127.0.0.1:8081"


class Ran:
    """subprocess.run of the hub binary: records the calls, answers like flagman-hub."""

    def __init__(self, code=0, stdout=b"", stderr=b""):
        self.calls = []
        self.code, self.stdout, self.stderr = code, stdout, stderr

    def __call__(self, argv, **kw):
        self.calls.append((list(argv), kw))
        return subprocess.CompletedProcess(argv, self.code, self.stdout, self.stderr)


class BackupRestoreCase(ProcessTestCase):
    def setUp(self):
        super().setUp()
        self.local_config()
        self.ran = Ran(stdout=b"backup written to X\n")
        p = mock.patch.object(hublocal.subprocess, "run", self.ran)
        p.start()
        self.addCleanup(p.stop)

    def commands(self):
        return [argv[1:] for argv, _ in self.ran.calls]


class BackupTests(BackupRestoreCase):
    def test_backup_into_the_data_folder(self):
        self.up = True
        code, out, err = run(["hub", "backup"])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(self.commands(), [["backup"]])
        env = self.ran.calls[0][1]["env"]
        self.assertEqual(env["FLAGMAN_HUB_CONFIG"], str(hublocal.paths().env))
        self.assertIn("backup written to X", out)

    def test_backup_to_a_path(self):
        target = self.tmp / "copies"
        target.mkdir()
        code, out, err = run(["hub", "backup", str(target)])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(self.commands(), [["backup", str(target.resolve())]])

    def test_backup_of_a_stopped_hub_does_not_start_it(self):
        code, out, err = run(["hub", "backup"])
        self.assertEqual(code, 0, err)
        self.assertEqual(self.spawned, [])

    def test_backup_failure_says_why(self):
        self.ran.code, self.ran.stderr = 1, b"flagman-hub: backup: disk full\n"
        code, out, err = run(["hub", "backup"])
        self.assertEqual(code, 1)
        self.assertIn("disk full", err)

    def test_backup_needs_a_local_hub(self):
        hubhome.save_config({"hub": "https://hub.example.com"})
        hublocal.paths().bin.unlink()
        code, out, err = run(["hub", "backup"])
        self.assertEqual(code, 1)
        self.assertIn("fm hub install --local", err)
        self.assertEqual(self.ran.calls, [])

    def test_backup_takes_one_path(self):
        code, out, err = run(["hub", "backup", "a", "b"])
        self.assertEqual(code, 2)


class RestoreTests(BackupRestoreCase):
    def setUp(self):
        super().setUp()
        self.ran.stdout = b"restored F into D (schema 10)\nthe database it replaced is kept as D/hub.db.before-restore-1\n"
        self.file = self.tmp / "hub-docker.db"
        self.file.write_bytes(b"SQLite format 3\x00")
        # on the restored hub: graph id -> owner's login
        self.graphs = {"g1aaaaaaaaaa": "maks", "g3cccccccccc": "ivan", "g4dddddddddd": "maks"}
        self.handed, self.syncs, self.refuse = [], [], set()
        pt = mock.patch.object(hubstate, "spawn", lambda: self.syncs.append(1))
        pt.start()
        self.addCleanup(pt.stop)
        self.fake.handle("GET", r"/api/v1/graphs/([a-z0-9]+)", self._graph)
        self.fake.handle("POST", r"/api/v1/graphs/([a-z0-9]+)/owner", self._owner)
        self.fake.handle("GET", r"/auth/local\?code=abc", lambda h, b, m: (
            303, None, {"Location": "/", "Set-Cookie": "flagman_session_8790=s3ss; Path=/; HttpOnly"}))
        self.fake.handle("POST", r"/auth/signout", lambda h, b, m: (303, None, {"Location": "/signin"}))
        self.folders = {}
        entries = []
        for gid, hub in (("g1aaaaaaaaaa", OLD), ("g2bbbbbbbbbb", OLD), ("g3cccccccccc", OLD),
                         ("g4dddddddddd", "https://hub.example.com"), ("g5eeeeeeeeee", self.url)):
            folder = self.tmp / ("task-" + gid)
            folder.mkdir()
            self.folders[gid] = folder
            entries.append({"folder": str(folder), "id": gid, "hub": hub, "url": hub + "/g/" + gid,
                            "create": None, "problem": None, "published_at": "2026-12-16T10:15:00"})
        hubstate.save_registry(entries)

    def _graph(self, handler, body, m):
        gid = m.group(1)
        if gid not in self.graphs:
            return 404, {"error": {"code": "not_found", "message": "no graph"}}
        return 200, {"id": gid, "rev": 3, "last_seq": 20,
                     "owner": {"id": "u_x", "login": self.graphs[gid], "name": None}}

    def _owner(self, handler, body, m):
        # as the hub: only an admin from the web, and a web write only from the hub's origin
        if "flagman_session_8790=s3ss" not in (handler.headers.get("Cookie") or "") or \
                handler.headers.get("Authorization"):
            return 403, {"error": {"code": "forbidden", "message": "only an admin on the web"}}
        if handler.headers.get("Origin") != self.url:
            return 403, {"error": {"code": "forbidden", "message": "cross-site"}}
        gid = m.group(1)
        if gid in self.refuse:
            return 500, {"error": {"code": "internal", "message": "broke"}}
        self.handed.append((gid, body))
        self.graphs[gid] = body["login"]
        return 200, {"id": gid, "owner": {"id": "u_1", "login": body["login"], "name": None}}

    def restore(self, *extra):
        return run(["hub", "restore", str(self.file), *extra])

    def entry(self, gid):
        return next(e for e in hubstate.load_registry() if e["id"] == gid)

    def test_restore_stops_restores_starts_and_takes_the_graphs(self):
        self.up = True
        code, out, err = self.restore("--from", OLD, "--yes")
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(self.commands(), [["restore", str(self.file.resolve())]])
        routes = self.fake.routes()
        self.assertLess(routes.index("POST /api/v1/local/shutdown"), routes.index("POST /api/v1/local/token"))
        self.assertEqual(len(self.spawned), 1)
        self.assertEqual(hubhome.load_credentials()["hub"], self.url)
        # graphs of another person on the restored hub become the owner's; ivan's stay
        self.assertEqual(self.handed, [("g1aaaaaaaaaa", {"login": "ivan"})])
        # the registry follows: graphs of the old hub found here point at this hub
        for gid in ("g1aaaaaaaaaa", "g3cccccccccc"):
            self.assertEqual(self.entry(gid)["hub"], self.url)
            self.assertEqual(self.entry(gid)["url"], self.url + "/g/" + gid)
        # not in the copy: it moves too, marked gone, so that fm hub publish publishes it here
        self.assertEqual(self.entry("g2bbbbbbbbbb")["hub"], self.url)
        self.assertEqual(hubstate.load_state("g2bbbbbbbbbb")["problem"], {"code": "gone"})
        # a graph of another hub stays there, even with its id here, and is not named
        self.assertEqual(self.entry("g4dddddddddd")["hub"], "https://hub.example.com")
        self.assertNotIn("g4dddddddddd", str(self.handed))
        self.assertNotIn(str(self.folders["g4dddddddddd"]), out)
        self.assertIn("hub.db.before-restore-1", out)
        self.assertIn("2 graphs", out)
        self.assertIn(str(self.folders["g2bbbbbbbbbb"]), out)  # not in the backup: named
        self.assertIn(str(self.folders["g5eeeeeeeeee"]), out)
        self.assertTrue(self.syncs)  # changes since the backup go up
        self.assertIn(hubstate.marker_name(self.folders["g1aaaaaaaaaa"]), hubstate.marked())
        self.assertIn("POST /auth/signout", self.fake.routes())  # the web session ends

    def test_without_from_only_graphs_of_the_local_hub(self):
        code, out, err = self.restore("--yes")
        self.assertEqual(code, 0, err)
        self.assertEqual(self.handed, [])
        self.assertEqual(self.entry("g1aaaaaaaaaa")["hub"], OLD)
        self.assertIn(str(self.folders["g5eeeeeeeeee"]), out)
        self.assertNotIn(str(self.folders["g2bbbbbbbbbb"]), out)
        self.assertIn("--from", out)  # says how to take graphs of another hub

    def test_no_from_hint_when_every_graph_is_on_this_hub(self):
        hubstate.save_registry([e for e in hubstate.load_registry() if e["hub"] == self.url])
        code, out, err = self.restore("--yes")
        self.assertEqual(code, 0, err)
        self.assertNotIn("--from", out)

    def test_restore_starts_the_sync_state_over_from_the_hub(self):
        hubstate.save_state("g1aaaaaaaaaa", {"rev": 7, "sent": "abc", "put": {"base_rev": 7},
                                             "problem": {"code": "owner"}, "seq": 50})
        entries = hubstate.load_registry()
        entries[0]["problem"] = {"code": "refused"}
        hubstate.save_registry(entries)
        inbox = hubjournal.inbox_path("g1aaaaaaaaaa")
        inbox.write_text('{"seq": 10, "kind": "note"}\n{"seq": 30, "kind": "note"}\n', encoding="utf-8")
        reported = hubstate.state_dir("g1aaaaaaaaaa") / "reported-s1.json"
        reported.write_text('{"seq": 50}', encoding="utf-8")
        code, out, err = self.restore("--from", OLD, "--yes")
        self.assertEqual(code, 0, err)
        self.assertEqual(json.loads(reported.read_text(encoding="utf-8")), {"seq": 20})
        state = hubstate.load_state("g1aaaaaaaaaa")
        self.assertEqual((state["rev"], state["sent"], state["put"], state["problem"], state["seq"]),
                         (3, None, None, None, 20))
        self.assertIsNone(self.entry("g1aaaaaaaaaa")["problem"])
        # entries after the hub's last one are of the old hub: the next pull brings what is here
        self.assertEqual([e["seq"] for e in hubjournal.load_inbox("g1aaaaaaaaaa")], [10])

    def test_one_graph_failing_does_not_stop_the_others(self):
        self.graphs["g3cccccccccc"] = "maks"
        self.refuse.add("g1aaaaaaaaaa")
        code, out, err = self.restore("--from", OLD, "--yes")
        self.assertEqual(code, 1)
        self.assertIn(str(self.folders["g1aaaaaaaaaa"]), err)
        self.assertIn("fm hub restore --from", err)  # how to try again without the file
        self.assertEqual(self.entry("g1aaaaaaaaaa")["hub"], OLD)
        self.assertEqual(self.entry("g3cccccccccc")["hub"], self.url)

    def test_take_graphs_without_a_file(self):
        self.up = True
        code, out, err = run(["hub", "restore", "--from", OLD])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(self.ran.calls, [])
        self.assertEqual(self.spawned, [])
        self.assertEqual(self.handed, [("g1aaaaaaaaaa", {"login": "ivan"})])
        self.assertEqual(self.entry("g1aaaaaaaaaa")["hub"], self.url)

    def test_restored_hub_that_does_not_start_says_how_to_go_back(self):
        calls = []

        def start(p):
            calls.append(p)
            if len(calls) == 1:
                raise hublocal.HubFailure("the hub stopped right after it started: migration failed")
            return self.url

        with mock.patch.object(hublocal, "start_hub", start):
            code, out, err = self.restore("--yes")
        self.assertEqual(code, 1)
        self.assertIn("migration failed", err)
        self.assertIn("hub.db.before-restore-1", err)

    def test_restore_asks_first(self):
        with mock.patch("sys.stdin", io.StringIO("")):
            code, out, err = self.restore()
        self.assertEqual(code, 2)
        self.assertIn("--yes", err)
        self.assertEqual(self.ran.calls, [])

    def test_restore_answer_no_changes_nothing(self):
        stdin = io.StringIO("n\n")
        stdin.isatty = lambda: True
        with mock.patch("sys.stdin", stdin), mock.patch("builtins.input", lambda prompt: "n"):
            code, out, err = self.restore()
        self.assertEqual(code, 0)
        self.assertEqual(self.ran.calls, [])
        self.assertIn("nothing", out)

    def test_restore_failure_starts_the_hub_again(self):
        self.up = True
        self.ran.code, self.ran.stdout = 1, b""
        self.ran.stderr = b"flagman-hub: restore: the backup is not a hub database\n"
        code, out, err = self.restore("--from", OLD, "--yes")
        self.assertEqual(code, 1)
        self.assertIn("not a hub database", err)
        self.assertEqual(len(self.spawned), 1)  # running again, on the database it had
        self.assertEqual(self.handed, [])
        self.assertEqual(self.entry("g1aaaaaaaaaa")["hub"], OLD)

    def test_restore_a_missing_file(self):
        self.file.unlink()
        code, out, err = self.restore("--yes")
        self.assertEqual(code, 1)
        self.assertIn(self.file.name, err)  # Windows: resolve() expands 8.3 names
        self.assertEqual(self.ran.calls, [])
        self.assertEqual(self.spawned, [])

    def test_restore_needs_fm_on_the_local_hub(self):
        hubhome.save_config({"hub": "https://hub.example.com"})
        code, out, err = self.restore("--yes")
        self.assertEqual(code, 1)
        self.assertIn("local hub", err)
        self.assertEqual(self.ran.calls, [])

    def test_restore_usage(self):
        for args in ([], ["a", "b"], ["--from"], ["--from", "not a url"], ["a", "--bogus"]):
            code, out, err = run(["hub", "restore", *args])
            self.assertEqual(code, 2, args)

    def test_restore_refused_in_codex_command(self):
        with mock.patch("taskgraph.sandbox.in_codex_command", lambda: True):
            code, out, err = self.restore("--yes")
        self.assertEqual(code, 1)
        self.assertIn("own terminal", err)
        self.assertEqual(self.ran.calls, [])
