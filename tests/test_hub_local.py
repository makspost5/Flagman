"""Tests for the local hub: fm hub install, start, stop, status, open, uninstall, and fm
starting a stopped local hub when it needs it."""
from __future__ import annotations

import base64
import hashlib
import io
import os
import socket
import tarfile
import zipfile
from pathlib import Path
from unittest import mock

from tests import ecdsa_testkey, helpers
from tests.test_hub_client import HubTestCase, run

from taskgraph import hubautostart, hubhome, hublocal, hubverify

FIX = helpers.ROOT / "tests" / "fixtures" / "hubverify"
VERSION = "2.0.0"
RELEASES = "https://github.com/makspost5/Flagman/releases/download/v2.0.0/"


def make_archive(tag: str, payload: bytes = b"#!hub binary", members: dict | None = None) -> tuple:
    """(file name, bytes) of a release archive for `tag` with the hub binary in it."""
    ext = "zip" if tag.startswith("windows") else "tar.gz"
    top = "flagman-hub_%s_%s" % (VERSION, tag)
    binary = "flagman-hub.exe" if tag.startswith("windows") else "flagman-hub"
    files = members if members is not None else {top + "/" + binary: payload, top + "/LICENSE": b"MIT"}
    buf = io.BytesIO()
    if ext == "zip":
        with zipfile.ZipFile(buf, "w") as z:
            for name, data in files.items():
                z.writestr(name, data)
    else:
        with tarfile.open(fileobj=buf, mode="w:gz") as t:
            for name, data in files.items():
                info = tarfile.TarInfo(name)
                info.size = len(data)
                t.addfile(info, io.BytesIO(data))
    return "%s.%s" % (top, ext), buf.getvalue()


def signed_sums(entries: dict) -> tuple:
    sums = "".join("%s  %s\n" % (hashlib.sha256(data).hexdigest(), name)
                   for name, data in entries.items()).encode()
    return sums, base64.b64encode(ecdsa_testkey.sign(sums))


def free_port_pair() -> int:
    """A port on 127.0.0.1 that is free, with the one after it free too."""
    for _ in range(50):
        with socket.socket() as a:
            a.bind(("127.0.0.1", 0))
            port = a.getsockname()[1]
            if port >= 65535:
                continue
            with socket.socket() as b:
                try:
                    b.bind(("127.0.0.1", port + 1))
                except OSError:
                    continue
        return port
    raise RuntimeError("no two free ports in a row on 127.0.0.1")


class LocalTestCase(HubTestCase):
    """A temporary home; releases signed by the test key; the hub process not started."""

    tag = "linux_amd64"

    def setUp(self):
        super().setUp()
        self.patch(hubverify, "KEY_FILE", FIX / "test.pub")
        self.patch(hublocal, "platform_tag", lambda: self.tag)
        self.patch(hublocal, "start_hub", self._start)
        self.patch(hublocal, "login_by_key", self._login)
        self.patch(hublocal, "fetch", self._fetch)
        self.started, self.logins, self.fetched = [], [], []
        # not 8780: a real local hub of the person running the tests may be on it
        self.port = free_port_pair()  # the next one too: a busy port moves the hub to it
        self.patch(hublocal, "DEFAULT_PORT", self.port)
        self.release()

    def patch(self, obj, name, value):
        p = mock.patch.object(obj, name, value)
        p.start()
        self.addCleanup(p.stop)

    def release(self, **kw):
        """Publish a release for self.tag at the fake download URL."""
        name, data = make_archive(self.tag, **kw)
        sums, sig = signed_sums({name: data, "other.zip": b"x"})
        self.files = {RELEASES + name: data, RELEASES + "SHA256SUMS": sums,
                      RELEASES + "SHA256SUMS.sig": sig}
        self.archive_name, self.archive = name, data
        return name, data, sums, sig

    def _fetch(self, url):
        self.fetched.append(url)
        if url not in self.files:
            raise hublocal.HubFailure("404 for %s" % url)
        return self.files[url]

    def _start(self, p):
        self.started.append(p)
        return "http://127.0.0.1:%s" % hublocal.read_env(p)["FLAGMAN_HUB_ADDR"].rsplit(":", 1)[1]

    def _login(self, url, user_agent):
        self.logins.append(url)

    def install(self, *args):
        return run(["hub", "install", *args])

    @property
    def paths(self):
        return hublocal.paths()


