"""Tests for taskgraph.hubautostart: starting the local hub when the person logs in.

Nothing here touches the real startup entries: on Windows the registry keys are replaced by
keys of this test run, elsewhere the home folder is a temporary one and systemctl is fake."""
from __future__ import annotations

import os
import plistlib
import socket
import subprocess
import sys
import unittest
from pathlib import Path
from unittest import mock

from tests import helpers  # noqa: F401  (sys.path)
from tests.test_hub_client import HubTestCase

from taskgraph import hubautostart, hublocal
from taskgraph.hubclient import HubFailure

TEST_KEY = r"Software\FlagmanTest-%d" % os.getpid()


class AutostartCase(HubTestCase):
    system = ""

    def setUp(self):
        super().setUp()
        self.patch(hubautostart, "_system", lambda: self.system)
        self.p = hublocal.paths()
        self.install(self.p)

    def install(self, p):
        p.bin.parent.mkdir(parents=True)
        p.bin.write_bytes(b"hub")
        hublocal.write_env(p, 8780)

    def patch(self, obj, name, value):
        pt = mock.patch.object(obj, name, value)
        pt.start()
        self.addCleanup(pt.stop)


@unittest.skipUnless(os.name == "nt", "the registry is Windows only")
class WindowsTests(AutostartCase):
    system = "windows"

    def setUp(self):
        super().setUp()
        self.patch(hubautostart, "RUN_KEY", TEST_KEY + r"\Run")
        self.patch(hubautostart, "APPROVED_KEY", TEST_KEY + r"\Approved")
        self.addCleanup(self.drop_keys)

    def drop_keys(self):
        import winreg
        for key in (TEST_KEY + r"\Run", TEST_KEY + r"\Approved", TEST_KEY):
            try:
                winreg.DeleteKey(winreg.HKEY_CURRENT_USER, key)
            except FileNotFoundError:
                pass

    def value(self):
        import winreg
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, hubautostart.RUN_KEY) as key:
            return winreg.QueryValueEx(key, "FlagmanHub")[0]

    def approve(self, first_byte):
        import winreg
        with winreg.CreateKey(winreg.HKEY_CURRENT_USER, hubautostart.APPROVED_KEY) as key:
            winreg.SetValueEx(key, "FlagmanHub", 0, winreg.REG_BINARY, bytes([first_byte]) + b"\0" * 11)

    def test_enable_disable_state(self):
        self.assertEqual(hubautostart.state(self.p), "off")
        self.assertFalse(hubautostart.disable(self.p))
        hubautostart.enable(self.p)
        self.assertEqual(hubautostart.state(self.p), "on")
        launcher = self.p.root / "autostart.pyw"
        self.assertTrue(launcher.is_file())
        self.assertTrue(self.value().lower().endswith('pythonw.exe" -i "%s"' % str(launcher).lower()))
        hubautostart.enable(self.p)  # again: the same entry
        self.assertTrue(hubautostart.disable(self.p))
        self.assertEqual(hubautostart.state(self.p), "off")
        self.assertFalse(launcher.exists())

    def test_blocked_in_startup_apps(self):
        hubautostart.enable(self.p)
        self.approve(3)
        self.assertEqual(hubautostart.state(self.p), "blocked")
        self.approve(2)
        self.assertEqual(hubautostart.state(self.p), "on")

    def test_broken_when_python_is_gone(self):
        hubautostart.enable(self.p)
        import winreg
        with winreg.CreateKey(winreg.HKEY_CURRENT_USER, hubautostart.RUN_KEY) as key:
            winreg.SetValueEx(key, "FlagmanHub", 0, winreg.REG_SZ,
                              r'"C:\gone\pythonw.exe" -I "%s"' % (self.p.root / "autostart.pyw"))
        self.assertEqual(hubautostart.state(self.p), "broken")
        hubautostart.enable(self.p)
        self.assertEqual(hubautostart.state(self.p), "on")
        (self.p.root / "autostart.pyw").unlink()
        self.assertEqual(hubautostart.state(self.p), "broken")

    def test_paths_with_spaces_and_cyrillic(self):
        p = hublocal.Paths(Path(self._home_dir()) / "Иван Петров" / "hub")
        self.install(p)
        hubautostart.enable(p)
        self.assertEqual(hubautostart.state(p), "on")
        self.assertIn('"%s"' % (p.root / "autostart.pyw"), self.value())

    def test_no_pythonw(self):
        self.patch(hubautostart, "_pythonw", lambda: None)
        with self.assertRaisesRegex(HubFailure, "pythonw"):
            hubautostart.enable(self.p)
        self.assertEqual(hubautostart.state(self.p), "off")

    def _home_dir(self):
        return self.p.root.parent


