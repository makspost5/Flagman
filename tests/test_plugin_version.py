"""Tests for taskgraph.pluginversion and the hook line it feeds."""
from __future__ import annotations

import json
import tempfile
import unittest
from pathlib import Path

from tests import helpers
from taskgraph import hook, pluginversion


def make_copy(cache: Path, folder: str, version: str | None = None) -> Path:
    root = cache / folder
    (root / ".claude-plugin").mkdir(parents=True)
    (root / ".claude-plugin" / "plugin.json").write_text(
        json.dumps({"name": "flagman", "version": version or folder}), encoding="utf-8")
    return root


class NewerInstalledTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.cache = Path(tmp.name) / "flagman"
        self.cache.mkdir()

    def test_an_older_copy_sees_the_newer_one(self):
        old = make_copy(self.cache, "2.0.0")
        make_copy(self.cache, "2.2.0")
        make_copy(self.cache, "2.1.0")
        self.assertEqual(pluginversion.newer_installed(old), ("2.0.0", "2.2.0"))

    def test_the_newest_copy_is_not_stale(self):
        make_copy(self.cache, "2.0.0")
        self.assertIsNone(pluginversion.newer_installed(make_copy(self.cache, "2.2.0")))

    def test_versions_compare_as_numbers(self):
        old = make_copy(self.cache, "2.9.0")
        make_copy(self.cache, "2.10.0")
        self.assertEqual(pluginversion.newer_installed(old), ("2.9.0", "2.10.0"))

    def test_a_checkout_is_never_stale(self):
        make_copy(self.cache, "9.0.0")
        self.assertIsNone(pluginversion.newer_installed(make_copy(self.cache, "plugin", "2.2.0")))

    def test_folders_that_are_not_copies_are_ignored(self):
        old = make_copy(self.cache, "2.2.0")
        make_copy(self.cache, "3.0.0", "2.1.0")  # named after another version
        make_copy(self.cache, "latest", "9.0.0")
        (self.cache / "4.0.0").mkdir()  # no plugin.json
        self.assertIsNone(pluginversion.newer_installed(old))

    def test_a_missing_folder_is_not_an_error(self):
        self.assertIsNone(pluginversion.newer_installed(self.cache / "1.0.0"))

    def test_this_checkout(self):
        self.assertIsNone(pluginversion.newer_installed())


class StaleNoticeTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name)
        helpers.clean_env(self, self.tmp / "home")
        cache = self.tmp / "flagman"
        cache.mkdir()
        self.old = make_copy(cache, "2.0.0")
        self.new = make_copy(cache, "2.2.0")
        self.state = self.tmp / "state"

    def test_said_once_per_session(self):
        text = hook.stale_notice({"session_id": "s1"}, self.state, self.old)
        self.assertIn("this session runs Flagman 2.0.0, but 2.2.0 is installed", text)
        self.assertIn("/exit, then claude --resume", text)
        self.assertIsNone(hook.stale_notice({"session_id": "s1"}, self.state, self.old))
        self.assertIsNotNone(hook.stale_notice({"session_id": "s2"}, self.state, self.old))

    def test_a_new_prompt_does_not_bring_it_back(self):
        hook.stale_notice({"session_id": "s1"}, self.state, self.old)
        hook.handle_prompt({"session_id": "s1"}, self.state)
        self.assertIsNone(hook.stale_notice({"session_id": "s1"}, self.state, self.old))

    def test_nothing_on_the_newest_copy(self):
        self.assertIsNone(hook.stale_notice({"session_id": "s1"}, self.state, self.new))
        self.assertFalse(self.state.exists())


if __name__ == "__main__":
    unittest.main()
