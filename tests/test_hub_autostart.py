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

    def test_store_python(self):
        # its registry writes go to a private copy that Windows does not read at login
        store = r"C:\Program Files\WindowsApps\PythonSoftwareFoundation.Python.3.12_3.12.2800.0_x64__q"
        with mock.patch.object(sys, "base_prefix", store):
            with self.assertRaisesRegex(HubFailure, "Microsoft Store.*python.org"):
                hubautostart.enable(self.p)
        self.assertEqual(hubautostart.state(self.p), "off")

    def test_a_command_too_long_for_the_run_key(self):
        self.patch(hubautostart, "_pythonw", lambda: Path("C:/" + "p" * 250 + "/pythonw.exe"))
        with self.assertRaisesRegex(HubFailure, "260"):
            hubautostart.enable(self.p)
        self.assertEqual(hubautostart.state(self.p), "off")
        self.assertFalse((self.p.root / "autostart.pyw").exists())

    def _home_dir(self):
        return self.p.root.parent


class LauncherTests(AutostartCase):
    """autostart.pyw itself, run here with a fake Popen."""

    system = "windows"

    def launch(self, env=None, ends=None, meanwhile=None):
        """Run the launcher; its hub ends with the code `ends` (None: it keeps running)."""
        calls = []

        class Hub:
            pid = 4242

            def wait(self, timeout):
                if meanwhile:
                    meanwhile()
                if ends is None:
                    raise subprocess.TimeoutExpired("flagman-hub", timeout)
                return ends

        def popen(args, **kw):
            calls.append((args, kw))
            return Hub()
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

    def test_launcher_whose_hub_lost_the_port_gives_hub_pid_back(self):
        hublocal.write_env(self.p, self.free_port())
        self.p.pid.write_text("77\n")
        self.launch(ends=1)
        self.assertEqual(self.p.pid.read_text(), "77\n")
        self.p.pid.unlink()
        self.launch(ends=1)
        self.assertFalse(self.p.pid.exists())
        self.launch(ends=1, meanwhile=lambda: self.p.pid.write_text("88\n"))  # fm wrote its own since
        self.assertEqual(self.p.pid.read_text(), "88\n")

    def test_launcher_drops_the_persons_settings(self):
        hublocal.write_env(self.p, self.free_port())
        (_, kw), = self.launch({"FLAGMAN_HUB_OIDC_ISSUER": "https://x", "FLAGMAN_HUB_LOCAL": "0", "KEEP": "1"})
        ours = {k: v for k, v in kw["env"].items() if k.upper().startswith("FLAGMAN_HUB_")}
        self.assertEqual(ours, {"FLAGMAN_HUB_CONFIG": str(self.p.env)})
        self.assertEqual(kw["env"]["KEEP"], "1")

    def test_launcher_without_an_installed_hub_does_nothing(self):
        self.p.env.unlink()
        self.assertEqual(self.launch(), [])


class ShellLauncherTests(AutostartCase):
    """autostart.sh itself (macOS and Linux), with a hub that writes down how it was started."""

    system = "linux"

    def setUp(self):
        super().setUp()
        self.script = self.p.root / "autostart.sh"
        helpers.write_script(self.script, hubautostart.SHELL_LAUNCHER)
        helpers.write_script(self.p.root / "bin" / "flagman-hub",
                             '#!/bin/sh\necho "started $1 $$"\nenv | grep ^FLAGMAN_HUB_\n')

    def launch(self, **env):
        subprocess.run([helpers.find_bash(), self.script.as_posix()], env=dict(os.environ, **env), check=True,
                       cwd=str(self.tmp), timeout=60)
        return self.p.log.read_text(encoding="utf-8") if self.p.log.exists() else ""

    def test_starts_the_hub_with_its_own_settings_only(self):
        log = self.launch(FLAGMAN_HUB_OIDC_ISSUER="https://x", FLAGMAN_HUB_DATA_DIR="/elsewhere")
        lines = log.splitlines()
        self.assertEqual(lines[0], "started serve " + self.p.pid.read_text().strip())  # exec: one process
        self.assertEqual(len(lines), 2, log)
        self.assertTrue(lines[1].startswith("FLAGMAN_HUB_CONFIG="), log)
        self.assertTrue(lines[1].endswith("/hub.env"), log)

    @unittest.skipUnless(sys.platform == "linux", "needs a process that ps calls flagman-hub")
    def test_leaves_a_hub_that_fm_just_started(self):
        name = self.tmp / "flagman-hub"
        name.symlink_to("/bin/sh")
        fm = subprocess.Popen([str(name), "-c", "sleep 20; true"])
        self.addCleanup(fm.wait)
        self.addCleanup(fm.kill)
        self.p.pid.write_text("%d\n" % fm.pid)
        self.assertEqual(self.launch(), "")
        self.assertEqual(self.p.pid.read_text(), "%d\n" % fm.pid)

    def test_after_a_restart_an_old_pid_is_nobody(self):
        self.p.pid.write_text("999999\n")
        self.assertIn("started serve", self.launch())


