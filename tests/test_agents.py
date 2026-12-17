"""Flagman outside Claude Code: Codex hook events, its sandbox, `fm config` and `fm skill`."""
from __future__ import annotations

import io
import json
import os
import shutil
import subprocess
import time
import unittest
from pathlib import Path
from unittest import mock

from tests import helpers
from tests.test_hook import HOOK_SH, HookCase
from tests.test_hub_journal import JournalTestCase
from taskgraph import cli, hook, hubstate, hubsync, sandbox, settings, store

ROOT = helpers.ROOT
CODEX_HOOK = {"PLUGIN_ROOT": "/p", "CLAUDE_PLUGIN_ROOT": "/p"}  # what Codex sets for hooks
HOOK_CMD = ROOT / "plugin" / "scripts" / "hook.cmd"


def patch(*files, cwd, sid="s1") -> dict:
    """A PostToolUse event as Codex sends it for apply_patch."""
    text = "*** Begin Patch\n%s*** End Patch\n" % "".join(files)
    return {"session_id": sid, "turn_id": "t1", "cwd": str(cwd),
            "hook_event_name": "PostToolUse", "model": "m", "permission_mode": "default",
            "tool_name": "apply_patch", "tool_input": {"command": text},
            "tool_response": "Exit code: 0\nOutput:\nSuccess.", "tool_use_id": "c1"}


def update(name: str) -> str:
    return "*** Update File: %s\n@@\n-x\n+y\n" % name


def plan(n: int, cwd, sid="s1") -> dict:
    return {"session_id": sid, "cwd": str(cwd), "tool_name": "update_plan",
            "tool_input": {"plan": [{"step": "s%d" % i, "status": "pending"} for i in range(n)]}}


class AgentCase(HookCase):
    def text(self, payload):
        return hook.post_tool_text(payload, self.state, "fm")

    def run_fm(self, *args, cwd=None):
        out, err = io.StringIO(), io.StringIO()
        code = cli.main(list(args), cwd=str(cwd or self.tmp), out=out, err=err)
        return code, out.getvalue(), err.getvalue()


class CodexEventTests(AgentCase):
    def test_paths_of_a_patch(self):
        cwd = str(self.tmp)
        payload = patch("*** Add File: a b/new.md\n+x\n", update("old.md"),
                        "*** Update File: was.md\n*** Move to: now.md\n@@\n-x\n+y\n",
                        "*** Delete File: gone.md\n",
                        "*** Add File: doc.md\n+*** Add File: not-a-file.md\n", cwd=cwd)
        self.assertEqual(hook.patched_files(payload),
                         [os.path.join(cwd, n) for n in ("a b/new.md", "old.md", "now.md", "doc.md")])

    def test_odd_events_are_ignored(self):
        for value in (None, {}, {"command": 5}, "text"):
            self.assertEqual(hook.patched_files({"tool_input": value}), [])

    def test_patch_of_a_session_file_names_the_session(self):
        text = self.text(patch(update("sessions/02-x/status.md"), cwd=self.task))
        self.assertTrue(text.startswith("Task graph K-1, session 02 items:"), text)

    def test_absolute_path(self):
        self.assertIn("Task graph K-1", self.text(patch(update(str(self.root_file)), cwd="/")))

    def test_a_patch_of_several_files_reminds_once(self):
        text = self.text(patch(update("notes.md"), update("status.md"), update("plan.md"),
                               cwd=self.task))
        self.assertEqual(text.count("Task graph K-1"), 1)
        self.assertIsNone(self.text(patch(update("status.md"), cwd=self.task)))

    def test_other_files_are_silent(self):
        self.assertIsNone(self.text(patch(update("notes.md"), cwd=self.task)))

    def test_plan_offers_a_graph(self):
        far = self.tmp / "far"
        far.mkdir()
        self.assertIsNone(self.text(plan(5, far)))
        self.assertIn("split into 6 items (todo list)", self.text(plan(6, far)))
        self.assertIsNone(self.text(plan(7, far)), "once per session")

    def test_fm_command_in_codex(self):
        with mock.patch.dict(os.environ, **CODEX_HOOK):
            cmd = hook._fm_cmd()
        if os.name == "nt":
            self.assertTrue(cmd.startswith("& '") and cmd.endswith("/bin/fm.cmd'"), cmd)
        else:
            self.assertEqual(cmd, hook._fm_cmd())


