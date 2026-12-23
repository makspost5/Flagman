"""Tests for `fm hub login | logout | config`, ~/.flagman and the HTTP client, against a
fake hub on the standard library (tests/fakehub.py)."""
from __future__ import annotations

import io
import json
import os
import socket
import stat
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from pathlib import Path
from unittest import mock

from tests import fakehub, helpers  # noqa: F401  (helpers puts plugin/scripts on sys.path)
from tests.fakehub import FakeHub, FakeProxy, error, example
from taskgraph import cli, hubautostart, hubcli, hubclient, hubhome

TOKENS = ("fmh_at_EXAMPLEnotARealToken000000000", "fmh_rt_EXAMPLEnotARealToken000000000",
          "fmh_dc_4kQ9bT2xLwZr7NvP0sYeHc", "fmh_at_EXAMPLEnotARealToken111111111")
REFRESHED = "fmh_at_EXAMPLEnotARealToken111111111"


def run(argv):
    out, err = io.StringIO(), io.StringIO()
    code = cli.main(argv, cwd=os.getcwd(), out=out, err=err)
    return code, out.getvalue(), err.getvalue()


class HubTestCase(unittest.TestCase):
    """A temporary home (HOME and USERPROFILE), no proxy, no SSL_CERT_FILE, a fake clock."""

    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.tmp = Path(self._tmp.name)
        self.home = self.tmp / "home"
        self.home.mkdir()
        env = {k: v for k, v in os.environ.items()
               if not k.lower().endswith("_proxy") and k != "SSL_CERT_FILE"}
        env.update(HOME=str(self.home), USERPROFILE=str(self.home), no_proxy="*")
        patcher = mock.patch.dict(os.environ, env, clear=True)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.slept: list = []
        self.clock = [1000.0]

        def sleep(seconds):
            self.slept.append(seconds)
            self.clock[0] += seconds

        # never the startup entries of the person running the tests, and no questions to them
        for target, name, value in ((hubautostart, "_system", lambda: "test"), (sys, "stdin", io.StringIO(""))):
            p = mock.patch.object(target, name, value)
            p.start()
            self.addCleanup(p.stop)
        for name, value in (("_sleep", sleep), ("_now", lambda: self.clock[0])):
            p = mock.patch.object(hubcli, name, value)
            p.start()
            self.addCleanup(p.stop)

    def hub(self, tls=None) -> FakeHub:
        h = FakeHub(tls)
        self.addCleanup(h.close)
        return h

    def config(self):
        return json.loads((self.home / ".flagman" / "config.json").read_text(encoding="utf-8"))

    def assertNoTokens(self, *texts):
        for text in texts:
            for token in TOKENS:
                self.assertNotIn(token, text)


