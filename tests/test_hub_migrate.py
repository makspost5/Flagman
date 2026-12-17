"""Tests for `fm hub migrate`: finding every local graph and publishing the ones the hub
does not have yet, and the /flagman:migrate skill."""
from __future__ import annotations

import os
import tempfile
import unittest
from pathlib import Path

from tests import helpers
from taskgraph import hubmigrate, model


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

    def test_sorted_without_regard_to_case(self):
        write_graph(self.root / "b")
        write_graph(self.root / "A")
        write_graph(self.root / "C")
        self.assertEqual(self.names(), ["A", "b", "C"])


if __name__ == "__main__":
    unittest.main()