class InstallTests(LocalTestCase):
    def test_install_local_downloads_verifies_and_writes(self):
        code, out, err = self.install("--local", "--release", VERSION)
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(sorted(self.fetched), sorted(self.files))
        p = self.paths
        self.assertEqual(p.bin.read_bytes(), b"#!hub binary")
        self.assertEqual(hublocal.read_env(p), {
            "FLAGMAN_HUB_LOCAL": "1", "FLAGMAN_HUB_ADDR": "127.0.0.1:%d" % self.port,
            "FLAGMAN_HUB_DATA_DIR": str(p.data)})
        self.assertEqual(len(self.started), 1)
        self.assertEqual(self.logins, ["http://127.0.0.1:%d" % self.port])
        self.assertEqual(hubhome.load_config(), {"hub": "http://127.0.0.1:%d" % self.port, "local": True})
        self.assertIn("ok: ", out)
        self.assertIn("fm hub open", out)

    def test_version_defaults_to_the_plugin(self):
        with mock.patch.object(hublocal, "plugin_version", lambda: VERSION):
            code, out, err = self.install("--local")
        self.assertEqual((code, err), (0, ""))

    def assert_refused(self, code, err, text):
        self.assertEqual(code, 1)
        self.assertIn(text, err)
        self.assertFalse(self.paths.bin.exists())
        self.assertEqual(self.started, [])

    def test_bad_signature(self):
        self.files[RELEASES + "SHA256SUMS.sig"] = base64.b64encode(ecdsa_testkey.sign(b"other"))
        code, out, err = self.install("--local", "--release", VERSION)
        self.assert_refused(code, err, "signature")

    def test_hash_mismatch(self):
        self.files[RELEASES + self.archive_name] = self.archive + b"!"
        code, out, err = self.install("--local", "--release", VERSION)
        self.assert_refused(code, err, "SHA-256")

    def test_name_missing_from_sums(self):
        sums, sig = signed_sums({"other.zip": b"x"})
        self.files[RELEASES + "SHA256SUMS"], self.files[RELEASES + "SHA256SUMS.sig"] = sums, sig
        code, out, err = self.install("--local", "--release", VERSION)
        self.assert_refused(code, err, "not listed")

    def test_archive_traversal(self):
        self.release(members={"../evil": b"x", "/abs": b"y"})
        code, out, err = self.install("--local", "--release", VERSION)
        self.assert_refused(code, err, "flagman-hub")
        self.assertFalse((self.tmp / "evil").exists())
        self.assertFalse((self.paths.root.parent / "evil").exists())

    def test_archive_without_binary(self):
        self.release(members={"flagman-hub_2.0.0_linux_amd64/LICENSE": b"MIT"})
        code, out, err = self.install("--local", "--release", VERSION)
        self.assert_refused(code, err, "flagman-hub")

    def test_binary_that_is_a_link(self):
        name = "flagman-hub_2.0.0_linux_amd64.tar.gz"
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w:gz") as t:
            info = tarfile.TarInfo("flagman-hub_2.0.0_linux_amd64/flagman-hub")
            info.type, info.linkname = tarfile.SYMTYPE, "/etc/passwd"
            t.addfile(info)
        data = buf.getvalue()
        sums, sig = signed_sums({name: data})
        self.files = {RELEASES + name: data, RELEASES + "SHA256SUMS": sums, RELEASES + "SHA256SUMS.sig": sig}
        code, out, err = self.install("--local", "--release", VERSION)
        self.assert_refused(code, err, "flagman-hub")

    def test_windows_zip(self):
        self.tag = "windows_amd64"
        self.release(payload=b"MZ hub")
        code, out, err = self.install("--local", "--release", VERSION)
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.paths.bin.read_bytes(), b"MZ hub")

    def test_from_file(self):
        name, data, sums, sig = self.release()
        d = self.tmp / "offline"
        d.mkdir()
        (d / name).write_bytes(data)
        (d / "SHA256SUMS").write_bytes(sums)
        (d / "SHA256SUMS.sig").write_bytes(sig)
        code, out, err = self.install("--local", "--from", str(d / name))
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.fetched, [])
        (d / "SHA256SUMS").unlink()
        code, out, err = self.install("--local", "--from", str(d / name))
        self.assertEqual(code, 1)
        self.assertIn("SHA256SUMS", err)

    def test_port_busy(self):
        with socket.socket() as s:
            s.bind(("127.0.0.1", self.port))
            s.listen()
            code, out, err = self.install("--local", "--release", VERSION)
            self.assertEqual((code, err), (0, ""))
            self.assertNotEqual(hublocal.read_env(self.paths)["FLAGMAN_HUB_ADDR"], "127.0.0.1:%d" % self.port)
            code, out, err = self.install("--local", "--release", VERSION, "--port", str(self.port))
            self.assertEqual(code, 1)
            self.assertIn(str(self.port), err)

    def test_port_option(self):
        code, out, err = self.install("--local", "--release", VERSION, "--port", "9871")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(hublocal.read_env(self.paths)["FLAGMAN_HUB_ADDR"], "127.0.0.1:9871")

    def test_other_hub_needs_switch(self):
        hubhome.save_config({"hub": "https://hub.example.com"})
        code, out, err = self.install("--local", "--release", VERSION)
        self.assertEqual(code, 1)
        self.assertIn("--switch", err)
        self.assertEqual(self.started, [])
        code, out, err = self.install("--local", "--release", VERSION, "--switch")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(hubhome.load_config()["hub"], "http://127.0.0.1:%d" % self.port)

    def test_unsupported_platform(self):
        def nope():
            raise hublocal.HubFailure("no hub binary for this machine (freebsd_amd64); see docs/hub")
        with mock.patch.object(hublocal, "platform_tag", nope):
            code, out, err = self.install("--local", "--release", VERSION)
        self.assertEqual(code, 1)
        self.assertIn("docs/hub", err)

    def test_platform_tag(self):
        with mock.patch("platform.machine", lambda: "AMD64"), mock.patch("sys.platform", "win32"):
            self.assertEqual(hublocal._platform_tag(), "windows_amd64")
        with mock.patch("platform.machine", lambda: "aarch64"), mock.patch("sys.platform", "linux"):
            self.assertEqual(hublocal._platform_tag(), "linux_arm64")
        with mock.patch("platform.machine", lambda: "arm64"), mock.patch("sys.platform", "darwin"):
            self.assertEqual(hublocal._platform_tag(), "darwin_arm64")
        with mock.patch("platform.machine", lambda: "x86_64"), mock.patch("sys.platform", "darwin"):
            with self.assertRaisesRegex(hublocal.HubFailure, "docs/hub"):
                hublocal._platform_tag()

    def test_team(self):
        code, out, err = self.install("--team", "https://hub.example.com")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(hubhome.load_config(), {"hub": "https://hub.example.com"})
        self.assertIn("fm hub login https://hub.example.com", out)
        self.assertEqual(self.fetched, [])

    def test_no_mode_without_tty(self):
        with mock.patch("sys.stdin", io.StringIO("")):
            code, out, err = self.install()
        self.assertEqual(code, 2)
        self.assertIn("--local", err)
        self.assertIn("--team", err)

    def test_new_key(self):
        self.install("--local", "--release", VERSION)
        key = self.paths.data / "local-owner.key"
        key.write_text("k" * 43)
        self.install("--local", "--release", VERSION)
        self.assertTrue(key.exists())
        self.install("--local", "--release", VERSION, "--new-key")
        self.assertFalse(key.exists())

    def test_reinstall_running(self):
        self.install("--local", "--release", VERSION)
        calls = []
        self.patch(hublocal, "is_running", lambda p: True)
        self.patch(hublocal, "backup", lambda p: calls.append("backup"))
        self.patch(hublocal, "stop_hub", lambda p, err=None: calls.append("stop") or True)
        self.release(payload=b"new binary")
        code, out, err = self.install("--local", "--release", VERSION)
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(calls, ["backup", "stop"])
        self.assertEqual(self.paths.bin.read_bytes(), b"new binary")
        self.assertEqual(len(self.started), 2)
        self.assertEqual(hublocal.read_env(self.paths)["FLAGMAN_HUB_ADDR"], "127.0.0.1:%d" % self.port)


