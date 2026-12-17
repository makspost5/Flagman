"""Tests for `fm hub migrate`: finding every local graph and publishing the ones the hub
does not have yet, and the /flagman:migrate skill."""
from __future__ import annotations

import os
import tempfile
import unittest
from pathlib import Path

from tests import helpers
from tests.fakehub import error
from tests.test_hub_client import run
from tests.test_hub_sync import GITHUB, SyncTestCase
from unittest import mock

from taskgraph import hubhome, hubmigrate, hubstate, model


def write_graph(folder: Path, key: str | None = None) -> Path:
    """A valid graph in `folder` (made if missing), its task key the folder name."""
    folder.mkdir(parents=True, exist_ok=True)
    graph = helpers.make_graph()
    graph["task"]["key"] = key or folder.name
    with open(folder / "taskgraph.js", "w", encoding="utf-8", newline="\n") as fh:
        fh.write(model.dump(graph))
    return folder


class FindTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()

    def names(self, *roots) -> list:
        return [p.name for p in hubmigrate.find_graphs(list(roots or [self.root]))]

    def test_finds_graphs_in_tasks_folders_and_nested_ones(self):
        write_graph(self.root / "repo1" / ".tasks" / "A")
        b = write_graph(self.root / "repo2" / ".tasks" / "B")
        write_graph(b / "graph-C")
        self.assertEqual(self.names(), ["A", "B", "graph-C"])

    def test_skips_noise_and_hidden_folders_but_not_dot_tasks(self):
        for noise in (".git", "node_modules", ".cache", "venv", ".venv", "__pycache__"):
            write_graph(self.root / noise / "x" / ("in" + noise.strip(".")))
        write_graph(self.root / ".tasks" / "K")
        self.assertEqual(self.names(), ["K"])

    def test_program_folders_are_skipped_only_in_the_home_folder(self):
        write_graph(self.root / "AppData" / "x" / ".tasks" / "IN_APPDATA")
        write_graph(self.root / "Library" / "x" / ".tasks" / "IN_LIBRARY")
        write_graph(self.root / "Projects" / "Library" / ".tasks" / "A")
        write_graph(self.root / "Projects" / "AppData" / ".tasks" / "B")
        with mock.patch.object(Path, "home", lambda: self.root):
            self.assertEqual(sorted(self.names()), ["A", "B"])

    def test_overlapping_roots_give_each_graph_once(self):
        write_graph(self.root / "repo1" / ".tasks" / "A")
        write_graph(self.root / "repo2" / ".tasks" / "B")
        found = hubmigrate.find_graphs([self.root, self.root / "repo1", self.root])
        self.assertEqual([p.name for p in found], ["A", "B"])

    def test_depth_limit(self):
        deep = self.root
        for i in range(hubmigrate.MAX_DEPTH - 1):
            deep = deep / ("d%d" % i)
        write_graph(deep / "AT8")            # 8 levels below the root
        write_graph(deep / "x" / "AT9")      # 9 levels below
        self.assertEqual(self.names(), ["AT8"])

    def test_links_are_not_followed(self):
        outside = tempfile.TemporaryDirectory()
        self.addCleanup(outside.cleanup)
        write_graph(Path(outside.name) / ".tasks" / "OUT")
        write_graph(self.root / "repo" / ".tasks" / "A")
        link = self.root / "repo" / "linked"
        try:
            os.symlink(outside.name, str(link), target_is_directory=True)
        except (OSError, NotImplementedError):
            try:  # Windows without the right to make symlinks: a junction
                import _winapi
                _winapi.CreateJunction(outside.name, str(link))
            except (ImportError, AttributeError, OSError):
                self.skipTest("no symlinks or junctions here")
        self.assertEqual(self.names(), ["A"])

    def test_a_root_that_is_a_graph_folder(self):
        task = write_graph(self.root / "K")
        self.assertEqual(hubmigrate.find_graphs([task]), [task.resolve()])

    def test_the_same_graph_spelled_in_another_case_is_found_once(self):
        write_graph(self.root / "Repo" / ".tasks" / "A")
        other = Path(str(self.root / "repo"))
        if not other.is_dir():
            self.skipTest("this file system tells letter case apart")
        # as on macOS: case-insensitive, but neither normcase nor resolve fixes the case
        with mock.patch.object(hubmigrate.os.path, "normcase", lambda p: p), \
                mock.patch.object(Path, "resolve", lambda self, strict=False: self.absolute()):
            found = hubmigrate.find_graphs([self.root / "Repo", other])
        self.assertEqual(len(found), 1)

    def test_sorted_without_regard_to_case(self):
        write_graph(self.root / "b")
        write_graph(self.root / "A")
        write_graph(self.root / "C")
        self.assertEqual(self.names(), ["A", "b", "C"])