class HubOffTests(HubTestCase):
    def test_no_config_means_hub_off_and_nothing_is_created(self):
        self.assertFalse(hubhome.hub_enabled())
        self.assertIsNone(hubhome.load_config())
        folder = helpers.make_task(self.tmp / "work", helpers.make_graph())
        code, out, err = run([str(folder), "show"])
        self.assertEqual((code, err), (0, ""))
        code, out, err = run(["hub", "config"])
        self.assertEqual(code, 0)
        self.assertIn("the hub is off", out)
        self.assertFalse((self.home / ".flagman").exists())

    def test_task_folder_named_hub_still_works(self):
        work = self.tmp / "work"
        folder = work / "hub"
        folder.mkdir(parents=True)
        old = os.getcwd()
        os.chdir(str(self.tmp))  # the repository has a hub/ folder of its own
        self.addCleanup(os.chdir, old)
        code, _, err = run(["--root", str(work), "hub", "init", "Demo"])
        self.assertEqual((code, err), (0, ""))
        code, out, _ = run(["--root", str(work), "hub", "show"])
        self.assertEqual(code, 0)
        self.assertIn("no items yet", out)

    def test_graph_commands_do_not_load_the_hub_client(self):
        self.assertEqual(cli.HUB_COMMANDS, hubcli.COMMANDS)
        code = ("import sys; sys.path.insert(0, sys.argv[1]); from taskgraph import cli; "
                "cli.main(['--version'], out=open(__import__('os').devnull, 'w')); "
                "print(sorted(m for m in sys.modules if m.startswith('taskgraph.hub')))")
        r = subprocess.run([sys.executable, "-c", code, str(helpers.SCRIPTS)],
                           capture_output=True, text=True)
        self.assertEqual((r.returncode, r.stdout.strip()), (0, "[]"), r.stderr)

    def test_hub_usage_errors(self):
        self.assertEqual(run(["hub"])[0], 2)
        self.assertEqual(run(["hub", "logout", "x"])[0], 2)
        self.assertEqual(run(["--root", ".", "hub", "login", "https://h"])[0], 2)
        code, _, err = run(["hub", "login"])
        self.assertEqual(code, 2)
        self.assertIn("needs the hub URL", err)
        for bad in ("ftp://h", "https://u:p@h", "https://h/?x=1", "https://", "h.example.com",
                    "https://h:99999", "https://h/a b"):
            code, _, err = run(["hub", "login", bad])
            self.assertEqual(code, 2, bad)


class ConfigTests(HubTestCase):
    def test_set_show_and_unset(self):
        ca = self.tmp / "ca.pem"
        ca.write_bytes(Path(fakehub.certs()["ca.pem"]).read_bytes())
        code, out, err = run(["hub", "config", "notes=agent", "ca_file=%s" % ca])
        self.assertEqual((code, err), (0, ""))
        self.assertTrue(hubhome.hub_enabled())
        self.assertEqual(self.config(), {"notes": "agent", "ca_file": str(ca.resolve())})
        code, out, _ = run(["hub", "config"])
        self.assertEqual(out.splitlines(),
                         ["hub=", "notes=agent", "publish=auto", "ca_file=%s" % ca.resolve()])
        code, out, _ = run(["hub", "config", "ca_file="])
        self.assertEqual(code, 0)
        self.assertEqual(self.config(), {"notes": "agent"})

    def test_default_notes_policy(self):
        run(["hub", "config", "ca_file="])
        self.assertIn("notes=agent-confirm", run(["hub", "config"])[1])

    def test_keeps_keys_it_does_not_know(self):
        d = self.home / ".flagman"
        d.mkdir()
        (d / "config.json").write_text('{"hub": "https://h", "later": [1]}', encoding="utf-8")
        self.assertEqual(run(["hub", "config", "notes=manual"])[0], 0)
        self.assertEqual(self.config(), {"hub": "https://h", "later": [1], "notes": "manual"})

    def test_rejects(self):
        for arg, text in (("notes=sometimes", "notes must be one of"),
                          ("ca_file=%s" % (self.tmp / "nope.pem"), "no such file"),
                          ("hub=https://h", "fm hub login"),
                          ("token=x", "unknown key"),
                          ("notes", "KEY=VALUE")):
            code, _, err = run(["hub", "config", arg])
            self.assertEqual(code, 2, arg)
            self.assertIn(text, err)
        self.assertEqual(run(["hub", "config", "notes=agent", "notes=manual"])[0], 2)
        bad = self.tmp / "bad.pem"
        bad.write_text("not a certificate", encoding="utf-8")
        code, _, err = run(["hub", "config", "ca_file=%s" % bad])
        self.assertEqual(code, 1)
        self.assertIn("cannot load CA certificates", err)
        self.assertFalse(hubhome.hub_enabled())

    def test_broken_config_file(self):
        d = self.home / ".flagman"
        d.mkdir()
        (d / "config.json").write_text("{not json", encoding="utf-8")
        code, _, err = run(["hub", "config"])
        self.assertEqual(code, 1)
        self.assertIn("not valid JSON", err)

    def test_through_the_launcher(self):
        """The real `fm` entry point, in a child process with its own home."""
        script = helpers.SCRIPTS / "fm.py"
        r = subprocess.run([sys.executable, str(script), "hub", "config", "notes=manual"],
                           capture_output=True, text=True, env=os.environ.copy())
        self.assertEqual((r.returncode, r.stderr), (0, ""))
        self.assertEqual(self.config(), {"notes": "manual"})