class FakeAutostart:
    """hubautostart without the system: what was turned on and off."""

    def __init__(self, case):
        self.now, self.calls, self.fails = "off", [], False
        for name in ("enable", "disable", "state"):
            p = mock.patch.object(hubautostart, name, getattr(self, name))
            p.start()
            case.addCleanup(p.stop)

    def enable(self, p):
        self.calls.append("enable")
        if self.fails:
            raise hublocal.HubFailure("no startup entries here")
        if self.now != "blocked":
            self.now = "on"

    def disable(self, p):
        self.calls.append("disable")
        was, self.now = self.now, "off"
        return was != "off"

    def state(self, p):
        return self.now


class InstallAutostartTests(LocalTestCase):
    """The hub starts at login only after the person said yes."""

    def setUp(self):
        super().setUp()
        self.auto = FakeAutostart(self)
        self.asked = []

    def on_terminal(self, answer):
        """fm hub install --local in a terminal, where the person answers `answer`."""
        def ask(prompt=""):
            self.asked.append(prompt)
            if isinstance(answer, BaseException):
                raise answer
            return answer
        stdin = io.StringIO("")
        stdin.isatty = lambda: True
        with mock.patch("sys.stdin", stdin), mock.patch("builtins.input", ask):
            return self.install("--local", "--release", VERSION)

    def decision(self):
        return hubhome.load_config().get("autostart")

    def test_asks_on_a_terminal(self):
        code, out, err = self.on_terminal("y")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.asked, ["Start the hub when you log in to this computer? [y/N] "])
        self.assertEqual(self.auto.calls, ["enable"])
        self.assertIs(self.decision(), True)
        self.assertIn("fm hub autostart off", out)

    def test_enter_means_no(self):
        for answer in ("", "n", "maybe"):
            with self.subTest(answer=answer):
                config = hubhome.load_config() or {}
                config.pop("autostart", None)
                hubhome.save_config(config)
                code, out, err = self.on_terminal(answer)
                self.assertEqual((code, err), (0, ""))
                self.assertNotIn("enable", self.auto.calls)
                self.assertIs(self.decision(), False)

    def test_no_answer_decides_nothing(self):
        code, out, err = self.on_terminal(EOFError())
        self.assertEqual((code, err), (0, ""))
        self.assertIsNone(self.decision())
        self.assertEqual(self.auto.calls, [])

    def test_no_terminal_changes_nothing(self):
        code, out, err = self.install("--local", "--release", VERSION)
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.auto.calls, [])
        self.assertIsNone(self.decision())
        self.assertIn("autostart: off; to start the hub when you log in: fm hub autostart on\n", out)

    def test_flags(self):
        code, out, err = self.install("--local", "--release", VERSION, "--autostart")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual((self.auto.now, self.decision()), ("on", True))
        code, out, err = self.install("--local", "--release", VERSION, "--no-autostart")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual((self.auto.now, self.decision()), ("off", False))

    def test_both_flags_are_a_usage_error(self):
        code, out, err = self.install("--local", "--autostart", "--no-autostart")
        self.assertEqual(code, 2)
        self.assertEqual(self.started, [])

    def test_update_keeps_the_decision(self):
        self.on_terminal("y")
        self.asked.clear()
        self.auto.calls.clear()
        self.assertEqual(self.on_terminal("n")[0], 0)
        self.assertEqual((self.asked, self.auto.calls, self.decision()), ([], ["enable"], True))
        self.install("--local", "--release", VERSION, "--no-autostart")
        self.auto.calls.clear()
        self.assertEqual(self.on_terminal("y")[0], 0)
        self.assertEqual((self.asked, self.decision()), ([], False))
        self.assertNotIn("enable", self.auto.calls)

    def test_update_leaves_what_the_system_turned_off(self):
        self.on_terminal("y")
        self.asked.clear()
        self.auto.calls.clear()
        self.auto.now = "blocked"
        code, out, err = self.on_terminal("y")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual((self.asked, self.auto.calls, self.auto.now), ([], [], "blocked"))
        self.assertIn("startup settings", out)

    def test_the_flag_is_a_yes_also_when_the_system_turned_it_off(self):
        self.on_terminal("y")
        self.auto.calls.clear()
        self.auto.now = "blocked"
        self.install("--local", "--release", VERSION, "--autostart")
        self.assertEqual(self.auto.calls, ["enable"])

    def test_update_repairs_a_broken_entry(self):
        self.on_terminal("y")
        self.auto.now = "broken"
        self.install("--local", "--release", VERSION)
        self.assertEqual(self.auto.now, "on")

    def test_a_yes_without_its_entry_is_asked_again(self):
        # config.json came from another computer, or the person removed the entry by hand
        self.on_terminal("y")
        self.asked.clear()
        self.auto.calls.clear()
        self.auto.now = "off"
        code, out, err = self.install("--local", "--release", VERSION)
        self.assertEqual((code, err, self.auto.calls), (0, "", []))
        self.assertIsNone(self.decision())  # so the hook asks too
        hubhome.save_config(dict(hubhome.load_config(), autostart=True))
        self.on_terminal("n")
        self.assertEqual(len(self.asked), 1)
        self.assertNotIn("enable", self.auto.calls)
        self.assertIs(self.decision(), False)

    def test_ctrl_c_at_the_question_decides_nothing(self):
        code, out, err = self.on_terminal(KeyboardInterrupt())
        self.assertEqual((code, err), (0, ""))
        self.assertIsNone(self.decision())
        self.assertEqual(self.auto.calls, [])

    def test_config_that_cannot_be_saved_does_not_fail_the_install(self):
        with mock.patch.object(hublocal, "_save_autostart", side_effect=hubhome.HomeError("disk full")):
            code, out, err = self.install("--local", "--release", VERSION, "--autostart")
        self.assertEqual(code, 0)
        self.assertIn("warning: disk full", err)

    def test_failed_registration_does_not_fail_the_install(self):
        self.auto.fails = True
        code, out, err = self.install("--local", "--release", VERSION, "--autostart")
        self.assertEqual(code, 0)
        self.assertIn("warning: no startup entries here", err)
        self.assertIsNone(self.decision())

    def test_team_turns_it_off(self):
        self.install("--local", "--release", VERSION, "--autostart")
        code, out, err = self.install("--team", "https://hub.example.com")
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.auto.now, "off")
        self.assertIn("no longer starts", out)
        self.assertEqual(hubhome.load_config(), {"hub": "https://hub.example.com"})