class MigrateTests(SyncTestCase):
    """Three graphs under one root, the hub signed in to (SyncTestCase)."""

    def setUp(self):
        super().setUp()
        helpers.no_settings(self)
        self.root = (self.tmp / "repos").resolve()
        self.a = write_graph(self.root / "one" / ".tasks" / "A")
        self.b = write_graph(self.root / "two" / ".tasks" / "B")
        self.c = write_graph(self.b / "graph-C")

    def migrate(self, *extra):
        return run(["hub", "migrate", str(self.root), *extra])

    def requests(self) -> list:
        return [r["route"] for r in self.fake.requests]

    def on_hub(self, folder) -> bool:
        entry = hubstate.find(hubstate.load_registry(), folder)
        return bool(entry and entry.get("id"))

    def test_dry_run_lists_and_sends_nothing(self):
        run(["hub", "publish", str(self.a)])
        before = len(self.fake.requests)
        code, out, err = self.migrate("--dry-run")
        self.assertEqual((code, err), (0, ""))
        self.assertIn("already: A (%s): %s/g/" % (self.a, self.fake.url), out)
        self.assertIn("to publish: B (%s)" % self.b, out)
        self.assertIn("to publish: graph-C (%s)" % self.c, out)
        self.assertIn("2 to publish, 1 already on the hub, 0 skipped (3 graphs)", out)
        self.assertEqual(len(self.fake.requests), before)
        self.assertFalse(self.on_hub(self.b))

    def test_dry_run_needs_no_sign_in(self):
        hubhome.delete_credentials()
        code, out, _ = self.migrate("--dry-run")
        self.assertEqual(code, 0)
        self.assertIn("3 to publish", out)
        self.assertEqual(self.fake.requests, [])

    def test_publishes_all_and_a_second_run_finds_them_already(self):
        code, out, err = self.migrate()
        self.assertEqual((code, err), (0, ""))
        for name, folder in (("A", self.a), ("B", self.b), ("graph-C", self.c)):
            self.assertIn("published: %s (%s): %s/g/" % (name, folder, self.fake.url), out)
        self.assertIn("3 published, 0 already on the hub, 0 skipped, 0 not sent (3 graphs)", out)
        self.assertEqual(len(self.graph_hub.graphs), 3)
        code, out, _ = self.migrate()
        self.assertEqual(code, 0)
        self.assertIn("0 published, 3 already on the hub, 0 skipped, 0 not sent (3 graphs)", out)
        self.assertEqual(len(self.graph_hub.graphs), 3)

    def test_secret_in_one_graph_is_skipped_with_the_field_and_the_rest_go_on(self):
        self.assertEqual(run([str(self.a), "set", "3", "summary=token " + GITHUB])[0], 0)
        code, out, err = self.migrate()
        self.assertEqual(code, 1)
        self.assertIn("skipped: A (%s): " % self.a, out)
        self.assertIn("looks like a GitHub token", out)
        self.assertNotIn(GITHUB, out + err)
        self.assertIn("2 published, 0 already on the hub, 1 skipped, 0 not sent", out)
        self.assertFalse(self.on_hub(self.a))
        self.assertTrue(self.on_hub(self.b) and self.on_hub(self.c))

    def test_secret_shows_in_the_dry_run_too(self):
        run([str(self.a), "set", "3", "summary=token " + GITHUB])
        code, out, _ = self.migrate("--dry-run")
        self.assertEqual(code, 1)
        self.assertIn("looks like a GitHub token", out)
        self.assertIn("2 to publish, 0 already on the hub, 1 skipped", out)

    def test_broken_graph_is_skipped_and_the_rest_go_on(self):
        (self.a / "taskgraph.js").write_text("window.TASKGRAPH = {", encoding="utf-8")
        code, out, _ = self.migrate()
        self.assertEqual(code, 1)
        self.assertIn("skipped: A (%s): " % self.a, out)
        self.assertIn("2 published, 0 already on the hub, 1 skipped, 0 not sent", out)

    def test_invalid_graph_is_skipped_with_its_first_problem(self):
        graph = helpers.make_graph()
        graph["stages"] = ["only"]
        (self.a / "taskgraph.js").write_text(model.dump(graph), encoding="utf-8")
        code, out, _ = self.migrate()
        self.assertEqual(code, 1)
        problem = model.validate(graph)[0]
        self.assertIn("skipped: A (%s): %s" % (self.a, problem), out)

    def test_same_name_in_two_places(self):
        other = write_graph(self.root / "three" / ".tasks" / "A")
        code, out, _ = self.migrate()
        self.assertEqual(code, 0)
        self.assertIn("published: A (%s)" % self.a, out)
        self.assertIn("published: A (%s)" % other, out)
        self.assertEqual(len(self.graph_hub.graphs), 4)

    def test_hub_down_midway_stops_and_a_rerun_finishes(self):
        down = error(503, "unavailable")
        self.fake.answer("POST /api/v1/graphs",
                         lambda h, body: self.graph_hub.create(h, body, None), *[down] * 20)
        code, out, err = self.migrate()
        self.assertEqual(code, 1)
        self.assertIn("published: A (%s)" % self.a, out)
        self.assertIn("not sent: B (%s)" % self.b, out)
        self.assertIn("not sent: graph-C (%s)" % self.c, out)
        self.assertIn("1 published, 0 already on the hub, 0 skipped, 2 not sent", out)
        self.assertIn("run fm hub migrate again", err)
        self.fake.queued.clear()
        code, out, err = self.migrate()
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(len(self.graph_hub.graphs), 3)
        self.assertIn("2 published, 1 already on the hub", out)

    def test_needs_a_sign_in_for_a_real_run(self):
        hubhome.delete_credentials()
        code, out, err = self.migrate()
        self.assertEqual(code, 1)
        self.assertIn("fm hub login", err)
        self.assertIn("0 published, 0 already on the hub, 0 skipped, 3 not sent", out)
        self.assertEqual(self.fake.requests, [])

    def test_hub_off(self):
        hubhome.config_path().unlink()
        code, _, err = self.migrate()
        self.assertEqual(code, 1)
        self.assertIn("the hub is off", err)

    def test_another_hub_is_skipped(self):
        graphs = hubstate.load_registry()
        graphs.append({"folder": str(self.b), "hub": "http://other.example", "id": "abcdefghijkl",
                       "url": "http://other.example/g/abcdefghijkl", "published_at": None,
                       "problem": None, "create": None})
        hubstate.save_registry(graphs)
        code, out, _ = self.migrate()
        self.assertEqual(code, 1)
        self.assertIn("skipped: B (%s): published on http://other.example" % self.b, out)
        self.assertIn("2 published", out)

    def test_no_graphs_found(self):
        empty = self.tmp / "empty"
        empty.mkdir()
        code, _, err = run(["hub", "migrate", str(empty)])
        self.assertEqual(code, 1)
        self.assertIn("no graphs found in %s" % empty.resolve(), err)

    def test_without_folders_searches_the_current_folder(self):
        old = os.getcwd()
        os.chdir(str(self.root / "two"))
        self.addCleanup(os.chdir, old)
        code, out, _ = run(["hub", "migrate", "--dry-run"])
        self.assertEqual(code, 0)
        self.assertIn("2 to publish", out)
        self.assertNotIn("A (", out)

    def test_publish_output_is_unchanged_when_postponed(self):
        self.fake.answer("POST /api/v1/graphs", *[error(503, "unavailable")] * 20)
        code, _, err = run(["hub", "publish", str(self.a)])
        self.assertEqual(code, 1)
        self.assertIn("it is sent again with the next fm write or fm hub publish A", err)

    def test_an_earlier_publish_without_an_answer_is_not_sent_again(self):
        for code in ("expired", "key_reused"):
            graphs = [g for g in hubstate.load_registry() if g["folder"] != str(self.b)]
            graphs.append({"folder": str(self.b), "hub": self.fake.url, "id": None, "url": None,
                           "published_at": None, "create": None, "problem": {"code": code}})
            hubstate.save_registry(graphs)
            code_, out, _ = self.migrate("--dry-run")
            self.assertEqual(code_, 1)
            self.assertIn("skipped: B (%s): " % self.b, out)
        code_, out, _ = self.migrate()
        self.assertIn("skipped: B (%s): the hub refused" % self.b, out)
        self.assertFalse(self.on_hub(self.b))
        self.assertEqual(len(self.graph_hub.graphs), 2)

    def test_expired_names_the_choice(self):
        graphs = [{"folder": str(self.b), "hub": self.fake.url, "id": None, "url": None,
                   "published_at": None, "create": None, "problem": {"code": "expired"}}]
        hubstate.save_registry(graphs)
        _, out, _ = self.migrate("--dry-run")
        self.assertIn("an earlier publish got no answer for 7 days", out)

    def test_a_graph_gone_from_the_hub_is_not_brought_back(self):
        run(["hub", "publish", str(self.b)])
        gid = hubstate.find(hubstate.load_registry(), self.b)["id"]
        state = hubstate.load_state(gid)
        state["problem"] = {"code": "gone"}
        hubstate.save_state(gid, state)
        del self.graph_hub.graphs[gid]
        code, out, _ = self.migrate()
        self.assertEqual(code, 1)
        self.assertIn("skipped: B (%s): the graph is gone from the hub" % self.b, out)
        self.assertEqual(len(self.graph_hub.graphs), 2)

    def test_the_lock_is_kept_fresh_during_a_long_run(self):
        touched = []
        real = hubstate.Lock.touch
        with mock.patch.object(hubstate.Lock, "touch",
                               lambda lock: (touched.append(lock.path), real(lock))):
            self.assertEqual(self.migrate()[0], 0)
        self.assertGreaterEqual(len(touched), 3)

    def test_the_home_folder_is_not_searched_by_default(self):
        write_graph(self.home / "Downloads" / "Flagman" / "examples" / "demo")
        old = os.getcwd()
        os.chdir(str(self.home))
        self.addCleanup(os.chdir, old)
        code, out, err = run(["hub", "migrate", "--dry-run"])
        self.assertEqual(code, 1)
        self.assertIn("pass the folders", err)
        self.assertNotIn("demo", out)

    def test_usage_errors(self):
        self.assertEqual(self.migrate("--overwrite")[0], 2)
        self.assertEqual(run(["hub", "migrate", str(self.tmp / "missing")])[0], 2)
        self.assertEqual(run(["--root", str(self.root), "hub", "migrate"])[0], 2)
        self.assertEqual(self.fake.requests, [])


class SkillTests(unittest.TestCase):
    SKILL = helpers.ROOT / "plugin" / "skills" / "migrate" / "SKILL.md"

    def test_skill_names_the_command_and_the_order(self):
        text = self.SKILL.read_text(encoding="utf-8")
        head, _, body = text.partition("\n---\n")
        self.assertIn("name: migrate", head)
        self.assertIn("description:", head)
        for words in ("fm hub status", "! fm hub login", "fm hub migrate", "--dry-run"):
            self.assertIn(words, body)
        self.assertIn("Never run `fm hub login` yourself", body)
        self.assertNotIn("--overwrite", body.replace("Never use `--overwrite`", ""))

    def test_same_fm_lookup_as_the_graph_skill(self):
        graph = (helpers.ROOT / "plugin" / "skills" / "graph" / "SKILL.md").read_text(
            encoding="utf-8")
        lookup = next(line for line in graph.splitlines() if line.startswith("Command: `fm`"))
        self.assertIn(lookup.split(" Form:")[0], self.SKILL.read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