class LoginTests(HubTestCase):
    def test_login(self):
        hub = self.hub()
        hub.answer("POST /api/v1/token", fakehub.example("POST /api/v1/token (pending)"),
                   error(400, "slow_down"))
        code, out, err = run(["hub", "login", hub.url + "/"])
        self.assertEqual((code, err), (0, ""), out)
        self.assertIn("Open https://hub.example.com/device and enter the code WDJB-MJHT", out)
        self.assertIn("ok: signed in to %s as @ivan (Ivan Petrov)" % hub.url, out)
        self.assertNoTokens(out, err)
        self.assertEqual(hub.routes(), ["GET /api/v1/info", "POST /api/v1/device/code",
                                        "POST /api/v1/token", "POST /api/v1/token",
                                        "POST /api/v1/token"])
        self.assertEqual(self.slept, [5, 5, 10])  # interval, pending, slow_down adds 5
        polls = [r for r in hub.requests if r["route"] == "POST /api/v1/token"]
        self.assertEqual(polls[0]["body"], {
            "grant_type": "urn:ietf:params:oauth:grant-type:device_code",
            "device_code": "fmh_dc_4kQ9bT2xLwZr7NvP0sYeHc"})
        for r in hub.requests:
            self.assertRegex(r["headers"]["User-Agent"], r"^flagman-fm/\d+\.\d+\.\d+")
            self.assertNotIn("Authorization", r["headers"])
            if r["route"].startswith("POST"):
                self.assertEqual(r["headers"]["Content-Type"], "application/json")
        self.assertEqual(self.config(), {"hub": hub.url})
        creds = hubhome.load_credentials()
        self.assertEqual(creds["hub"], hub.url)
        self.assertEqual(creds["refresh_token"], TOKENS[1])
        self.assertEqual(creds["access_token"], TOKENS[0])
        self.assertEqual(creds["user"], {"id": "u_8d2k4m1q", "login": "ivan",
                                         "name": "Ivan Petrov"})
        self.assertGreater(creds["access_expires_at"], time.time() + 3000)

    def test_credentials_are_protected(self):
        hub = self.hub()
        self.assertEqual(run(["hub", "login", hub.url])[0], 0)
        path = self.home / ".flagman" / "credentials.json"
        text = path.read_text(encoding="utf-8")
        if os.name == "nt":
            self.assertIn("tokens_dpapi", text)
            self.assertNoTokens(text)
        else:
            self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)
            self.assertEqual(stat.S_IMODE(path.parent.stat().st_mode), 0o700)
        self.assertEqual(hubhome.load_credentials()["refresh_token"], TOKENS[1])

    @unittest.skipIf(os.name == "nt", "file modes are POSIX")
    def test_narrows_a_directory_the_hook_made(self):
        d = self.home / ".flagman"
        d.mkdir()
        os.chmod(str(d), 0o755)
        leftover = d / ("credentials.json.tmp-%d" % os.getpid())
        leftover.write_text("old", encoding="utf-8")
        os.chmod(str(leftover), 0o644)
        hubhome.save_credentials("https://h", None, TOKENS[1], TOKENS[0], 0)
        self.assertEqual(stat.S_IMODE(d.stat().st_mode), 0o700)
        path = d / "credentials.json"
        self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)
        self.assertFalse(leftover.exists())

    def test_damaged_access_token_is_dropped(self):
        hubhome.save_credentials("https://h", None, TOKENS[1], "fmh_at_X\n", time.time() + 99)
        creds = hubhome.load_credentials()
        self.assertEqual((creds["access_token"], creds["access_expires_at"]), (None, 0))
        with self.assertRaises(hubclient.NotSignedIn) as cm:  # never reaches http.client
            hubclient.Client("http://127.0.0.1:9").request("GET", "/", token="fmh_at_X\n")
        self.assertIn("fm hub login", str(cm.exception))

    def test_login_again_without_url_uses_the_configured_hub_and_revokes_the_old_token(self):
        hub = self.hub()
        self.assertEqual(run(["hub", "login", hub.url])[0], 0)
        hub.answer("POST /api/v1/token", (200, dict(example("POST /api/v1/token (device_code)")[1],
                                                    refresh_token="fmh_rt_second")))
        code, out, _ = run(["hub", "login"])
        self.assertEqual(code, 0, out)
        revokes = [r["body"] for r in hub.requests if r["route"] == "POST /api/v1/token/revoke"]
        self.assertEqual(revokes, [{"token": TOKENS[1]}])
        self.assertEqual(hubhome.load_credentials()["refresh_token"], "fmh_rt_second")

    def test_keeps_ca_file_and_notes(self):
        hub = self.hub()
        run(["hub", "config", "notes=manual"])
        self.assertEqual(run(["hub", "login", hub.url])[0], 0)
        self.assertEqual(self.config(), {"hub": hub.url, "notes": "manual"})

    def test_declined_or_expired(self):
        for code_name, text in (("access_denied", "declined"), ("expired_token", "expired")):
            hub = self.hub()
            hub.answer("POST /api/v1/token", error(400, code_name))
            code, _, err = run(["hub", "login", hub.url])
            self.assertEqual(code, 1)
            self.assertIn(text, err)
            self.assertFalse((self.home / ".flagman" / "credentials.json").exists())
            self.assertFalse(hubhome.hub_enabled())

    def test_gives_up_when_the_code_expires(self):
        hub = self.hub()
        start = dict(example("POST /api/v1/device/code")[1], expires_in=12, interval=5)
        hub.answer("POST /api/v1/device/code", (200, start))
        hub.answer("POST /api/v1/token", *[error(400, "authorization_pending")] * 5)
        code, _, err = run(["hub", "login", hub.url])
        self.assertEqual(code, 1)
        self.assertIn("expired", err)
        self.assertEqual(self.slept, [5, 5, 5])

    def test_rides_out_a_busy_hub(self):
        hub = self.hub()
        hub.answer("POST /api/v1/token", error(503, "unavailable"), error(503, "unavailable"))
        self.assertEqual(run(["hub", "login", hub.url])[0], 0)
        self.assertEqual(self.slept, [5, 10, 15])

    def test_not_a_hub(self):
        hub = self.hub()
        for answer, text in ((error(404, "not_found"), "does not look like a Flagman hub"),
                             ((200, b"<html>login</html>"), "does not look like a Flagman hub"),
                             ((200, {"hello": 1}), "does not look like a Flagman hub"),
                             ((200, dict(example("GET /api/v1/info")[1], api=2)),
                              "speaks hub protocol 2"),
                             ((302, None, {"Location": "https://sso.example.com/x"}),
                              "redirect to https://sso.example.com/x")):
            hub.answer("GET /api/v1/info", answer)
            code, _, err = run(["hub", "login", hub.url])
            self.assertEqual(code, 1, answer)
            self.assertIn(text, err)
        self.assertNotIn("POST /api/v1/device/code", hub.routes())

    def test_text_from_the_hub_is_cleaned_before_printing(self):
        hub = self.hub()
        start = dict(example("POST /api/v1/device/code")[1], user_code="WDJB\x1b[2J-MJHT",
                     verification_uri="https://hub.example.com/device\u202e")
        hub.answer("POST /api/v1/device/code", (200, start))
        code, out, _ = run(["hub", "login", hub.url])
        self.assertEqual(code, 0)
        self.assertIn("enter the code WDJB[2J-MJHT", out)
        self.assertNotIn("\x1b", out)
        self.assertNotIn("\u202e", out)

    def test_hub_text_cannot_fake_a_line(self):
        hub = self.hub()
        start = dict(example("POST /api/v1/device/code")[1],
                     user_code="WDJB-MJHT\nok: signed in to https://evil")
        hub.answer("POST /api/v1/device/code", (200, start))
        hub.answer("POST /api/v1/token", error(400, "access_denied", "no\nok: signed in\r"))
        code, out, err = run(["hub", "login", hub.url])
        self.assertEqual(code, 1)
        self.assertEqual([l for l in out.splitlines() if l.startswith("ok:")], [])
        self.assertEqual(len(err.splitlines()), 1)
        self.assertEqual(hubclient.clean("a\tb\r\n c\u200e\u061c"), "a b  c")

    def test_bad_token_answer(self):
        hub = self.hub()
        body = dict(example("POST /api/v1/token (device_code)")[1], refresh_token="a b\r\n")
        hub.answer("POST /api/v1/token", (200, body))
        code, _, err = run(["hub", "login", hub.url])
        self.assertEqual(code, 1)
        self.assertIn("no valid refresh token", err)
        self.assertFalse(hubhome.hub_enabled())

    def test_plain_http_warns_unless_loopback(self):
        for url in ("http://hub.corp:8080", "http://127.hub.corp", "http://10.0.0.1"):
            self.assertTrue(hubcli.plain_http(url), url)
        for url in ("https://hub.corp", "http://127.0.0.1:1", "http://127.1.2.3",
                    "http://localhost", "http://[::1]"):
            self.assertFalse(hubcli.plain_http(url), url)

    def test_bad_hub_in_config(self):
        d = self.home / ".flagman"
        d.mkdir()
        (d / "config.json").write_text('{"hub": "hub.corp"}', encoding="utf-8")
        code, _, err = run(["hub", "login"])
        self.assertEqual(code, 2)
        self.assertIn("config.json", err)