KEY = "k" * 43


class FakeProc:
    def __init__(self, pid=4242, exit_code=None):
        self.pid, self.exit_code = pid, exit_code

    def poll(self):
        return self.exit_code


class ProcessTestCase(HubTestCase):
    """A local hub set up in the temporary home, served by a fake hub; no process is started."""

    def setUp(self):
        super().setUp()
        self.fake = self.hub()
        self.up = False
        self.stops = True
        self.spawned, self.killed, self.opened = [], [], []
        p = hublocal.paths()
        p.bin.parent.mkdir(parents=True)
        p.bin.write_bytes(b"hub")
        p.data.mkdir()
        (p.data / "local-owner.key").write_text(KEY + "\n")
        hublocal.write_env(p, int(self.fake.url.rsplit(":", 1)[1]))
        self.url = self.fake.url
        self.fake.handle("GET", "/readyz", lambda h, b, m: (200, {"status": "ok"}) if self.up
                         else (503, {"error": {"code": "unavailable", "message": "x"}}))
        self.fake.handle("POST", "/api/v1/local/shutdown", self._shutdown)
        self.fake.handle("POST", "/api/v1/local/signin-link", lambda h, b, m: self._keyed(
            h, (200, {"url": self.url + "/auth/local?code=abc", "expires_in": 120})))
        self.fake.handle("POST", "/api/v1/local/token", lambda h, b, m: self._keyed(
            h, (200, {"access_token": "fmh_at_" + "a" * 43, "token_type": "Bearer", "expires_in": 3600,
                      "refresh_token": "fmh_rt_" + "r" * 43, "user": {"id": "u_1", "login": "ivan", "name": None}})))
        for name, value in (("_spawn", self._spawn), ("_sleep", lambda s: self.clock.__setitem__(0, self.clock[0] + s)),
                            ("_now", lambda: self.clock[0]), ("_pid_alive", lambda pid: self.up),
                            ("_kill", self.killed.append),
                            ("_is_hub_process", lambda pid, p=None: True)):
            pt = mock.patch.object(hublocal, name, value)
            pt.start()
            self.addCleanup(pt.stop)
        pt = mock.patch("webbrowser.open", self.opened.append)
        pt.start()
        self.addCleanup(pt.stop)

    def _keyed(self, handler, answer):
        if handler.headers.get("Authorization") != "Local " + KEY:
            return 401, {"error": {"code": "unauthorized", "message": "key"}}
        return answer

    def _shutdown(self, h, b, m):
        if self.stops:
            self.up = False
        return self._keyed(h, (202, {"stopping": True}))

    def _spawn(self, p):
        self.spawned.append(p)
        self.up = True
        return FakeProc()

    def local_config(self):
        hubhome.save_config({"hub": self.url, "local": True})