class LauncherTests(AgentCase):
    """The same events through the launchers the agents start."""

    def launch(self, argv, payload, root=ROOT / "plugin", cwd=None):
        env = dict(os.environ, CLAUDE_PLUGIN_DATA=str(self.state), PLUGIN_ROOT=str(root),
                   CLAUDE_PLUGIN_ROOT=str(root))
        return subprocess.run(argv, input=json.dumps(payload).encode("utf-8"),
                              capture_output=True, env=env, cwd=cwd)

    def check(self, post, prompt, stop=None):
        r = self.launch(post, patch(update("status.md"), cwd=self.task))
        self.assertEqual((r.returncode, r.stderr), (0, b""), r.stdout)
        self.assertIn("Task graph K-1", json.loads(r.stdout)["hookSpecificOutput"]
                      ["additionalContext"])
        r = self.launch(post, plan(9, self.tmp, "s2"))
        self.assertIn(b"split into 9 items", r.stdout)
        r = self.launch(prompt, {"session_id": "s1", "prompt": "hi"})
        self.assertEqual((r.returncode, r.stdout, r.stderr), (0, b"", b""))
        self.assertEqual(list(self.state.glob("reminded-*")), [])
        if stop:
            r = self.launch(stop, {"session_id": "s1", "hook_event_name": "Stop"})
            self.assertEqual((r.returncode, r.stdout, r.stderr), (0, b"", b""))

    def test_bash(self):
        argv = [helpers.find_bash(), HOOK_SH.as_posix()]
        self.check(argv + ["post-tool"], argv + ["prompt"], argv + ["stop"])

    def test_settings_file_reaches_the_bash_filter(self):
        self.assertEqual(self.run_fm("config", "watch_files=PROGRESS.md")[0], 0)
        argv = [helpers.find_bash(), HOOK_SH.as_posix(), "post-tool"]
        event = {"session_id": "s3", "tool_name": "Edit",
                 "tool_input": {"file_path": str(self.task / "PROGRESS.md")}}
        self.assertIn(b"Task graph K-1", self.launch(argv, event).stdout)
        event["tool_input"]["file_path"] = str(self.task / "other.txt")
        self.assertEqual(self.launch(argv, event).stdout, b"")

    @unittest.skipUnless(os.name == "nt", "commandWindows is for Windows")
    def test_command_windows(self):
        """As Codex runs it: in PowerShell, with the plugin's folder in the environment."""
        data = json.loads((ROOT / "plugin" / "hooks" / "hooks.json").read_text(encoding="utf-8"))
        commands = [["powershell", "-NoProfile", "-Command", data["hooks"][e][0]["hooks"][0]
                     ["commandWindows"]] for e in ("PostToolUse", "UserPromptSubmit", "Stop")]
        for i, name in enumerate(("dir with space", "a(b)", "a&b", "a & b", "a$b", "a'b")):
            with self.subTest(folder=name):
                root = self.tmp / name / "plugin"
                shutil.copytree(ROOT / "plugin", root)
                r = self.launch(commands[0], patch(update("status.md"), cwd=self.task, sid=name), root)
                self.assertEqual((r.returncode, r.stderr), (0, b""), r.stdout)
                self.assertIn(b"Task graph K-1", r.stdout)
                for c in commands[1:]:
                    r = self.launch(c, {"session_id": name}, root)
                    self.assertEqual((r.returncode, r.stdout, r.stderr), (0, b"", b""))
                self.assertEqual(list(self.state.glob("reminded-*")), [])

    @unittest.skipUnless(os.name == "nt", "cmd is for Windows")
    def test_a_python_in_the_current_folder_is_not_run(self):
        repo, ran = self.tmp / "repo", self.tmp / "ran"
        repo.mkdir()
        for name in ("py.cmd", "python.cmd"):
            (repo / name).write_text('@echo x>"%s"\r\n' % ran, encoding="ascii")
        os.environ.pop("NODEFAULTCURRENTDIRECTORYINEXEPATH", None)  # it would hide the bug
        r = subprocess.run(["cmd", "/c", "py"], cwd=repo, capture_output=True)
        self.assertTrue(ran.exists(), "the trap works: %s" % r.stderr)
        ran.unlink()
        r = self.launch([str(HOOK_CMD), "post-tool"], patch(update("status.md"), cwd=self.task),
                        cwd=repo)
        self.assertIn(b"Task graph K-1", r.stdout)
        r = subprocess.run([str(ROOT / "plugin" / "bin" / "fm.cmd"), "--version"], cwd=repo,
                           capture_output=True)
        self.assertIn(b"flagman ", r.stdout)
        self.assertFalse(ran.exists())

    def test_stop_is_nothing_outside_codex(self):
        argv = [helpers.find_bash(), HOOK_SH.as_posix(), "stop"]
        (self.home / ".flagman").mkdir()
        (self.home / ".flagman" / "config.json").write_text("broken", encoding="utf-8")
        env = dict(os.environ, CLAUDE_PLUGIN_DATA=str(self.state), PLUGIN_ROOT="/other",
                   CLAUDE_PLUGIN_ROOT=str(ROOT / "plugin"))
        r = subprocess.run(argv, input=b"x" * 300000, capture_output=True, env=env)
        self.assertEqual((r.returncode, r.stdout, r.stderr), (0, b"", b""))
        self.assertFalse((self.state / "hook-errors.log").exists())
        self.launch(argv, {"session_id": "s"})
        self.assertTrue((self.state / "hook-errors.log").exists(), "in Codex it does run")

    @unittest.skipUnless(os.name == "nt", "hook.cmd is for Windows")
    def test_hook_cmd_is_silent_on_bad_input(self):
        r = subprocess.run([str(HOOK_CMD), "post-tool"], input=b"not json", capture_output=True,
                           env=dict(os.environ, CLAUDE_PLUGIN_DATA=str(self.state)))
        self.assertEqual((r.returncode, r.stdout, r.stderr), (0, b"", b""))