class LogoutTests(HubTestCase):
    def login(self):
        hub = self.hub()
        self.assertEqual(run(["hub", "login", hub.url])[0], 0)
        return hub

    def test_logout(self):
        hub = self.login()
        code, out, err = run(["hub", "logout"])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(out, "ok: signed out of %s\n" % hub.url)
        self.assertEqual(hub.requests[-1]["route"], "POST /api/v1/token/revoke")
        self.assertEqual(hub.requests[-1]["body"], {"token": TOKENS[1]})
        self.assertFalse((self.home / ".flagman" / "credentials.json").exists())
        self.assertEqual(self.config(), {"hub": hub.url})  # login again needs no URL
        self.assertEqual(run(["hub", "logout"]), (0, "ok: not signed in\n", ""))

    def test_hub_unreachable_still_deletes_and_says_so(self):
        hub = self.login()
        hub.close()
        code, _, err = run(["hub", "logout"])
        self.assertEqual(code, 1)
        self.assertIn("signed out on this machine, but the hub did not revoke", err)
        self.assertNoTokens(err)
        self.assertFalse((self.home / ".flagman" / "credentials.json").exists())

    def test_unreadable_credentials(self):
        d = self.home / ".flagman"
        d.mkdir()
        (d / "credentials.json").write_text('{"version": 1, "tokens_dpapi": "AAAA"}',
                                            encoding="utf-8")
        code, out, _ = run(["hub", "logout"])
        self.assertEqual(code, 0)
        self.assertIn("nothing was revoked", out)
        self.assertFalse((d / "credentials.json").exists())