class ProcessTests(ProcessTestCase):
    def test_start_writes_pid_and_waits_ready(self):
        code, out, err = run(["hub", "start"])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(len(self.spawned), 1)
        self.assertEqual(hublocal.paths().pid.read_text().strip(), "4242")
        self.assertIn("ok: ", out)
        self.assertIn(self.url, out)

    def test_start_already_running(self):
        self.up = True
        code, out, err = run(["hub", "start"])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.spawned, [])
        self.assertIn("ok: running", out)

    def test_start_process_dies(self):
        hublocal.paths().log.write_text("flagman-hub: config: FLAGMAN_HUB_ADDR is wrong\n")
        with mock.patch.object(hublocal, "_spawn", lambda p: FakeProc(exit_code=1)):
            code, out, err = run(["hub", "start"])
        self.assertEqual(code, 1)
        self.assertIn("FLAGMAN_HUB_ADDR is wrong", err)

    def test_start_times_out(self):
        with mock.patch.object(hublocal, "_spawn", lambda p: FakeProc()):
            code, out, err = run(["hub", "start"])
        self.assertEqual(code, 1)
        self.assertIn("15", err)

    def test_not_running_when_something_else_answers(self):
        with mock.patch("urllib.request.OpenerDirector.open",
                        side_effect=__import__("http.client").client.BadStatusLine("GET /readyz HTTP/1.1")):
            self.assertFalse(hublocal.is_running(hublocal.paths()))

    def test_start_without_install(self):
        hublocal.paths().bin.unlink()
        code, out, err = run(["hub", "start"])
        self.assertEqual(code, 1)
        self.assertIn("fm hub install --local", err)

    def test_start_refused_in_codex_command(self):
        with mock.patch("taskgraph.sandbox.in_codex_command", lambda: True):
            code, out, err = run(["hub", "start"])
        self.assertEqual(code, 1)
        self.assertIn("own terminal", err)
        self.assertEqual(self.spawned, [])

    def test_stop_uses_shutdown_endpoint(self):
        self.up = True
        hublocal.paths().pid.write_text("4242")
        code, out, err = run(["hub", "stop"])
        self.assertEqual((code, err), (0, ""))
        self.assertIn("POST /api/v1/local/shutdown", self.fake.routes())
        self.assertEqual(self.killed, [])
        self.assertFalse(hublocal.paths().pid.exists())

    def test_stop_falls_back_to_kill(self):
        self.up, self.stops = True, False
        hublocal.paths().pid.write_text("4242")
        code, out, err = run(["hub", "stop"])
        self.assertEqual(code, 0)
        self.assertEqual(self.killed, [4242])
        self.assertIn("warning:", err)

    def test_stop_does_not_kill_another_process(self):
        self.up, self.stops = True, False
        hublocal.paths().pid.write_text("4242")
        with mock.patch.object(hublocal, "_is_hub_process", lambda pid, p=None: False):
            code, out, err = run(["hub", "stop"])
        self.assertEqual(self.killed, [])
        self.assertEqual(code, 1)
        self.assertIn("4242", err)

    def test_stop_when_stopped(self):
        code, out, err = run(["hub", "stop"])
        self.assertEqual((code, err), (0, ""))
        self.assertIn("not running", out)

    def test_status_line(self):
        self.local_config()
        self.up = True
        with mock.patch.object(hublocal, "plugin_version", lambda: "9.9.9"):
            code, out, err = run(["hub", "status"])
        self.assertEqual(code, 0)
        self.assertIn("local hub: running at %s" % self.url, out)
        self.assertIn("fm hub install --local", out)  # 9.9.9 differs from the hub's version
        self.up = False
        code, out, err = run(["hub", "status"])
        self.assertIn("local hub: stopped", out)

    def test_open_print(self):
        self.local_config()
        self.up = True
        code, out, err = run(["hub", "open", "--print"])
        self.assertEqual((code, err), (0, ""))
        self.assertIn(self.url + "/auth/local?code=abc", out)
        self.assertEqual(self.opened, [])
        code, out, err = run(["hub", "open"])
        self.assertEqual(self.opened, [self.url + "/auth/local?code=abc"])

    def test_open_starts_a_stopped_hub(self):
        self.local_config()
        code, out, err = run(["hub", "open", "--print"])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(len(self.spawned), 1)

    def test_open_needs_a_local_hub(self):
        hubhome.save_config({"hub": "https://hub.example.com"})
        code, out, err = run(["hub", "open"])
        self.assertEqual(code, 1)
        self.assertIn("https://hub.example.com", err)

    def test_login_local_uses_key(self):
        self.local_config()
        self.up = True
        code, out, err = run(["hub", "login"])
        self.assertEqual((code, err), (0, ""), out)
        self.assertNotIn("POST /api/v1/device/code", self.fake.routes())
        self.assertEqual(hubhome.load_credentials()["user"]["login"], "ivan")
        self.assertIn("@ivan", out)

    def test_install_logs_in_with_the_key(self):
        self.up = True
        hublocal.login_by_key(self.url, "ua")
        creds = hubhome.load_credentials()
        self.assertEqual(creds["hub"], self.url)
        self.assertTrue(creds["refresh_token"].startswith("fmh_rt_"))

    def test_uninstall_keeps_data(self):
        self.local_config()
        self.up = True
        hublocal.login_by_key(self.url, "ua")
        code, out, err = run(["hub", "uninstall"])
        self.assertEqual((code, err), (0, ""))
        p = hublocal.paths()
        self.assertFalse(p.bin.exists())
        self.assertFalse(p.env.exists())
        self.assertTrue((p.data / "local-owner.key").exists())
        self.assertNotIn("hub", hubhome.load_config() or {})
        self.assertNotIn("local", hubhome.load_config() or {})
        self.assertIsNone(hubhome.load_credentials())
        self.assertIn("POST /api/v1/local/shutdown", self.fake.routes())

    def test_purge_needs_yes(self):
        self.local_config()
        with mock.patch("sys.stdin", io.StringIO("")):
            code, out, err = run(["hub", "uninstall", "--purge"])
        self.assertEqual(code, 2)
        self.assertTrue(hublocal.paths().data.exists())
        code, out, err = run(["hub", "uninstall", "--purge", "--yes"])
        self.assertEqual((code, err), (0, ""))
        self.assertFalse(hublocal.paths().data.exists())