class MacTests(AutostartCase):
    system = "darwin"

    def setUp(self):
        super().setUp()
        self.disabled = ""
        self.patch(hubautostart, "_launchctl_disabled", lambda: self.disabled)

    def test_launch_agent(self):
        self.assertEqual(hubautostart.state(self.p), "off")
        hubautostart.enable(self.p)
        path = Path.home() / "Library" / "LaunchAgents" / "io.github.makspost5.flagman-hub.plist"
        plist = plistlib.loads(path.read_bytes())
        self.assertEqual(plist["ProgramArguments"], ["/bin/sh", str(self.p.root / "autostart.sh")])
        self.assertIs(plist["RunAtLoad"], True)
        self.assertNotIn("KeepAlive", plist)
        self.assertEqual((self.p.root / "autostart.sh").read_text(encoding="utf-8"), hubautostart.SHELL_LAUNCHER)
        self.assertEqual(hubautostart.state(self.p), "on")
        self.assertTrue(hubautostart.disable(self.p))
        self.assertFalse(path.exists())
        self.assertFalse((self.p.root / "autostart.sh").exists())
        self.assertFalse(hubautostart.disable(self.p))

    def test_turned_off_in_launchd(self):
        hubautostart.enable(self.p)
        for line, state in (('"io.github.makspost5.flagman-hub" => disabled', "blocked"),
                            ('"io.github.makspost5.flagman-hub" => true', "blocked"),
                            ('"io.github.makspost5.flagman-hub" => enabled', "on"),
                            ('"io.github.makspost5.flagman-hub" => false', "on"),
                            ('"com.example.other" => disabled', "on")):
            with self.subTest(line=line):
                self.disabled = "disabled services = {\n\t\t%s\n\t}\n" % line
                self.assertEqual(hubautostart.state(self.p), state)

    def test_broken(self):
        hubautostart.enable(self.p)
        (self.p.root / "autostart.sh").unlink()
        self.assertEqual(hubautostart.state(self.p), "broken")


class LinuxTests(AutostartCase):
    system = "linux"

    def setUp(self):
        super().setUp()
        os.environ.pop("XDG_CONFIG_HOME", None)
        self.units = Path.home() / ".config" / "systemd" / "user"
        self.unit = self.units / "flagman-hub.service"
        self.link = self.units / "default.target.wants" / "flagman-hub.service"
        self.calls = []

    def systemd(self):
        def systemctl(*args):
            self.calls.append(args)
            if args[0] == "enable":
                self.link.parent.mkdir(exist_ok=True)
                self.link.write_text("")
            elif args[0] == "disable":
                self.link.unlink()
        self.patch(hubautostart, "_systemctl", systemctl)

    def no_systemd(self):
        """The real _systemctl on a machine without systemctl."""
        self.patch(subprocess, "run", mock.Mock(side_effect=FileNotFoundError("systemctl")))

    def test_systemd_unit(self):
        self.systemd()
        self.assertEqual(hubautostart.state(self.p), "off")
        hubautostart.enable(self.p)
        text = self.unit.read_text(encoding="utf-8")
        self.assertIn("ExecStart=/bin/sh %s\n" % hubautostart._quote(str(self.p.root / "autostart.sh")), text)
        # the hub opens the browser to sign the person in; a stop of the hub must not close it
        self.assertIn("\nKillMode=process\n", text)
        # and a browser tab that ran out of memory must not stop the hub
        self.assertIn("\nOOMPolicy=continue\n", text)
        self.assertIn("WantedBy=default.target\n", text)
        self.assertNotIn("Restart=", text)
        self.assertEqual(self.calls, [("enable", "flagman-hub.service")])
        self.assertEqual(hubautostart.state(self.p), "on")
        self.link.unlink()
        self.assertEqual(hubautostart.state(self.p), "blocked")
        self.link.write_text("")
        self.assertTrue(hubautostart.disable(self.p))
        self.assertEqual(hubautostart.state(self.p), "off")
        self.assertFalse((self.p.root / "autostart.sh").exists())

    def test_quote(self):
        self.assertEqual(hubautostart._quote('/home/a b/50%/"x"\\z'), '"/home/a b/50%%/\\"x\\"\\\\z"')

    def test_no_systemd(self):
        self.no_systemd()
        with self.assertRaisesRegex(HubFailure, "systemd"):
            hubautostart.enable(self.p)
        self.assertEqual(hubautostart.state(self.p), "off")  # nothing half done is left
        self.assertFalse(self.unit.exists())

    def test_systemctl_that_fails(self):
        self.patch(subprocess, "run", lambda *a, **kw: mock.Mock(returncode=1, stderr=b"no user bus\n"))
        with self.assertRaisesRegex(HubFailure, "no user bus"):
            hubautostart.enable(self.p)

    def test_a_failed_update_keeps_what_worked(self):
        self.systemd()
        hubautostart.enable(self.p)
        self.no_systemd()
        self.patch(hubautostart, "_systemctl", self._fail)  # e.g. over ssh, without a user bus
        with self.assertRaises(HubFailure):
            hubautostart.enable(self.p)
        self.assertEqual(hubautostart.state(self.p), "on")

    def _fail(self, *args):
        raise HubFailure("no user bus")

    def test_disable_without_a_user_bus(self):
        self.systemd()
        hubautostart.enable(self.p)
        self.patch(hubautostart, "_systemctl", self._fail)
        self.assertTrue(hubautostart.disable(self.p))
        self.assertFalse(self.unit.exists())
        self.assertFalse(self.link.exists())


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
