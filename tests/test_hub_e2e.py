"""End to end: fm against a real hub that signs people in through a real identity provider.

Nothing here is faked. A `flagman-hub` binary is started with a Keycloak realm
(hub/testdata/keycloak), `fm` runs as a separate process with its own home folder, and the
people's browsers sign in on Keycloak's login page. The scenario:

1. alice signs fm in with the device flow, confirming the code in her browser;
2. publishes a graph; a change in fm reaches the hub through the background sync;
3. her other machine changes the snapshot: fm stops sending, `fm show` reports the
   conflict, and `fm hub publish --overwrite` replaces the hub's version with hers;
4. a note waits as a draft (notes=agent-confirm) and reaches the journal after `confirm`;
5. bob answers alice's question on the web: the prompt hook pulls the answer, the item
   leaves wait-me, the next prompt tells the session, and `fm show` shows bob's text;
6. alice signs out: the token is revoked on the hub.

It runs only when both variables are set (CI does it, see .github/workflows/e2e.yml):

    FLAGMAN_E2E_HUB       path to a built flagman-hub
    FLAGMAN_E2E_KEYCLOAK  Keycloak's URL with the test realm imported, as in hub/testdata
    FLAGMAN_E2E_REQUIRE   1: fail instead of skipping when one of the two is missing (CI)

    docker run --rm -p 127.0.0.1:8180:8080 -e KC_BOOTSTRAP_ADMIN_USERNAME=admin \\
      -e KC_BOOTSTRAP_ADMIN_PASSWORD=admin -v "$PWD/hub/testdata/keycloak:/opt/keycloak/data/import:ro" \\
      quay.io/keycloak/keycloak:26.4 start-dev --import-realm
    (cd hub && go build -o ../flagman-hub ./cmd/flagman-hub)   # flagman-hub.exe on Windows
    FLAGMAN_E2E_HUB=./flagman-hub FLAGMAN_E2E_KEYCLOAK=http://127.0.0.1:8180 \\
      python -m unittest -v tests.test_hub_e2e

On failure it prints the hub's log and everything fm printed; FLAGMAN_E2E_KEEP=1 keeps the
temporary folder (the hub's data, alice's ~/.flagman and the task) to look at.
"""
from __future__ import annotations

import html
import http.cookiejar
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

from tests.helpers import SCRIPTS
from taskgraph import store

HUB_BINARY = os.environ.get("FLAGMAN_E2E_HUB", "")
KEYCLOAK = os.environ.get("FLAGMAN_E2E_KEYCLOAK", "").rstrip("/")
# CI sets it: a missing variable is then a failure, not a skip
REQUIRED = os.environ.get("FLAGMAN_E2E_REQUIRE") == "1"

# The test realm allows sign-in only back to this address.
HUB = "http://127.0.0.1:18081"
REALM = "flagman-test"
PEOPLE = {"alice": "alice-test-pass", "bob": "bob-test-pass"}
FM = SCRIPTS / "fm.py"
HOOK = SCRIPTS / "hook.py"
TASK = "e2e"
WAIT = 60  # seconds for anything the background sync does


def _fail(message: str) -> AssertionError:
    return AssertionError(message)


class _LocalPolicy(http.cookiejar.DefaultCookiePolicy):
    """Keycloak marks its cookies Secure even over http; browsers send them to 127.0.0.1
    all the same (a loopback address counts as a secure context)."""

    def return_ok_secure(self, cookie, request):
        return True