class StartRaceTests(ProcessTestCase):
    """fm and the autostart may start the hub at the same moment: one of them finds the port taken."""

    def lose(self, winner_answers):
        polls = []

        class Proc(FakeProc):
            def poll(proc):
                polls.append(1)
                if winner_answers and len(polls) == 3:
                    self.up = True
                return 1
        hublocal.paths().pid.write_text("77\n")
        self.patch_spawn(lambda p: Proc(pid=4242))
        return hublocal.paths()

    def patch_spawn(self, spawn):
        pt = mock.patch.object(hublocal, "_spawn", spawn)
        pt.start()
        self.addCleanup(pt.stop)

    def test_start_loses_the_race(self):
        p = self.lose(winner_answers=True)
        self.assertEqual(hublocal.start_hub(p), self.url)
        self.assertEqual(p.pid.read_text(), "77\n")  # the winner's, not the one that ended

    def test_start_waits_for_a_hub_that_is_starting(self):
        # the usual order: the autostart's process is alive and does not answer yet
        p = hublocal.paths()
        p.pid.write_text("77\n")
        waits = []

        def sleep(seconds):
            waits.append(seconds)
            self.up = len(waits) >= 3
        with mock.patch.object(hublocal, "_pid_alive", lambda pid: pid == 77), \
                mock.patch.object(hublocal, "_sleep", sleep):
            self.assertEqual(hublocal.start_hub(p), self.url)
        self.assertEqual(self.spawned, [])
        self.assertEqual(p.pid.read_text(), "77\n")

    def test_start_that_fails_alone_is_an_error(self):
        p = self.lose(winner_answers=False)
        with self.assertRaisesRegex(hublocal.HubFailure, "stopped right after it started"):
            hublocal.start_hub(p)


class AutostartCommandTests(ProcessTestCase):
    def setUp(self):
        super().setUp()
        self.auto = FakeAutostart(self)
        self.local_config()

    def test_autostart_command(self):
        code, out, err = run(["hub", "autostart"])
        self.assertEqual((code, err), (0, ""))
        self.assertIn("autostart: off", out)
        self.assertNotIn("autostart", hubhome.load_config())
        code, out, err = run(["hub", "autostart", "on"])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.auto.now, "on")
        self.assertIs(hubhome.load_config()["autostart"], True)
        self.assertEqual(self.spawned, [])  # the next login starts it, not this command
        code, out, err = run(["hub", "autostart", "off"])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.auto.now, "off")
        self.assertIs(hubhome.load_config()["autostart"], False)
        self.assertEqual(run(["hub", "autostart", "maybe"])[0], 2)

    def test_failed_autostart_on_is_an_error(self):
        self.auto.fails = True
        code, out, err = run(["hub", "autostart", "on"])
        self.assertEqual(code, 1)
        self.assertIn("no startup entries here", err)
        self.assertNotIn("autostart", hubhome.load_config())

    def test_autostart_on_while_the_system_blocks_it(self):
        self.auto.now = "blocked"
        code, out, err = run(["hub", "autostart", "on"])
        self.assertEqual(code, 1)
        self.assertIn("startup settings", err)

    def test_autostart_needs_a_local_hub(self):
        hublocal.paths().bin.unlink()
        code, out, err = run(["hub", "autostart", "on"])
        self.assertEqual(code, 1)
        self.assertIn("fm hub install --local", err)
        self.assertEqual(self.auto.calls, [])

    def test_off_without_a_hub_writes_nothing(self):
        hubhome.config_path().unlink()
        code, out, err = run(["hub", "autostart", "off"])
        self.assertEqual((code, err), (0, ""))
        self.assertFalse(hubhome.hub_enabled())  # the hooks would think there is a hub

    def test_status_shows_autostart(self):
        for up in (True, False):
            self.up = up
            for state, text in (("on", "autostart: on"), ("off", "fm hub autostart on"),
                                ("blocked", "startup settings"), ("broken", "fm hub autostart on")):
                with self.subTest(up=up, state=state):
                    self.auto.now = state
                    code, out, err = run(["hub", "status"])
                    line = [l for l in out.splitlines() if "autostart: " in l]
                    self.assertEqual(len(line), 1, out)
                    self.assertIn(text, line[0])

    def test_uninstall_turns_it_off(self):
        run(["hub", "autostart", "on"])
        self.up = True
        code, out, err = run(["hub", "uninstall"])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.auto.now, "off")
        self.assertNotIn("autostart", hubhome.load_config() or {})


