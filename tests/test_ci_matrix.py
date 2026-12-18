"""Which test jobs CI runs (tools/ci_matrix.py): the whole matrix on main, a smaller one in
pull requests, macOS in a pull request only when platform code changes, one job for docs."""
from __future__ import annotations

import importlib.util
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location("ci_matrix", ROOT / "tools" / "ci_matrix.py")
ci_matrix = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ci_matrix)
pick = ci_matrix.pick

UBUNTU_39 = {"os": "ubuntu-24.04", "python": "3.9"}
UBUNTU_313 = {"os": "ubuntu-24.04", "python": "3.13"}
WINDOWS_39 = {"os": "windows-latest", "python": "3.9"}
WINDOWS_313 = {"os": "windows-latest", "python": "3.13"}
MACOS_39 = {"os": "macos-latest", "python": "3.9"}
MACOS_313 = {"os": "macos-latest", "python": "3.13"}


class PickTests(unittest.TestCase):
    def test_main_and_the_nightly_run_get_the_whole_matrix(self):
        whole = [UBUNTU_39, UBUNTU_313, WINDOWS_39, WINDOWS_313, MACOS_39, MACOS_313]
        for event in ("push", "schedule", "workflow_dispatch"):
            with self.subTest(event=event):
                self.assertEqual(pick(event, []), whole)

    def test_a_pull_request_skips_macos_and_the_second_python_on_windows(self):
        self.assertEqual(pick("pull_request", ["plugin/scripts/taskgraph/model.py"]),
                         [UBUNTU_39, UBUNTU_313, WINDOWS_39])

    def test_platform_code_in_a_pull_request_adds_macos(self):
        for path in ("plugin/bin/fm", "plugin/scripts/taskgraph/hublocal.py",
                     "plugin/scripts/taskgraph/hook.py", "tests/test_hub_local.py",
                     "plugin/scripts/hook", "plugin/scripts/hook.cmd",
                     "plugin/scripts/pick-python.sh", "plugin/hooks/hooks.json",
                     "tests/browser.py", "tests/test_page.py", "tests/test_hub_migrate.py",
                     ".github/workflows/tests.yml", "tools/ci_matrix.py"):
            with self.subTest(path=path):
                self.assertEqual(pick("pull_request", ["README.md", path]),
                                 [UBUNTU_39, UBUNTU_313, WINDOWS_39, MACOS_39])

    def test_docs_alone_run_one_job(self):
        # some tests read the docs (tests/test_docs.py): one fast job still runs them
        self.assertEqual(pick("pull_request", ["README.md", "docs/hub/local.md",
                                               "plugin/skills/setup/SKILL.md", "LICENSE"]),
                         [UBUNTU_313])

    def test_a_docs_fixture_is_not_documentation(self):
        self.assertEqual(pick("pull_request", ["docs/hub/fixtures/snapshot.json"]),
                         [UBUNTU_39, UBUNTU_313, WINDOWS_39])

    def test_an_unknown_change_list_runs_the_pull_request_matrix_with_macos(self):
        # without the list of files (git failed) nothing can be skipped
        self.assertEqual(pick("pull_request", None),
                         [UBUNTU_39, UBUNTU_313, WINDOWS_39, MACOS_39])


if __name__ == "__main__":
    unittest.main()