class Browser:
    """A person's browser: cookies, redirects, and the Origin header the hub's pages send."""

    def __init__(self) -> None:
        self.jar = http.cookiejar.CookieJar(_LocalPolicy())
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.jar))

    def open(self, url: str, data: bytes | None = None, headers: dict | None = None,
             method: str | None = None) -> tuple:
        req = urllib.request.Request(url, data=data, headers=headers or {}, method=method)
        try:
            with self.opener.open(req, timeout=30) as resp:
                return resp.status, resp.geturl(), resp.read().decode("utf-8", "replace")
        except urllib.error.HTTPError as exc:
            return exc.code, exc.geturl(), exc.read().decode("utf-8", "replace")

    def form(self, path: str, fields: dict) -> str:
        """POST a form of the hub's pages; the page must answer 200."""
        status, _, body = self.open(HUB + path, urllib.parse.urlencode(fields).encode(),
                                    {"Origin": HUB,
                                     "Content-Type": "application/x-www-form-urlencoded"})
        if status != 200:
            raise _fail("POST %s: %d\n%s" % (path, status, body))
        return body

    def api(self, method: str, path: str, body: dict | None = None) -> tuple:
        """A call of the hub's API from its pages: the session cookie, no token."""
        data = None if body is None else json.dumps(body).encode()
        headers = {"Origin": HUB, "Accept": "application/json"}
        if data is not None:
            headers["Content-Type"] = "application/json"
        status, _, text = self.open(HUB + path, data, headers, method)
        return status, json.loads(text) if text.strip() else None

    def sign_in(self, user: str) -> None:
        """Through Keycloak's login page, the way a person does it."""
        status, where, page = self.open(HUB + "/auth/oidc?next=/api/v1/me")
        if status != 200 or not where.startswith(KEYCLOAK + "/"):
            raise _fail("expected Keycloak's login page, got %d at %s" % (status, where))
        form = re.search(r'<form[^>]*\bid="kc-form-login"[^>]*>', page)
        action = re.search(r'\baction="([^"]+)"', form.group(0)) if form else None
        if action is None:
            raise _fail("no login form on Keycloak's page:\n%s" % page)
        status, where, body = self.open(
            html.unescape(action.group(1)),
            urllib.parse.urlencode({"username": user, "password": PEOPLE[user],
                                    "credentialId": ""}).encode())
        if status != 200 or where != HUB + "/api/v1/me" or json.loads(body)["login"] != user:
            raise _fail("signing %s in: %d at %s\n%s" % (user, status, where, body))