class ConfigTests(AgentCase):
    def test_set_show_and_unset(self):
        (self.tmp / "T").mkdir()
        code, out, err = self.run_fm("config", "lang=ru", "tasks_dir=T", "auto_graph_min=9")
        self.assertEqual((code, err), (0, ""))
        self.assertIn("lang=ru (set)\n", out)
        self.assertIn("watch_files=status.md,plan.md (default)\n", out)
        self.assertEqual(settings.get("tasks_dir"), (self.tmp / "T").resolve().as_posix())
        self.assertFalse(store.hub_on(), "settings.json must not turn the hub on")
        self.run_fm("config", "lang=")
        self.assertIn("lang=en (default)\n", self.run_fm("config")[1])

    def test_fm_uses_them(self):
        (self.tmp / "T" / "N-1").mkdir(parents=True)
        self.run_fm("config", "lang=ru", "tasks_dir=T")
        far = self.home
        self.assertEqual(self.run_fm("N-1", "init", "x", "lang=${user_config.lang}", cwd=far)[0], 0)
        self.assertEqual(store.load(self.tmp / "T" / "N-1")["lang"], "ru")

    def test_the_plugins_own_settings_win(self):
        self.run_fm("config", "watch_files=A.md", "auto_graph=off")
        self.assertEqual(hook.watch_patterns(), ["a.md"])
        with mock.patch.dict(os.environ, {settings.ENV + "WATCH_FILES": "B.md"}):
            self.assertEqual(hook.watch_patterns(), ["b.md"])
        with mock.patch.dict(os.environ, {settings.ENV + "WATCH_FILES": "${user_config.watch_files}"}):
            self.assertEqual(hook.watch_patterns(), ["a.md"])

    def test_bad_values(self):
        for arg in ("lang=de", "auto_graph=maybe", "auto_graph_min=1", "auto_graph_min=x",
                    "tasks_dir=nowhere", "color=red", "lang"):
            with self.subTest(arg=arg):
                self.assertEqual(self.run_fm("config", arg)[0], 1)
        self.assertFalse(settings.path().exists())

    def test_unknown_keys_stay(self):
        settings.path().write_text('{"future": [1], "auto_graph_min": 8}', encoding="utf-8")
        self.assertEqual(settings.get("auto_graph_min"), "8")
        self.run_fm("config", "lang=ru")
        self.assertEqual(json.loads(settings.path().read_text(encoding="utf-8")),
                         {"future": [1], "auto_graph_min": 8, "lang": "ru"})

    def test_a_file_that_cannot_be_read_is_not_replaced(self):
        settings.path().mkdir()  # opening a folder fails on every system
        code, _, err = self.run_fm("config", "lang=ru")
        self.assertEqual((code, settings.get("lang")), (1, ""))
        self.assertIn("cannot read", err)

    def test_damaged_file(self):
        settings.path().write_text("{", encoding="utf-8")
        self.assertEqual(settings.get("lang"), "")
        code, _, err = self.run_fm("config", "lang=ru")
        self.assertEqual(code, 1)
        self.assertIn("damaged", err)

    def test_task_folders_with_these_names_still_work(self):
        for name in ("config", "skill"):
            (self.tmp / ".tasks" / name).mkdir()
            self.assertEqual(self.run_fm(name, "init", "x")[0], 0)
            self.assertEqual(self.run_fm(name, "check")[:2], (0, "ok\n"))