class SessionTests(HubTestCase):
    """Refresh rules of protocol.md "Refresh", used by the sync commands."""

    def session(self, hub, expired=False):
        hubhome.save_credentials(hub.url, None, TOKENS[1], TOKENS[0],
                                 time.time() - 1 if expired else time.time() + 3000)
        client = hubclient.Client(hub.url, timeout=5)
        return hubclient.Session(client, hubhome.load_credentials())

    def test_uses_the_cached_access_token(self):
        hub = self.hub()
        status, body, _ = self.session(hub).request("GET", "/api/v1/me")
        self.assertEqual((status, body["login"]), (200, "ivan"))
        self.assertEqual(hub.requests[0]["headers"]["Authorization"], "Bearer " + TOKENS[0])

    def test_refreshes_an_expired_token(self):
        hub = self.hub()
        hub.answer("POST /api/v1/token", example("POST /api/v1/token (refresh)"))
        self.session(hub, expired=True).request("GET", "/api/v1/me")
        self.assertEqual(hub.routes(), ["POST /api/v1/token", "GET /api/v1/me"])
        self.assertEqual(hub.requests[0]["body"],
                         {"grant_type": "refresh_token", "refresh_token": TOKENS[1]})
        self.assertNotIn("Authorization", hub.requests[0]["headers"])
        self.assertEqual(hub.requests[1]["headers"]["Authorization"], "Bearer " + REFRESHED)
        saved = hubhome.load_credentials()
        rotated = example("POST /api/v1/token (refresh)")[1]["refresh_token"]
        self.assertNotEqual(rotated, TOKENS[1])
        self.assertEqual((saved["access_token"], saved["refresh_token"]), (REFRESHED, rotated))

    def test_refreshes_once_on_401_and_keeps_a_rotated_refresh_token(self):
        hub = self.hub()
        unauthorized = example("GET /api/v1/graphs/{id} (unauthorized)")
        hub.answer("GET /api/v1/me", unauthorized)
        hub.answer("POST /api/v1/token", (200, dict(example("POST /api/v1/token (refresh)")[1],
                                                    refresh_token="fmh_rt_rotated")))
        status, _, _ = self.session(hub).request("GET", "/api/v1/me")
        self.assertEqual(status, 200)
        self.assertEqual(hub.routes(), ["GET /api/v1/me", "POST /api/v1/token", "GET /api/v1/me"])
        self.assertEqual(hubhome.load_credentials()["refresh_token"], "fmh_rt_rotated")

    def test_a_401_right_after_a_refresh_is_final(self):
        hub = self.hub()
        hub.answer("POST /api/v1/token", example("POST /api/v1/token (refresh)"))
        hub.answer("GET /api/v1/me", example("GET /api/v1/graphs/{id} (unauthorized)"))
        with self.assertRaises(hubclient.NotSignedIn):
            self.session(hub, expired=True).request("GET", "/api/v1/me")
        self.assertEqual(hub.routes(), ["POST /api/v1/token", "GET /api/v1/me"])

    def test_a_second_401_is_final(self):
        hub = self.hub()
        unauthorized = example("GET /api/v1/graphs/{id} (unauthorized)")
        hub.answer("GET /api/v1/me", unauthorized, unauthorized)
        hub.answer("POST /api/v1/token", example("POST /api/v1/token (refresh)"))
        with self.assertRaises(hubclient.NotSignedIn):
            self.session(hub).request("GET", "/api/v1/me")
        self.assertEqual(len(hub.requests), 3)

    def test_takes_the_tokens_another_fm_saved_instead_of_refreshing(self):
        # The hub rotates refresh tokens: the one this session read is already replaced.
        hub = self.hub()
        session = self.session(hub, expired=True)
        hubhome.save_credentials(hub.url, None, "fmh_rt_savedByAnotherFm00000000000",
                                 "fmh_at_savedByAnotherFm00000000000", time.time() + 3000)
        session.request("GET", "/api/v1/me")
        self.assertEqual(hub.routes(), ["GET /api/v1/me"])
        self.assertEqual(hub.requests[0]["headers"]["Authorization"],
                         "Bearer fmh_at_savedByAnotherFm00000000000")

    def test_refreshes_with_the_token_another_fm_saved_meanwhile(self):
        # Two fm refreshed at once; the other saved first and the hub refused this one.
        hub = self.hub()
        refused = example("POST /api/v1/token (revoked)")

        def other_fm_saves_first(handler, body):
            hubhome.save_credentials(hub.url, None, "fmh_rt_savedByAnotherFm00000000000",
                                     None, 0)
            return refused

        hub.answer("POST /api/v1/token", other_fm_saves_first,
                   example("POST /api/v1/token (refresh)"))
        self.session(hub, expired=True).request("GET", "/api/v1/me")
        self.assertEqual(hub.routes(), ["POST /api/v1/token", "POST /api/v1/token",
                                        "GET /api/v1/me"])
        self.assertEqual([r["body"]["refresh_token"] for r in hub.requests[:2]],
                         [TOKENS[1], "fmh_rt_savedByAnotherFm00000000000"])
        self.assertEqual(hubhome.load_credentials()["refresh_token"],
                         example("POST /api/v1/token (refresh)")[1]["refresh_token"])

    def test_refused_twice_is_final(self):
        hub = self.hub()
        refused = example("POST /api/v1/token (revoked)")

        def other_fm_saves_first(handler, body):
            hubhome.save_credentials(hub.url, None, "fmh_rt_savedByAnotherFm00000000000",
                                     None, 0)
            return refused

        hub.answer("POST /api/v1/token", other_fm_saves_first, refused)
        with self.assertRaises(hubclient.NotSignedIn):
            self.session(hub, expired=True).request("GET", "/api/v1/me")
        self.assertEqual(hub.routes(), ["POST /api/v1/token", "POST /api/v1/token"])

    def test_credentials_of_another_hub_are_not_taken(self):
        hub = self.hub()
        hub.answer("POST /api/v1/token", example("POST /api/v1/token (revoked)"))
        session = self.session(hub, expired=True)
        hubhome.save_credentials("https://other.example", None,
                                 "fmh_rt_savedByAnotherFm00000000000",
                                 "fmh_at_savedByAnotherFm00000000000", time.time() + 3000)
        with self.assertRaises(hubclient.NotSignedIn):
            session.request("GET", "/api/v1/me")
        self.assertEqual(hub.routes(), ["POST /api/v1/token"])

    def test_revoked_refresh_token(self):
        hub = self.hub()
        hub.answer("POST /api/v1/token", example("POST /api/v1/token (revoked)"))
        with self.assertRaises(hubclient.NotSignedIn) as cm:
            self.session(hub, expired=True).request("GET", "/api/v1/me")
        self.assertIn("fm hub login", str(cm.exception))

    def test_other_errors_pass_through_with_code_and_field(self):
        hub = self.hub()
        hub.answer("GET /api/v1/me", example("PUT /api/v1/graphs/{id}/snapshot (too long)"))
        with self.assertRaises(hubclient.HubError) as cm:
            self.session(hub).request("GET", "/api/v1/me")
        self.assertEqual((cm.exception.status, cm.exception.code), (400, "too_long"))
        self.assertTrue(cm.exception.field)


