"""Tests for the local hub: fm hub install, start, stop, status, open, uninstall, and fm
starting a stopped local hub when it needs it."""
from __future__ import annotations

import base64
import hashlib
import io
import socket
import tarfile
import zipfile
from pathlib import Path
from unittest import mock

from tests import ecdsa_testkey, helpers
from tests.test_hub_client import HubTestCase, run

from taskgraph import hubhome, hublocal, hubverify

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
            "FLAGMAN_HUB_LOCAL": "1", "FLAGMAN_HUB_ADDR": "127.0.0.1:8780",
            "FLAGMAN_HUB_DATA_DIR": str(p.data)})
        self.assertEqual(len(self.started), 1)
        self.assertEqual(self.logins, ["http://127.0.0.1:8780"])
        self.assertEqual(hubhome.load_config(), {"hub": "http://127.0.0.1:8780", "local": True})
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
            s.bind(("127.0.0.1", 8780))
            s.listen()
            code, out, err = self.install("--local", "--release", VERSION)
            self.assertEqual((code, err), (0, ""))
            self.assertNotEqual(hublocal.read_env(self.paths)["FLAGMAN_HUB_ADDR"], "127.0.0.1:8780")
            code, out, err = self.install("--local", "--release", VERSION, "--port", "8780")
            self.assertEqual(code, 1)
            self.assertIn("8780", err)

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
        self.assertEqual(hubhome.load_config()["hub"], "http://127.0.0.1:8780")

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
        self.patch(hublocal, "stop_hub", lambda p: calls.append("stop") or True)
        self.release(payload=b"new binary")
        code, out, err = self.install("--local", "--release", VERSION)
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(calls, ["backup", "stop"])
        self.assertEqual(self.paths.bin.read_bytes(), b"new binary")
        self.assertEqual(len(self.started), 2)
        self.assertEqual(hublocal.read_env(self.paths)["FLAGMAN_HUB_ADDR"], "127.0.0.1:8780")