class SkillTests(AgentCase):
    def test_skill_is_complete_without_the_host(self):
        code, out, err = self.run_fm("skill", "~/.agents/skills")
        self.assertEqual((code, err), (0, ""))
        path = self.home / ".agents" / "skills" / "flagman-graph" / "SKILL.md"
        text = path.read_text(encoding="utf-8")
        self.assertIn("\nname: flagman-graph\n", text)  # OpenCode: the folder's name
        self.assertNotIn("CLAUDE_PLUGIN_ROOT", text)
        self.assertIn('bash "%s/bin/fm"' % (ROOT / "plugin").as_posix(), text)
        self.assertEqual(self.run_fm("skill", "~/.agents/skills")[0], 0, "again, after an update")

    def test_needs_one_folder(self):
        self.assertEqual(self.run_fm("skill")[0], 1)


class SandboxTests(AgentCase):
    def denied(self, exc):
        real = os.open

        def fake(path, *args, **kw):
            if str(path).endswith(store.LOCK_SUFFIX):
                raise exc
            return real(path, *args, **kw)
        return mock.patch.object(store.os, "open", fake)

    def test_a_folder_fm_cannot_write(self):
        for exc in (PermissionError(13, "Permission denied"), OSError(30, "Read-only file system")):
            with self.denied(exc):
                start = time.monotonic()
                code, _, err = self.run_fm(str(self.task), "start", "3")
            self.assertEqual(code, 1)
            self.assertIn("cannot write in", err)
            self.assertNotIn("sandbox", err)
            self.assertLess(time.monotonic() - start, store.LOCK_TIMEOUT)
            with self.denied(exc), mock.patch.dict(os.environ, CODEX_SANDBOX_NETWORK_DISABLED="1"):
                self.assertIn("sandbox", self.run_fm(str(self.task), "start", "3")[2])

    def test_hint_only_when_the_sandbox_is_the_reason(self):
        def fails(*args, error=None):
            with mock.patch.object(settings, "save", side_effect=error):
                return self.run_fm(*args)[2]
        denied = PermissionError(13, "Permission denied")
        self.assertNotIn("hint:", fails("config", "lang=ru", error=denied))
        with mock.patch.dict(os.environ, CODEX_SANDBOX_NETWORK_DISABLED="1"):
            self.assertIn(sandbox.HUB_HINT, fails("config", "lang=ru", error=denied))
            self.assertNotIn("hint:", fails("config", "lang=de"))
            self.assertNotIn("hint:", fails("hub", "publish", str(self.task)))  # the hub is off

    def test_a_lock_being_deleted_is_retried(self):
        real, left = os.open, [3]

        def busy(path, *args, **kw):
            if str(path).endswith(store.LOCK_SUFFIX) and left[0]:
                left[0] -= 1
                raise PermissionError(13, "Permission denied")
            return real(path, *args, **kw)
        with mock.patch.object(store.os, "open", busy), mock.patch.object(store.os, "name", "nt"), \
                mock.patch.object(Path, "exists", side_effect=PermissionError(13, "denied")):
            lock = self.task / ("x" + store.LOCK_SUFFIX)
            store._acquire(lock)
        self.assertEqual(left, [0])

    def test_hub_files_closed_to_the_sandbox(self):
        real = os.stat

        def closed(path, *args, **kw):
            if str(path).endswith("config.json"):
                raise PermissionError(13, "Permission denied")
            return real(path, *args, **kw)
        err = io.StringIO()
        with mock.patch.object(store.os, "stat", closed), mock.patch("sys.stderr", err):
            self.assertNotIn("hub:", self.run_fm(str(self.task), "show")[1])
            self.run_fm(str(self.task), "start", "3")
            self.assertEqual(err.getvalue(), "")
            with mock.patch.dict(os.environ, CODEX_SANDBOX_NETWORK_DISABLED="1"):
                code, out, _ = self.run_fm(str(self.task), "show")
                self.assertEqual(code, 0)
                self.assertIn(sandbox.HIDDEN, out)
                self.run_fm(str(self.task), "start", "3")
            self.assertEqual(err.getvalue(), sandbox.NOT_SENT)


