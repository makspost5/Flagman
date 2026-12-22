"""Tests for taskgraph.pluginversion and the hook line it feeds."""
from __future__ import annotations

import io
import json
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from tests import helpers
from taskgraph import hook, pluginversion, store


class Layout:
    """plugins/cache/mk/flagman/<version> folders and plugins/installed_plugins.json."""

    def __init__(self, base: Path):
        self.plugins = base / "plugins"
        self.cache = self.plugins / "cache" / "mk" / "flagman"
        self.cache.mkdir(parents=True)

    def copy(self, folder: str) -> Path:
        root = self.cache / folder
        root.mkdir()
        return root

    def install(self, *roots: Path, extra: dict | None = None) -> None:
        plugins = {"flagman@mk": [{"scope": "user", "installPath": str(r),
                                   "version": r.name} for r in roots]}
        plugins.update(extra or {})
        self.registry({"version": 2, "plugins": plugins})

    def registry(self, data) -> None:
        (self.plugins / "installed_plugins.json").write_text(
            data if isinstance(data, str) else json.dumps(data), encoding="utf-8")


class NewerInstalledTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.lay = Layout(Path(tmp.name))

    def test_an_old_copy_sees_the_installed_one(self):
        old = self.lay.copy("2.0.0")
        self.lay.install(self.lay.copy("2.2.0"))
        self.assertEqual(pluginversion.newer_installed(old), ("2.0.0", "2.2.0"))

    def test_the_installed_copy_is_not_stale(self):
        self.lay.copy("2.0.0")
        new = self.lay.copy("2.2.0")
        self.lay.install(new)
        self.assertIsNone(pluginversion.newer_installed(new))

    def test_a_newer_folder_left_in_the_cache_is_not_installed(self):
        # the person went back to 2.1.0; the 2.2.0 folder stays behind
        self.lay.copy("2.2.0")
        back = self.lay.copy("2.1.0")
        self.lay.install(back)
        self.assertIsNone(pluginversion.newer_installed(back))

    def test_a_copy_installed_in_any_scope_is_not_stale(self):
        old, new = self.lay.copy("2.0.0"), self.lay.copy("2.2.0")
        self.lay.install(new, old)  # user scope 2.2.0, a project pinned to 2.0.0
        self.assertIsNone(pluginversion.newer_installed(old))

    def test_versions_compare_as_numbers(self):
        old = self.lay.copy("2.9.0")
        self.lay.install(self.lay.copy("2.10.0"))
        self.assertEqual(pluginversion.newer_installed(old), ("2.9.0", "2.10.0"))

    def test_other_plugins_and_marketplaces_do_not_count(self):
        old = self.lay.copy("2.0.0")
        other = self.lay.plugins / "cache" / "mk" / "other" / "9.0.0"
        self.lay.install(extra={"other@mk": [{"installPath": str(other)}]})
        self.assertIsNone(pluginversion.newer_installed(old))

    def test_a_missing_or_unknown_registry_says_nothing(self):
        old = self.lay.copy("2.0.0")
        self.lay.copy("2.2.0")
        self.assertIsNone(pluginversion.newer_installed(old))
        for data in ("{", "[]", {"plugins": []}, {"plugins": {"flagman@mk": {"x": 1}}},
                     {"plugins": {"flagman@mk": [None, {"installPath": 3}]}}):
            self.lay.registry(data)
            self.assertIsNone(pluginversion.newer_installed(old), data)

    def test_a_checkout_is_never_stale(self):
        self.assertIsNone(pluginversion.newer_installed(self.lay.copy("plugin")))
        self.assertIsNone(pluginversion.newer_installed())


class StaleNoticeTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name)
        helpers.clean_env(self, self.tmp / "home")
        lay = Layout(self.tmp)
        self.old, self.new = lay.copy("2.0.0"), lay.copy("2.2.0")
        lay.install(self.new)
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

    def test_nothing_on_the_installed_copy(self):
        self.assertIsNone(hook.stale_notice({"session_id": "s1"}, self.state, self.new))
        self.assertFalse(self.state.exists())

    def run_main(self, hub_line):
        out = io.BytesIO()
        stdin = mock.Mock(buffer=io.BytesIO(b'{"session_id": "s1", "cwd": "."}'))
        stdout = mock.Mock(buffer=out)
        with mock.patch.object(hook, "_state_dir", return_value=self.state), \
                mock.patch.object(hook.pluginversion, "ROOT", self.old), \
                mock.patch.object(store, "hub_on", return_value=hub_line is not None), \
                mock.patch.object(hook, "hub_notice", return_value=hub_line), \
                mock.patch.object(hook.sys, "stdin", stdin), \
                mock.patch.object(hook.sys, "stdout", stdout):
            self.assertEqual(hook.main(["hook.py", "prompt"]), 0)
        raw = out.getvalue()
        return json.loads(raw)["hookSpecificOutput"]["additionalContext"] if raw else None

    def test_main_joins_it_with_the_hub_line(self):
        text = self.run_main("Team hub, graph K: 1 answer.")
        self.assertTrue(text.startswith("Flagman: this session runs Flagman 2.0.0"), text)
        self.assertTrue(text.endswith(" Team hub, graph K: 1 answer."), text)
        self.assertIsNone(self.run_main(None), "said once")

    def test_main_says_it_with_the_hub_off(self):
        self.assertIn("2.2.0 is installed", self.run_main(None))


if __name__ == "__main__":
    unittest.main()