class ReviveTests(ProcessTestCase):
    def dead_url(self):
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            return "http://127.0.0.1:%d" % s.getsockname()[1]

    def test_client_revives_once_and_retries(self):
        from taskgraph import hubclient
        calls = []
        client = hubclient.Client(self.dead_url(), revive=lambda: calls.append(1) or setattr(client, "base", self.url))
        status, body, _ = client.request("GET", "/api/v1/info")
        self.assertEqual(status, 200)
        self.assertEqual(calls, [1])

    def test_client_gives_up_after_one_revive(self):
        from taskgraph import hubclient
        calls = []
        client = hubclient.Client(self.dead_url(), revive=lambda: calls.append(1))
        with self.assertRaises(hubclient.HubUnreachable):
            client.request("GET", "/api/v1/info")
        self.assertEqual(calls, [1])

    def test_reviver_starts_the_local_hub(self):
        self.local_config()
        revive = hublocal.reviver(hubhome.load_config())
        self.assertIsNotNone(revive)
        revive()
        self.assertEqual(len(self.spawned), 1)

    def test_no_reviver_for_a_team_hub(self):
        self.assertIsNone(hublocal.reviver({"hub": "https://hub.example.com"}))
        self.assertIsNone(hublocal.reviver({"hub": "http://127.0.0.1:1", "local": True}))  # not our hub.env
        self.assertIsNone(hublocal.reviver(None))

    def test_no_reviver_in_codex_command(self):
        self.local_config()
        with mock.patch("taskgraph.sandbox.in_codex_command", lambda: True):
            self.assertIsNone(hublocal.reviver(hubhome.load_config()))

    def test_sync_session_and_login_client_revive(self):
        from taskgraph import hubcli, hubsync
        self.local_config()
        self.up = True
        hublocal.login_by_key(self.url, "ua")
        session = hubsync._session(hubhome.load_config(), "ua", 5)
        self.assertIsNotNone(session.client.revive)
        self.assertIsNotNone(hubcli._client(self.url, hubhome.load_config(), "ua").revive)


class SkillTests(__import__("unittest").TestCase):
    SKILL = helpers.ROOT / "plugin" / "skills" / "setup" / "SKILL.md"

    def text(self):
        return self.SKILL.read_text(encoding="utf-8")

    def test_frontmatter(self):
        head, _, _ = self.text().partition("\n---\n")
        self.assertIn("name: setup", head)
        for words in ("настрой хаб", "локальный хаб", "set up the hub"):
            self.assertIn(words, head)

    def test_steps(self):
        _, _, body = self.text().partition("\n---\n")
        for words in ("fm hub status", "fm hub install --local", "fm hub open --print", "! fm hub login",
                      "/flagman:migrate", "Codex", "sandbox"):
            self.assertIn(words, body)
        self.assertIn("Never run `fm hub login` yourself", body)
        self.assertIn("--purge", body)
        self.assertIn("Never run `fm hub uninstall --purge`", body)
        self.assertNotIn("hub.env", body.replace("never edit `hub.env`", ""))

    def test_same_fm_lookup_as_the_graph_skill(self):
        graph = (helpers.ROOT / "plugin" / "skills" / "graph" / "SKILL.md").read_text(encoding="utf-8")
        lookup = next(line for line in graph.splitlines() if line.startswith("Command: `fm`"))
        self.assertIn(lookup.split(" Form:")[0], self.text())


class FixTests(ProcessTestCase):
    def test_local_requests_bypass_the_proxy(self):
        from taskgraph import hubclient
        env = {k: v for k, v in os.environ.items() if k.lower() != "no_proxy"}
        env.update(HTTP_PROXY="http://127.0.0.1:9", http_proxy="http://127.0.0.1:9")
        with mock.patch.dict("os.environ", env, clear=True):
            self.up = True
            hublocal.login_by_key(self.url, "ua")
            self.local_config()
            from taskgraph import hubsync
            session = hubsync._session(hubhome.load_config(), "ua", 5)
            status, _, _ = session.client.request("GET", "/api/v1/info")
            self.assertEqual(status, 200)
            code, out, err = run(["hub", "open", "--print"])
            self.assertEqual((code, err), (0, ""))
        self.assertIsNotNone(hubhome.load_credentials())

    def test_hub_environment_has_no_other_hub_settings(self):
        seen = []
        env = dict(os.environ, FLAGMAN_HUB_DATA_DIR="/elsewhere", FLAGMAN_HUB_LOCAL="0",
                   FLAGMAN_HUB_ADDR=":1")

        def popen(args, **kw):
            seen.append(kw["env"])
            return FakeProc()

        def run_(args, **kw):
            seen.append(kw["env"])
            return mock.Mock(returncode=0, stderr=b"")
        with mock.patch.dict("os.environ", env, clear=True), \
                mock.patch("subprocess.Popen", popen), mock.patch("subprocess.run", run_):
            ORIG_SPAWN(hublocal.paths())
            hublocal.backup(hublocal.paths())
        self.assertEqual(len(seen), 2)
        for e in seen:
            hub_keys = sorted(k for k in e if k.startswith("FLAGMAN_HUB_"))
            self.assertEqual(hub_keys, ["FLAGMAN_HUB_CONFIG"])

    def test_codex_install_refused_before_anything_changes(self):
        p = hublocal.paths()
        p.bin.write_bytes(b"old")

        def no_release(*a):
            raise AssertionError("downloaded in a Codex command")
        with mock.patch("taskgraph.sandbox.in_codex_command", lambda: True), \
                mock.patch.object(hublocal, "_release", no_release):
            code, out, err = run(["hub", "install", "--local", "--release", "2.0.0"])
        self.assertEqual(code, 1)
        self.assertIn("own terminal", err)
        self.assertEqual(p.bin.read_bytes(), b"old")

    def test_codex_start_says_own_terminal(self):
        with mock.patch("taskgraph.sandbox.in_codex_command", lambda: True):
            code, out, err = run(["hub", "start"])
        self.assertIn("own terminal", err)

    def test_kill_survives_permission_error(self):
        def deny(pid, sig):
            raise PermissionError("no")
        with mock.patch("os.kill", deny):
            ORIG_KILL(4242)  # no exception