class LauncherTests(AutostartCase):
    """autostart.pyw itself, run here with a fake Popen."""

    system = "windows"

    def launch(self, env=None):
        calls = []

        def popen(args, **kw):
            calls.append((args, kw))
            return mock.Mock(pid=4242)
        path = str(self.p.root / "autostart.pyw")
        with mock.patch.object(subprocess, "Popen", popen), mock.patch.dict(os.environ, env or {}):
            exec(compile(hubautostart.LAUNCHER, path, "exec"), {"__file__": path, "__name__": "__main__"})
        return calls

    def free_port(self):
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            return s.getsockname()[1]

    def test_launcher_starts_the_hub(self):
        hublocal.write_env(self.p, self.free_port())
        calls = self.launch()
        self.assertEqual(len(calls), 1)
        args, kw = calls[0]
        self.assertEqual(args, [str(self.p.root / "bin" / "flagman-hub.exe"), "serve"])
        self.assertEqual(kw["cwd"], str(self.p.root))
        self.assertTrue(kw["creationflags"] & 0x8000000)  # CREATE_NO_WINDOW
        self.assertEqual(self.p.pid.read_text(), "4242\n")

    def test_launcher_leaves_a_running_hub_alone(self):
        self.p.pid.write_text("7\n")
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            s.listen()
            hublocal.write_env(self.p, s.getsockname()[1])
            self.assertEqual(self.launch(), [])
        self.assertEqual(self.p.pid.read_text(), "7\n")

    def test_launcher_drops_the_persons_settings(self):
        hublocal.write_env(self.p, self.free_port())
        (_, kw), = self.launch({"FLAGMAN_HUB_OIDC_ISSUER": "https://x", "FLAGMAN_HUB_LOCAL": "0", "KEEP": "1"})
        ours = {k: v for k, v in kw["env"].items() if k.upper().startswith("FLAGMAN_HUB_")}
        self.assertEqual(ours, {"FLAGMAN_HUB_CONFIG": str(self.p.env)})
        self.assertEqual(kw["env"]["KEEP"], "1")

    def test_launcher_without_an_installed_hub_does_nothing(self):
        self.p.env.unlink()
        self.assertEqual(self.launch(), [])


class MacTests(AutostartCase):
    system = "darwin"

    def test_launch_agent(self):
        self.assertEqual(hubautostart.state(self.p), "off")
        hubautostart.enable(self.p)
        path = Path.home() / "Library" / "LaunchAgents" / "io.github.makspost5.flagman-hub.plist"
        plist = plistlib.loads(path.read_bytes())
        self.assertEqual(plist["ProgramArguments"], [str(self.p.bin), "serve"])
        self.assertEqual(plist["EnvironmentVariables"], {"FLAGMAN_HUB_CONFIG": str(self.p.env)})
        self.assertIs(plist["RunAtLoad"], True)
        self.assertNotIn("KeepAlive", plist)
        self.assertEqual(plist["StandardOutPath"], str(self.p.log))
        self.assertEqual(hubautostart.state(self.p), "on")
        self.assertTrue(hubautostart.disable(self.p))
        self.assertFalse(path.exists())
        self.assertFalse(hubautostart.disable(self.p))


class LinuxTests(AutostartCase):
    system = "linux"

    def setUp(self):
        super().setUp()
        os.environ.pop("XDG_CONFIG_HOME", None)
        self.units = Path.home() / ".config" / "systemd" / "user"
        self.calls = []
        self.patch(hubautostart, "_systemctl", self._systemctl)

    def _systemctl(self, *args):
        self.calls.append(args)
        wants = self.units / "default.target.wants"
        if args[0] == "enable":
            wants.mkdir(exist_ok=True)
            (wants / "flagman-hub.service").write_text("")
        elif args[0] == "disable":
            (wants / "flagman-hub.service").unlink()

    def test_systemd_unit(self):
        self.assertEqual(hubautostart.state(self.p), "off")
        hubautostart.enable(self.p)
        text = (self.units / "flagman-hub.service").read_text(encoding="utf-8")
        self.assertIn("ExecStart=%s serve\n" % hubautostart._quote(str(self.p.bin)), text)
        self.assertIn("Environment=%s\n" % hubautostart._quote("FLAGMAN_HUB_CONFIG=%s" % self.p.env), text)
        self.assertIn("WantedBy=default.target\n", text)
        self.assertNotIn("Restart=", text)
        self.assertEqual(self.calls, [("enable", "flagman-hub.service")])
        self.assertEqual(hubautostart.state(self.p), "on")
        (self.units / "default.target.wants" / "flagman-hub.service").unlink()
        self.assertEqual(hubautostart.state(self.p), "blocked")
        (self.units / "default.target.wants" / "flagman-hub.service").write_text("")
        self.assertTrue(hubautostart.disable(self.p))
        self.assertEqual(hubautostart.state(self.p), "off")

    def test_quote(self):
        self.assertEqual(hubautostart._quote('/home/a b/50%/"x"\\z'), '"/home/a b/50%%/\\"x\\"\\\\z"')

    def test_no_systemd(self):
        def missing(*args):
            raise HubFailure("this system has no systemd user services")
        self.patch(hubautostart, "_systemctl", missing)
        with self.assertRaisesRegex(HubFailure, "systemd"):
            hubautostart.enable(self.p)
        self.assertEqual(hubautostart.state(self.p), "off")  # nothing half done is left


class OtherSystemTests(AutostartCase):
    system = "freebsd"

    def test_unsupported(self):
        with self.assertRaisesRegex(HubFailure, "freebsd"):
            hubautostart.enable(self.p)
        self.assertEqual(hubautostart.state(self.p), "off")
        self.assertFalse(hubautostart.disable(self.p))

    def test_system_names(self):
        for platform, name in (("win32", "windows"), ("darwin", "darwin"), ("linux", "linux")):
            with mock.patch.object(sys, "platform", platform):
                self.assertEqual(self._real_system(), name)

    def _real_system(self):
        import importlib.util
        spec = importlib.util.find_spec("taskgraph.hubautostart")
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        return module._system()


if __name__ == "__main__":
    unittest.main()