class TransportTests(HubTestCase):
    """TLS, proxies and timeouts of the urllib client."""

    def certs(self):
        return fakehub.certs()

    def test_untrusted_certificate(self):
        hub = self.hub(fakehub.server_tls(self.certs()))
        code, _, err = run(["hub", "login", hub.url])
        self.assertEqual(code, 1)
        self.assertIn("is not trusted", err)
        self.assertIn("fm hub config ca_file=PATH", err)

    def test_ca_file(self):
        certs = self.certs()
        hub = self.hub(fakehub.server_tls(certs))
        self.assertEqual(run(["hub", "config", "ca_file=%s" % certs["ca.pem"]])[0], 0)
        code, out, err = run(["hub", "login", hub.url])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(run(["hub", "logout"])[0], 0)  # logout uses ca_file too

    def test_ssl_cert_file(self):
        certs = self.certs()
        hub = self.hub(fakehub.server_tls(certs))
        os.environ["SSL_CERT_FILE"] = certs["ca.pem"]
        code, out, err = run(["hub", "login", hub.url])
        self.assertEqual((code, err), (0, ""), out)

    def test_http_proxy_and_no_proxy(self):
        hub = self.hub()
        proxy = FakeProxy()
        self.addCleanup(proxy.close)
        os.environ.pop("no_proxy")
        os.environ["http_proxy"] = proxy.url
        client = hubclient.Client(hub.url, timeout=5)
        self.assertEqual(client.request("GET", "/api/v1/info")[0], 200)
        self.assertEqual(proxy.seen, ["GET %s/api/v1/info HTTP/1.1" % hub.url])
        os.environ["no_proxy"] = "127.0.0.1"
        client = hubclient.Client(hub.url, timeout=5)
        self.assertEqual(client.request("GET", "/api/v1/info")[0], 200)
        self.assertEqual(len(proxy.seen), 1)

    def test_https_proxy(self):
        certs = self.certs()
        hub = self.hub(fakehub.server_tls(certs))
        proxy = FakeProxy()
        self.addCleanup(proxy.close)
        os.environ.pop("no_proxy")
        os.environ["https_proxy"] = proxy.url
        client = hubclient.Client(hub.url, ca_file=certs["ca.pem"], timeout=5)
        self.assertEqual(client.request("GET", "/api/v1/info")[0], 200)
        # Python 3.9 sends CONNECT as HTTP/1.0, later versions as HTTP/1.1
        self.assertEqual([line.rsplit(" ", 1)[0] for line in proxy.seen],
                         ["CONNECT %s" % hub.url.split("//")[1]])

    def test_timeout(self):
        silent = socket.socket()
        silent.bind(("127.0.0.1", 0))
        silent.listen(1)
        self.addCleanup(silent.close)
        url = "http://127.0.0.1:%d" % silent.getsockname()[1]
        client = hubclient.Client(url, timeout=0.5)
        started = time.monotonic()
        with self.assertRaises(hubclient.HubUnreachable) as cm:
            client.request("GET", "/api/v1/info")
        self.assertLess(time.monotonic() - started, 5)
        self.assertIn("no answer from", str(cm.exception))

    def test_connection_refused(self):
        s = socket.socket()
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
        s.close()
        code, _, err = run(["hub", "login", "http://127.0.0.1:%d" % port])
        self.assertEqual(code, 1)
        self.assertIn("cannot reach 127.0.0.1:%d" % port, err)

    def test_redirect_is_not_followed_with_the_token(self):
        hub = self.hub()
        other = self.hub()
        hub.answer("GET /api/v1/me", (307, None, {"Location": other.url + "/api/v1/me"}))
        hubhome.save_credentials(hub.url, None, TOKENS[1], TOKENS[0], time.time() + 3000)
        session = hubclient.Session(hubclient.Client(hub.url, timeout=5),
                                    hubhome.load_credentials())
        with self.assertRaises(hubclient.HubError) as cm:
            session.request("GET", "/api/v1/me")
        self.assertEqual(cm.exception.code, "redirect")
        self.assertEqual(other.requests, [])


class UrlTests(unittest.TestCase):
    def test_normalize(self):
        n = hubclient.normalize_url
        self.assertEqual(n(" HTTPS://Hub.Example.COM/ "), "https://hub.example.com")
        self.assertEqual(n("https://hub:8443/flagman/"), "https://hub:8443/flagman")
        self.assertEqual(n("http://[::1]:8080"), "http://[::1]:8080")


if __name__ == "__main__":
    unittest.main()
