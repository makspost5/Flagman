"""Tests for fm hub backup and fm hub restore: copies of the local hub's database, and a copy
of another hub (a Docker hub of the same person) moved into the local hub."""
from __future__ import annotations

import io
import subprocess
from unittest import mock

from tests.test_hub_client import run
from tests.test_hub_local import ProcessTestCase

from taskgraph import hubhome, hublocal, hubstate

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
        self.graphs = {"g1aaaaaaaaaa": "maks", "g3cccccccccc": "ivan"}  # on the restored hub
        self.handed, self.syncs = [], []
        pt = mock.patch.object(hubstate, "spawn", lambda: self.syncs.append(1))
        pt.start()
        self.addCleanup(pt.stop)
        self.fake.handle("GET", r"/api/v1/graphs/([a-z0-9]+)", self._graph)
        self.fake.handle("POST", r"/api/v1/graphs/([a-z0-9]+)/owner", self._owner)
        self.folders = {}
        entries = []
        for gid, hub in (("g1aaaaaaaaaa", OLD), ("g2bbbbbbbbbb", OLD), ("g3cccccccccc", OLD),
                         ("g4dddddddddd", "https://hub.example.com")):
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
        return 200, {"id": gid, "owner": {"id": "u_x", "login": self.graphs[gid], "name": None}}

    def _owner(self, handler, body, m):
        gid = m.group(1)
        self.handed.append((gid, body))
        self.graphs[gid] = body["login"]
        return 200, {"id": gid, "owner": {"id": "u_1", "login": body["login"], "name": None}}

    def restore(self, *extra):
        return run(["hub", "restore", str(self.file), *extra])

    def entry(self, gid):
        return next(e for e in hubstate.load_registry() if e["id"] == gid)

    def test_restore_stops_restores_starts_and_takes_the_graphs(self):
        self.up = True
        code, out, err = self.restore("--yes")
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(self.commands(), [["restore", str(self.file.resolve())]])
        routes = self.fake.routes()
        self.assertLess(routes.index("POST /api/v1/local/shutdown"), routes.index("POST /api/v1/local/token"))
        self.assertEqual(len(self.spawned), 1)
        self.assertEqual(hubhome.load_credentials()["hub"], self.url)
        # graphs of another person on the restored hub become the owner's; ivan's stay
        self.assertEqual(self.handed, [("g1aaaaaaaaaa", {"login": "ivan"})])
        # the registry follows: graphs found on this hub point at it, others stay
        for gid in ("g1aaaaaaaaaa", "g3cccccccccc"):
            self.assertEqual(self.entry(gid)["hub"], self.url)
            self.assertEqual(self.entry(gid)["url"], self.url + "/g/" + gid)
        self.assertEqual(self.entry("g2bbbbbbbbbb")["hub"], OLD)
        self.assertEqual(self.entry("g4dddddddddd")["hub"], "https://hub.example.com")
        self.assertIn("hub.db.before-restore-1", out)
        self.assertIn("2 graphs", out)
        self.assertIn(str(self.folders["g2bbbbbbbbbb"]), out)  # not on the restored hub: named
        self.assertTrue(self.syncs)  # changes since the backup go up
        self.assertIn(hubstate.marker_name(self.folders["g1aaaaaaaaaa"]), hubstate.marked())

    def test_restore_clears_a_problem_of_a_moved_graph(self):
        entries = hubstate.load_registry()
        entries[0]["problem"] = {"code": "owner"}
        hubstate.save_registry(entries)
        code, out, err = self.restore("--yes")
        self.assertEqual(code, 0, err)
        self.assertIsNone(self.entry("g1aaaaaaaaaa")["problem"])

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
        code, out, err = self.restore("--yes")
        self.assertEqual(code, 1)
        self.assertIn("not a hub database", err)
        self.assertEqual(len(self.spawned), 1)  # running again, on the database it had
        self.assertEqual(self.handed, [])
        self.assertEqual(self.entry("g1aaaaaaaaaa")["hub"], OLD)

    def test_restore_a_missing_file(self):
        self.file.unlink()
        code, out, err = self.restore("--yes")
        self.assertEqual(code, 1)
        self.assertIn(str(self.file), err)
        self.assertEqual(self.ran.calls, [])
        self.assertEqual(self.spawned, [])

    def test_restore_needs_fm_on_the_local_hub(self):
        hubhome.save_config({"hub": "https://hub.example.com"})
        code, out, err = self.restore("--yes")
        self.assertEqual(code, 1)
        self.assertIn("local hub", err)
        self.assertEqual(self.ran.calls, [])

    def test_restore_usage(self):
        code, out, err = run(["hub", "restore"])
        self.assertEqual(code, 2)
        code, out, err = run(["hub", "restore", "a", "b"])
        self.assertEqual(code, 2)

    def test_restore_refused_in_codex_command(self):
        with mock.patch("taskgraph.sandbox.in_codex_command", lambda: True):
            code, out, err = self.restore("--yes")
        self.assertEqual(code, 1)
        self.assertIn("own terminal", err)
        self.assertEqual(self.ran.calls, [])