class ProcessIdentityTests(HubTestCase):
    def test_is_hub_process_compares_the_binary_path(self):
        import subprocess
        import sys
        # a program that does not re-exec itself, as the hub does not (framework Pythons on
        # macOS restart as Python.app, so sys.executable is not the process's path there)
        prog = [sys.executable, "-c", "import time; time.sleep(30)"] if os.name == "nt" \
            else ["/bin/sleep", "30"]
        proc = subprocess.Popen(prog)
        self.addCleanup(proc.kill)
        p = hublocal.paths()
        self.assertFalse(hublocal._is_hub_process(proc.pid, p))  # p.bin is not that program
        with mock.patch.object(p, "bin", Path(prog[0])):
            self.assertTrue(hublocal._is_hub_process(proc.pid, p))
        self.assertFalse(hublocal._is_hub_process(2 ** 22 + 7, p))


ORIG_SPAWN = hublocal._spawn
ORIG_KILL = hublocal._kill


class RevokeDirectTests(ProcessTestCase):
    def dead_proxy(self):
        env = {k: v for k, v in os.environ.items() if k.lower() != "no_proxy"}
        env.update(HTTP_PROXY="http://127.0.0.1:9", http_proxy="http://127.0.0.1:9")
        return mock.patch.dict("os.environ", env, clear=True)

    def test_logout_after_team_switch_revokes_directly(self):
        self.local_config()
        self.up = True
        hublocal.login_by_key(self.url, "ua")
        run(["hub", "install", "--team", "https://hub.example.com"])
        with self.dead_proxy():
            code, out, err = run(["hub", "logout"])
        self.assertIn("POST /api/v1/token/revoke", self.fake.routes())

    def test_team_hub_on_loopback_still_uses_the_proxy_without_a_local_hub(self):
        from taskgraph import hubcli
        import shutil
        shutil.rmtree(str(hublocal.paths().root))
        client = hubcli._client(self.url, {"hub": self.url}, "ua")
        self.assertFalse(client.direct)


class RevokeEdgeTests(ProcessTestCase):
    dead_proxy = RevokeDirectTests.dead_proxy

    def test_logout_after_uninstall_still_direct(self):
        self.local_config()
        self.up = True
        hublocal.login_by_key(self.url, "ua")
        run(["hub", "install", "--team", "https://hub.example.com"])
        run(["hub", "uninstall"])
        with self.dead_proxy():
            code, out, err = run(["hub", "logout"])
        self.assertEqual(code, 0, err)
        self.assertIn("POST /api/v1/token/revoke", self.fake.routes())

    def test_port_change_revokes_old_token_on_the_new_address(self):
        revoked = []
        from taskgraph import hubcli
        self.local_config()
        self.up = True
        hublocal.login_by_key(self.url, "ua")
        old_refresh = hubhome.load_credentials()["refresh_token"]
        with mock.patch.object(hubcli, "_revoke_quietly", lambda creds, config, ua: revoked.append(creds)), \
                mock.patch.object(hublocal, "_release", lambda *a: ("n", b"a", b"s", b"g")), \
                mock.patch.object(hubverify, "check_release", lambda *a: None), \
                mock.patch.object(hublocal, "extract_binary", lambda *a: b"hub"), \
                mock.patch.object(hublocal, "backup", lambda p: None), \
                mock.patch.object(hublocal, "stop_hub", lambda p, err=None: True), \
                mock.patch.object(hublocal, "start_hub", lambda p: hublocal.hub_url(p)), \
                mock.patch.object(hublocal, "login_by_key", lambda url, ua: None), \
                mock.patch.object(hublocal, "plugin_version", lambda: "2.0.0"):
            code, out, err = run(["hub", "install", "--local", "--port", "9872"])
        self.assertEqual(code, 0, err)
        self.assertEqual(len(revoked), 1)
        self.assertEqual(revoked[0]["refresh_token"], old_refresh)
        self.assertEqual(revoked[0]["hub"], "http://127.0.0.1:9872")


class StopWaitTests(ProcessTestCase):
    def setUp(self):
        super().setUp()
        hublocal.paths().pid.write_text("4242")
        self.patch_alive = mock.patch.object(hublocal, "_pid_alive", lambda pid: True)
        self.patch_alive.start()
        self.addCleanup(self.patch_alive.stop)

    def test_unreadable_path_keeps_waiting(self):
        start = self.clock[0]
        with mock.patch.object(hublocal, "_exe_of", lambda pid: None), \
                mock.patch.object(hublocal, "_is_hub_process", lambda pid, p=None: False):
            self.up = True  # answers until the shutdown
            code, out, err = run(["hub", "stop"])
        self.assertGreaterEqual(self.clock[0] - start, hublocal.STOP_WAIT)
        self.assertEqual(code, 1)

    def test_other_program_ends_the_wait(self):
        start = self.clock[0]
        with mock.patch.object(hublocal, "_exe_of", lambda pid: str(self.tmp / "other.exe")):
            self.up = True
            code, out, err = run(["hub", "stop"])
        self.assertEqual((code, err), (0, ""))
        self.assertLess(self.clock[0] - start, 1)
        self.assertFalse(hublocal.paths().pid.exists())