class CodexHubTests(JournalTestCase):
    """In Codex fm leaves the sync to the hooks, which run outside its sandbox."""

    def setUp(self):
        super().setUp()
        helpers.clean_env(self)

    def status(self) -> str:
        return next(i["status"] for i in self.graph_hub.graphs[self.gid]["snapshot"]["items"]
                    if i["id"] == "3")

    def hook(self, mode: str) -> None:
        """hook.py as the launchers start it, in this process."""
        stdin = mock.Mock(buffer=io.BytesIO(json.dumps(
            {"session_id": "s9", "cwd": str(self.tmp)}).encode("utf-8")))
        with mock.patch("sys.stdin", stdin):
            self.assertEqual(hook.main(["hook.py", mode]), 0)

    def change(self, env: dict) -> str:
        err = io.StringIO()
        with mock.patch.dict(os.environ, env), mock.patch("sys.stderr", err):
            self.assertEqual(self.fm("start", "3")[0], 0)
        return err.getvalue()

    def test_the_hooks_send_what_fm_changed(self):
        for mode in ("stop", "prompt"):
            with self.subTest(mode=mode):
                self.fm("set", "3", "status=todo")
                self.sync()
                self.assertEqual(self.change({"CODEX_SANDBOX_NETWORK_DISABLED": "1"}),
                                 sandbox.NOT_SENT)
                hubstate.unmark(self.folder)  # the sandbox would have refused the mark
                self.spawned.clear()
                self.hook(mode)
                self.assertEqual(self.spawned, [], "Claude Code: fm itself asks for syncs")
                with mock.patch.dict(os.environ, **CODEX_HOOK):
                    self.hook(mode)
                    self.assertEqual(self.spawned, [1])
                    self.sync()
                    self.assertEqual(self.status(), "doing")
                    self.hook(mode)
                    self.assertEqual(self.spawned, [1], "sent: nothing more to ask for")

    def test_a_change_during_the_sync_is_not_lost(self):
        self.fm("set", "4", "summary=x")
        with mock.patch.object(hubsync, "_send_put", wraps=hubsync._send_put) as send:
            def once(*args):
                os.utime(self.folder / "taskgraph.js", (5, 5))  # written after it was read
                return mock.DEFAULT
            send.side_effect = once
            self.sync()
        self.assertTrue(send.called)
        self.assertTrue(hubstate.changed_since_sync(self.entry()))
        hubstate.mark(self.folder)
        self.sync()
        self.assertFalse(hubstate.changed_since_sync(self.entry()))

    def test_a_stopped_graph_asks_for_nothing(self):
        state = self.state()
        state["problem"] = {"code": "conflict", "rev": 9}
        hubstate.save_state(self.gid, state)
        with mock.patch.dict(os.environ, **CODEX_HOOK):
            os.utime(self.folder / "taskgraph.js", (1, 1))
            self.spawned.clear()
            self.hook("stop")
        self.assertEqual(self.spawned, [])

    def test_no_note_outside_codex(self):
        self.assertEqual(self.change({}), "")


class SpawnTests(unittest.TestCase):
    def test_no_background_process_from_a_codex_command(self):
        with mock.patch.object(hubstate.subprocess, "Popen") as popen:
            for env, n in (({"CODEX_THREAD_ID": "t"}, 0), ({"CODEX_SANDBOX": "seatbelt"}, 0),
                           (dict(CODEX_HOOK, CODEX_THREAD_ID="t"), 1)):
                popen.reset_mock()
                with mock.patch.dict(os.environ, env):
                    hubstate.spawn()
                self.assertEqual(popen.call_count, n, env)


if __name__ == "__main__":
    unittest.main()