def _token_call(path: str, body: dict, token: str | None = None) -> tuple:
    headers = {"Content-Type": "application/json", "Accept": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(HUB + path, json.dumps(body).encode(), headers,
                                 method="PUT" if path.endswith("/snapshot") else "POST")
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            return resp.status, json.loads(resp.read() or b"null")
    except urllib.error.HTTPError as exc:
        return exc.code, json.loads(exc.read() or b"null")


def _wait_for(what: str, check, timeout: float = WAIT, poll: float = 0.5):
    """Poll `check` until it returns something true; fail with `what` after `timeout`."""
    deadline = time.monotonic() + timeout
    while True:
        got = check()
        if got:
            return got
        if time.monotonic() > deadline:
            raise _fail("waited %ds for %s" % (timeout, what))
        time.sleep(poll)


@unittest.skipUnless(HUB_BINARY and KEYCLOAK or REQUIRED,
                     "FLAGMAN_E2E_HUB and FLAGMAN_E2E_KEYCLOAK are not set")
class HubEndToEndTest(unittest.TestCase):
    maxDiff = None

    def setUp(self) -> None:
        if not (HUB_BINARY and KEYCLOAK):
            self.fail("FLAGMAN_E2E_REQUIRE=1 but FLAGMAN_E2E_HUB or FLAGMAN_E2E_KEYCLOAK "
                      "is not set")
        self.tmp = Path(tempfile.mkdtemp(prefix="flagman-e2e-"))
        self.addCleanup(self._remove_tmp)
        self.home = self.tmp / "home"          # alice's home folder: ~/.flagman lives here
        self.tasks = self.tmp / "tasks"
        self.folder = self.tasks / TASK
        self.folder.mkdir(parents=True)
        self.home.mkdir()
        self.hub_log = self.tmp / "hub.log"
        self.outputs: list = []                # everything fm printed, checked for tokens
        self._start_hub()

    def _stop_hub(self) -> None:
        self.hub.terminate()
        try:
            self.hub.wait(10)
        except subprocess.TimeoutExpired:
            self.hub.kill()
            self.hub.wait()
        self._log_fh.close()

    def _remove_tmp(self) -> None:
        if os.environ.get("FLAGMAN_E2E_KEEP"):
            sys.stderr.write("kept: %s\n" % self.tmp)
            return
        # a background sync may still be closing its files; it never takes long
        for _ in range(20):
            shutil.rmtree(self.tmp, ignore_errors=True)
            if not self.tmp.exists():
                break
            time.sleep(0.5)

    # ------------------------------------------------------------ the hub and fm

    def _start_hub(self) -> None:
        env = dict(os.environ)
        env.update({
            "FLAGMAN_HUB_ADDR": "127.0.0.1:18081",
            "FLAGMAN_HUB_BASE_URL": HUB,
            "FLAGMAN_HUB_DATA_DIR": str(self.tmp / "hub-data"),
            "FLAGMAN_HUB_OIDC_ISSUER": "%s/realms/%s" % (KEYCLOAK, REALM),
            "FLAGMAN_HUB_OIDC_CLIENT_ID": "flagman-hub",
            "FLAGMAN_HUB_OIDC_CLIENT_SECRET": "flagman-test+secret:50%/x",
            "FLAGMAN_HUB_OIDC_GROUPS_CLAIM": "groups",
            "FLAGMAN_HUB_ADMIN_GROUPS": "flagman-admins",
        })
        self._log_fh = open(self.hub_log, "wb")
        self.addCleanup(self._log_fh.close)  # a second close does nothing
        self.hub = subprocess.Popen([HUB_BINARY, "serve"], env=env, stdout=self._log_fh,
                                    stderr=subprocess.STDOUT)
        self.addCleanup(self._stop_hub)  # runs before _remove_tmp, even if setUp fails
        deadline = time.monotonic() + 30
        while True:
            try:
                with urllib.request.urlopen(HUB + "/readyz", timeout=2) as resp:
                    if resp.status == 200:
                        return
            except OSError:
                pass
            if self.hub.poll() is not None or time.monotonic() > deadline:
                self._log_fh.flush()
                raise _fail("the hub did not start (is 127.0.0.1:18081, the address the test "
                            "realm allows, taken?):\n%s" % self.hub_log.read_text("utf-8"))
            time.sleep(0.3)

    def _env(self) -> dict:
        env = dict(os.environ)
        env.update({"HOME": str(self.home), "USERPROFILE": str(self.home),
                    "CLAUDE_PLUGIN_DATA": str(self.home / ".flagman"),
                    "PYTHONIOENCODING": "utf-8"})
        env.pop("CLAUDE_PLUGIN_OPTION_TASKS_ROOT", None)
        return env

    def fm(self, *args: str, ok: bool = True) -> str:
        """Run fm as alice; returns stdout and stderr together."""
        root = [] if args[0] == "hub" and args[1] in ("config", "sync", "logout") else \
            ["--root", str(self.tasks)]
        cmd = [sys.executable, str(FM), *root, *args]
        p = subprocess.run(cmd, env=self._env(), cwd=str(self.tmp), capture_output=True,
                           text=True, encoding="utf-8", timeout=120)
        out = p.stdout + p.stderr
        self.outputs.append("$ fm %s\n%s" % (" ".join(args), out))
        if ok and p.returncode != 0:
            raise _fail("fm %s: exit %d\n%s" % (" ".join(args), p.returncode, out))
        if not ok and p.returncode == 0:
            raise _fail("fm %s should have failed:\n%s" % (" ".join(args), out))
        return out

    def hook(self, session: str) -> str:
        """The prompt hook of a Claude Code session working in the task folder."""
        payload = json.dumps({"session_id": session, "cwd": str(self.folder),
                              "hook_event_name": "UserPromptSubmit", "prompt": "go on"})
        p = subprocess.run([sys.executable, str(HOOK), "prompt"], input=payload,
                           env=self._env(), capture_output=True, text=True, encoding="utf-8",
                           timeout=60)
        self.outputs.append("$ hook prompt\n%s%s" % (p.stdout, p.stderr))
        self.assertEqual(p.returncode, 0, p.stderr)
        return p.stdout

    def local_item(self, iid: str) -> dict:
        return next(it for it in store.load(self.folder)["items"] if it["id"] == iid)

    # ------------------------------------------------------------ the scenario

    def test_scenario(self) -> None:
        try:
            self.scenario()
        except BaseException:
            self._log_fh.flush()
            sys.stderr.write("\n--- hub log ---\n%s\n--- fm output ---\n%s\n" % (
                self.hub_log.read_text("utf-8", "replace")[-20000:], "\n".join(self.outputs)))
            raise

    def scenario(self) -> None:
        alice, bob = Browser(), Browser()
        alice.sign_in("alice")
        bob.sign_in("bob")
        self.bob = bob

        self.login(alice)
        gid = self.publish(bob)
        self.conflict(alice, bob, gid)
        self.note(bob, gid)
        self.answer(bob, gid)
        self.logout(alice)

        log = self.hub_log.read_text("utf-8", "replace")
        for secret in self.tokens:
            # assertFalse, not assertNotIn: a failure must not print the token
            self.assertFalse(secret in "\n".join(self.outputs), "a token in fm's output")
            self.assertFalse(secret in log, "a token in the hub log")

    def snapshot(self, who: Browser, gid: str) -> dict:
        status, body = who.api("GET", "/api/v1/graphs/%s/snapshot" % gid)
        self.assertEqual(status, 200, body)
        return body

    def item(self, snap: dict, iid: str) -> dict:
        return next(it for it in snap["snapshot"]["items"] if it["id"] == iid)

    def login(self, alice: Browser) -> None:
        """fm signs in with the device flow; alice confirms the code in her browser."""
        cmd = [sys.executable, str(FM), "hub", "login", HUB]
        lines: list = []
        with subprocess.Popen(cmd, env=self._env(), cwd=str(self.tmp), stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT, text=True, encoding="utf-8") as p:
            reader = threading.Thread(target=lambda: lines.extend(p.stdout), daemon=True)
            reader.start()
            try:
                code = _wait_for("the code fm shows", lambda: next(
                    (m.group(1) for m in (re.search(r"enter the code (\S+)", ln)
                                          for ln in lines) if m), None), timeout=30)
                page = alice.form("/device", {"action": "check", "code": code})
                self.assertIn("@alice", page)
                alice.form("/device", {"action": "approve", "code": code})
                p.wait(60)
            finally:
                if p.poll() is None:
                    p.kill()
                reader.join(5)
        out = "".join(lines)
        self.outputs.append("$ fm hub login\n" + out)
        self.assertEqual(p.returncode, 0, out)
        self.assertIn("ok: signed in to %s as @alice (Alice Admin)" % HUB, out)
        self.assertTrue((self.home / ".flagman" / "credentials.json").is_file())

        # the token for alice's other machine: the same device flow, straight through the API
        status, start = _token_call("/api/v1/device/code", {})
        self.assertEqual(status, 200, start)
        alice.form("/device", {"action": "approve", "code": start["user_code"]})
        status, tok = _token_call("/api/v1/token", {
            "grant_type": "urn:ietf:params:oauth:grant-type:device_code",
            "device_code": start["device_code"]})
        self.assertEqual(status, 200, tok)
        self.other_machine = tok["access_token"]
        self.tokens = [tok["access_token"], tok["refresh_token"]] + self.fm_tokens()
        self.tokens += [c.value for b in (alice, self.bob) for c in b.jar if len(c.value) > 16]

    def fm_tokens(self) -> list:
        """The tokens fm stored, read the way fm reads them (DPAPI on Windows), kept in
        memory only: to make sure none of them shows up anywhere."""
        code = ("import json, sys; sys.path.insert(0, sys.argv[1]); "
                "from taskgraph import hubhome; c = hubhome.load_credentials(); "
                "print(json.dumps([c['refresh_token'], c['access_token']]))")
        p = subprocess.run([sys.executable, "-c", code, str(SCRIPTS)], env=self._env(),
                           capture_output=True, text=True, encoding="utf-8", timeout=60)
        self.assertEqual(p.returncode, 0, p.stderr)
        tokens = [t for t in json.loads(p.stdout) if t]
        self.assertEqual(len(tokens), 2)
        return tokens

    def publish(self, bob: Browser) -> str:
        """A new graph goes to the hub by itself (publish=auto); later changes follow in the
        background, and fm hub publish gives the same graph."""
        out = self.fm(TASK, "init", "End to end")
        m = re.search(r"hub: published %s: (%s/g/([a-z0-9]+))" % (TASK, re.escape(HUB)), out)
        self.assertIsNotNone(m, out)
        gid = m.group(2)
        snap = self.snapshot(bob, gid)  # anyone signed in reads it
        self.assertEqual(snap["rev"], 1)
        self.assertEqual(snap["snapshot"]["task"]["title"], "End to end")
        self.assertEqual(snap["snapshot"].get("items") or [], [])
        self.fm(TASK, "add", "A", "Pick the storage")
        self.fm(TASK, "add", "B", "Write the migration", "after=A")
        out = self.fm("hub", "publish", TASK)
        self.assertIn("ok: %s is on the hub: %s" % (TASK, m.group(1)), out)
        _wait_for("A and B on the hub", lambda: [
            it["id"] for it in self.snapshot(bob, gid)["snapshot"].get("items") or []] == ["A", "B"])

        self.fm(TASK, "start", "A")  # sent by the sync fm starts after the write
        _wait_for("A doing on the hub",
                  lambda: self.item(self.snapshot(bob, gid), "A")["status"] == "doing")
        status = self.fm("hub", "status", TASK)
        self.assertIn("@alice", status)
        return gid

    def conflict(self, alice: Browser, bob: Browser, gid: str) -> None:
        """Alice's other machine sends a snapshot: this fm stops, says so, and --overwrite
        puts its version back."""
        snap = self.snapshot(bob, gid)
        theirs = json.loads(json.dumps(snap["snapshot"]))
        theirs["task"]["title"] = "Changed on the other machine"
        status, body = _token_call("/api/v1/graphs/%s/snapshot" % gid,
                                   {"base_rev": snap["rev"], "snapshot": theirs},
                                   self.other_machine)
        self.assertEqual(status, 200, body)
        hub_rev = body["rev"]

        self.fm(TASK, "set", "B", "summary=Plan the steps")
        show = _wait_for("the conflict in fm show", lambda: (
            lambda s: s if "holds another version" in s else None)(self.fm(TASK, "show")))
        self.assertIn("rev %d" % hub_rev, show)
        self.assertIn("fm hub publish %s --overwrite" % TASK, show)
        self.assertEqual(self.snapshot(bob, gid)["snapshot"]["task"]["title"],
                         "Changed on the other machine")  # nothing was merged
        out = self.fm("hub", "publish", TASK, ok=False)
        self.assertIn("holds another version", out)

        self.fm("hub", "publish", TASK, "--overwrite")
        snap = self.snapshot(bob, gid)
        self.assertEqual(snap["rev"], hub_rev + 1)
        self.assertEqual(snap["snapshot"]["task"]["title"], "End to end")
        self.assertEqual(self.item(snap, "B")["summary"], "Plan the steps")
        self.assertNotIn("holds another version", self.fm(TASK, "show"))

    def entries(self, who: Browser, gid: str) -> list:
        status, body = who.api("GET", "/api/v1/graphs/%s/entries" % gid)
        self.assertEqual(status, 200, body)
        return body["entries"]

    def note(self, bob: Browser, gid: str) -> None:
        """notes=agent-confirm: a note is a draft until confirmed, then it is in the journal."""
        self.assertIn("notes=agent-confirm", self.fm("hub", "config"))
        out = self.fm(TASK, "note", "A", "decision", "Keep SQLite; one file to back up.")
        m = re.search(r"draft (\d+)", out)
        self.assertIsNotNone(m, out)
        self.assertIn("Keep SQLite; one file to back up.", self.fm(TASK, "note"))
        self.fm("hub", "sync")
        self.assertEqual([e for e in self.entries(bob, gid) if e["kind"] == "decision"], [])

        self.fm(TASK, "note", "confirm", m.group(1))
        decision = _wait_for("the decision in the journal", lambda: next(
            (e for e in self.entries(bob, gid) if e["kind"] == "decision"), None))
        self.assertEqual(decision["body"], "Keep SQLite; one file to back up.")
        self.assertEqual(decision["item"], "A")
        self.assertEqual(decision["via"], "agent")
        self.assertEqual(decision["author"]["login"], "alice")
        self.assertNotIn("Keep SQLite", self.fm(TASK, "note"))  # no draft left

    def answer(self, bob: Browser, gid: str) -> None:
        """Bob answers on the web; the prompt hook pulls it and B leaves wait-me."""
        self.fm(TASK, "ask", "B", "Which database for the migration?")
        snap = _wait_for("B wait-me on the hub", lambda: (
            lambda s: s if self.item(s, "B")["status"] == "wait-me" else None)(
                self.snapshot(bob, gid)))
        self.assertIn("B", snap["wait_since"])

        status, entry = bob.api("POST", "/api/v1/graphs/%s/entries" % gid, {
            "kind": "answer", "item": "B", "body": "SQLite, the same file as the journal."})
        self.assertEqual(status, 201, entry)
        self.assertEqual(entry["via"], "web")

        # The person goes on with the session: each prompt asks for a pull in the background,
        # at most every hook.PULL_EVERY seconds, and tells what earlier pulls brought.
        told: list = []

        def prompt() -> bool:
            out = self.hook("s-e2e")
            if out:
                told.append(out)
            return bool(told) and self.local_item("B")["status"] == "doing"

        _wait_for("B to leave wait-me and the session to hear of it", prompt, poll=1.0)
        self.assertEqual(self.local_item("B")["wait"], "")
        self.assertEqual(len(told), 1, told)  # told once
        context = json.loads(told[0])["hookSpecificOutput"]["additionalContext"]
        self.assertIn("Team hub, graph %s" % TASK, context)
        self.assertIn("show B", context)
        self.assertNotIn("SQLite", context)  # the text only in fm show, framed
        shown = self.fm(TASK, "show", "B")
        self.assertIn("SQLite, the same file as the journal.", shown)
        self.assertIn("@bob", shown)
        # and the item left wait-me on the hub too, with the sync after the change
        _wait_for("B doing on the hub",
                  lambda: self.item(self.snapshot(bob, gid), "B")["status"] == "doing")

    def logout(self, alice: Browser) -> None:
        """Signing out revokes the token on the hub and forgets it here."""
        self.tokens += self.fm_tokens()  # refreshed meanwhile, if it was
        self.assertIn("ok: signed out of %s" % HUB, self.fm("hub", "logout"))
        self.assertFalse((self.home / ".flagman" / "credentials.json").exists())
        status, _, page = alice.open(HUB + "/tokens")
        self.assertEqual(status, 200)
        # only the other machine's sign-in is left
        self.assertEqual(len(re.findall(r'name="id" value="t_[a-z0-9]+"', page)), 1, page)


if __name__ == "__main__":
    unittest.main()


@unittest.skipUnless(HUB_BINARY or REQUIRED, "FLAGMAN_E2E_HUB is not set")
class LocalHubE2E(unittest.TestCase):
    """fm hub install --local with a real hub binary, packed and signed as a release (by the
    test key, swapped in this process only), then publish, the web sign-in link, stop, and fm
    starting the stopped hub for a sync. No identity provider."""

    def setUp(self) -> None:
        if not HUB_BINARY:
            self.fail("FLAGMAN_E2E_REQUIRE=1 but FLAGMAN_E2E_HUB is not set")
        from unittest import mock

        from tests import helpers
        from tests.test_hub_client import HubTestCase
        from tests.test_hub_local import make_archive, signed_sums
        from taskgraph import hublocal, hubstate, hubverify
        self.hublocal = hublocal
        base = HubTestCase("run")
        base.setUp()  # a temporary home
        self.addCleanup(base.doCleanups)
        self.tmp = base.tmp
        for target, name, value in (
                (hubverify, "KEY_FILE", helpers.ROOT / "tests" / "fixtures" / "hubverify" / "test.pub"),
                (hubstate, "spawn", lambda: None)):
            p = mock.patch.object(target, name, value)
            p.start()
            self.addCleanup(p.stop)
        tag = hublocal.platform_tag()
        name, data = make_archive(tag, payload=Path(HUB_BINARY).read_bytes())
        sums, sig = signed_sums({name: data})
        self.release = self.tmp / "release"
        self.release.mkdir()
        (self.release / name).write_bytes(data)
        (self.release / "SHA256SUMS").write_bytes(sums)
        (self.release / "SHA256SUMS.sig").write_bytes(sig)
        self.archive = self.release / name
        self.addCleanup(self._stop)

    def _stop(self) -> None:
        p = self.hublocal.paths()
        if p.env.exists() and self.hublocal.is_running(p):
            try:
                self.hublocal.stop_hub(p)
            except Exception as exc:  # the temporary folder cannot go while the hub runs
                print("could not stop the local hub: %s" % exc)
        if p.log.exists() and self._outcome_failed():
            print("--- local hub log ---\n" + p.log.read_text(encoding="utf-8", errors="replace"))

    def _outcome_failed(self) -> bool:
        result = getattr(self, "_outcome", None)
        return bool(result and not getattr(result, "success", True))

    def fm(self, *args) -> str:
        from tests.test_hub_client import run
        code, out, err = run(list(args))
        self.assertEqual(code, 0, "fm %s\n%s%s" % (" ".join(args), out, err))
        return out

    def test_install_publish_open_stop_revive(self) -> None:
        import socket
        from tests import helpers
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        out = self.fm("hub", "install", "--local", "--from", str(self.archive), "--port", str(port),
                      "--no-autostart")
        url = "http://127.0.0.1:%d" % port
        self.assertIn(url, out)

        folder = helpers.make_task(self.tmp / "work", helpers.make_graph())
        self.fm("hub", "publish", str(folder))
        self.assertIn("local hub: running at " + url, self.fm("hub", "status"))

        link = self.fm("hub", "open", "--print").splitlines()[0]
        self.assertTrue(link.startswith(url + "/auth/local?code="), link)

        class NoRedirect(urllib.request.HTTPRedirectHandler):
            def redirect_request(self, *a, **kw):
                return None
        opener = urllib.request.build_opener(NoRedirect, urllib.request.ProxyHandler({}))
        try:
            resp = opener.open(link, timeout=10)
            status = resp.status
        except urllib.error.HTTPError as exc:
            status = exc.code
        self.assertEqual(status, 303)

        self.fm("hub", "stop")
        self.assertFalse(self.hublocal.is_running(self.hublocal.paths()))
        self.fm(str(folder), "set", "3", "status=doing")
        self.fm("hub", "sync")
        self.assertTrue(self.hublocal.is_running(self.hublocal.paths()))
        self.fm("hub", "stop")
