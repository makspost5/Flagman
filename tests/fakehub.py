"""A fake hub and a fake proxy on the standard library, for the client tests.

FakeHub serves the example responses of docs/hub/fixtures/responses.json by default; a test
queues other answers per route with `answer()`. Every request is recorded.
"""
from __future__ import annotations

import json
import os
import re
import select
import shutil
import socket
import ssl
import subprocess
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
RESPONSES = json.loads((ROOT / "docs" / "hub" / "fixtures" / "responses.json")
                       .read_text(encoding="utf-8"))
DEFAULTS = {
    "GET /api/v1/info": "GET /api/v1/info",
    "GET /api/v1/me": "GET /api/v1/me",
    "POST /api/v1/device/code": "POST /api/v1/device/code",
    "POST /api/v1/token": "POST /api/v1/token (device_code)",
    "POST /api/v1/token/revoke": "POST /api/v1/token/revoke",
}


def example(name: str) -> tuple:
    r = RESPONSES[name]
    return r["status"], r["body"]


def error(status: int, code: str, message: str = "") -> tuple:
    return status, {"error": {"code": code, "message": message or code, "field": None,
                              "details": None}}


class _Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):  # keep test output quiet
        pass

    def _serve(self):
        hub = self.server.hub
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length) if length else b""
        body = json.loads(raw.decode("utf-8")) if raw else None
        route = "%s %s" % (self.command, self.path)
        with hub.lock:
            hub.requests.append({"route": route, "headers": dict(self.headers), "body": body,
                                 "path": self.path, "raw": raw})
            queue = hub.queued.get(route)
            answer = queue.pop(0) if queue else None
        if answer is None:
            for method, pattern, fn in hub.handlers:
                m = pattern.fullmatch(self.path)
                if method == self.command and m:
                    answer = fn(self, body, m)
                    break
        if answer is None:
            answer = example(DEFAULTS[route]) if route in DEFAULTS else \
                error(404, "not_found")
        if callable(answer):
            answer = answer(self, body)
            if answer is None:
                return
        status, payload = answer[0], answer[1]
        extra = answer[2] if len(answer) > 2 else {}
        data = b"" if payload is None else (
            payload if isinstance(payload, bytes) else json.dumps(payload).encode("utf-8"))
        self.send_response(status)
        if payload is not None and not isinstance(payload, bytes):
            self.send_header("Content-Type", "application/json; charset=utf-8")
        for k, v in extra.items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    do_GET = do_POST = do_PUT = do_DELETE = _serve


class FakeHub:
    def __init__(self, tls: ssl.SSLContext | None = None) -> None:
        self.requests: list = []
        self.queued: dict = {}
        self.handlers: list = []
        self.lock = threading.Lock()
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
        self.server.daemon_threads = True
        self.server.hub = self
        if tls is not None:
            self.server.socket = tls.wrap_socket(self.server.socket, server_side=True)
        scheme = "https" if tls is not None else "http"
        self.url = "%s://127.0.0.1:%d" % (scheme, self.server.server_address[1])
        self.thread = threading.Thread(target=self.server.serve_forever, args=(0.05,),
                                       daemon=True)
        self.thread.start()

    def answer(self, route: str, *answers) -> None:
        """Queue answers for a route ("POST /api/v1/token"): (status, body[, headers]) or a
        function (handler, body) -> answer or None when it answered itself."""
        with self.lock:
            self.queued.setdefault(route, []).extend(answers)

    def handle(self, method: str, pattern: str, fn) -> None:
        """Answer every `method` request whose path matches `pattern` (a regular expression)
        with fn(handler, body, match), when no queued answer comes first."""
        self.handlers.append((method, re.compile(pattern), fn))

    def routes(self) -> list:
        return [r["route"] for r in self.requests]

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()


class FakeProxy:
    """A forward proxy: plain requests by absolute URI and CONNECT tunnels. Records what
    it was asked for. For tests only: it connects wherever it is told."""

    def __init__(self) -> None:
        self.seen: list = []
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(8)
        self.url = "http://127.0.0.1:%d" % self.sock.getsockname()[1]
        threading.Thread(target=self._accept, daemon=True).start()

    def _accept(self):
        while True:
            try:
                conn, _ = self.sock.accept()
            except OSError:
                return
            threading.Thread(target=self._handle, args=(conn,), daemon=True).start()

    def _handle(self, conn):
        with conn:
            head = b""
            while b"\r\n\r\n" not in head:
                chunk = conn.recv(65536)
                if not chunk:
                    return
                head += chunk
            line = head.split(b"\r\n", 1)[0].decode("latin-1")
            self.seen.append(line)
            method, target, _ = line.split(" ", 2)
            if method == "CONNECT":
                host, port = target.rsplit(":", 1)
                upstream = socket.create_connection((host, int(port)))
                conn.sendall(b"HTTP/1.1 200 Connection established\r\n\r\n")
                self._pipe(conn, upstream)
                return
            # absolute URI: http://host:port/path
            rest = target.split("://", 1)[1]
            hostport, path = rest.split("/", 1)
            host, port = hostport.rsplit(":", 1)
            upstream = socket.create_connection((host, int(port)))
            first = ("%s /%s HTTP/1.1" % (method, path)).encode("latin-1")
            upstream.sendall(first + head[len(line):])
            self._pipe(conn, upstream)

    @staticmethod
    def _pipe(a, b):
        with b:
            socks = [a, b]
            while True:
                ready, _, _ = select.select(socks, [], [], 5)
                if not ready:
                    return
                for s in ready:
                    data = s.recv(65536)
                    if not data:
                        return
                    (b if s is a else a).sendall(data)

    def close(self):
        self.sock.close()


# ---------------------------------------------------------------- test certificates


def find_openssl() -> str | None:
    found = shutil.which("openssl")
    if found:
        return found
    for cand in (r"C:\Program Files\Git\usr\bin\openssl.exe",
                 r"C:\Program Files\Git\mingw64\bin\openssl.exe",
                 r"C:\Program Files\OpenSSL\bin\openssl.exe"):
        if Path(cand).is_file():
            return cand
    return None


_OPENSSL_CONF = """\
[req]
distinguished_name = dn
[dn]
[ca]
basicConstraints = critical, CA:TRUE
keyUsage = critical, keyCertSign, cRLSign
subjectKeyIdentifier = hash
[leaf]
basicConstraints = critical, CA:FALSE
keyUsage = critical, digitalSignature, keyEncipherment
extendedKeyUsage = serverAuth
subjectAltName = IP:127.0.0.1, DNS:localhost
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid
"""


_CERTS: dict = {}


def certs() -> dict:
    """make_certs() once per test run, in a temporary folder removed at exit."""
    if not _CERTS:
        import atexit
        import tempfile
        tmp = tempfile.TemporaryDirectory()
        atexit.register(tmp.cleanup)
        _CERTS.update(make_certs(Path(tmp.name)))
    return _CERTS


def make_certs(folder: Path) -> dict:
    """A test CA and a server certificate for 127.0.0.1 it signed, made with the openssl
    command (the standard library cannot make certificates). Skips the test when openssl is
    missing, unless TASKGRAPH_REQUIRE_OPENSSL=1 (CI) makes that a failure."""
    openssl = find_openssl()
    if openssl is None:
        if os.environ.get("TASKGRAPH_REQUIRE_OPENSSL") == "1":
            raise AssertionError("openssl not found and TASKGRAPH_REQUIRE_OPENSSL=1")
        raise unittest.SkipTest("openssl not found")
    folder.mkdir(parents=True, exist_ok=True)
    conf = folder / "openssl.cnf"
    conf.write_text(_OPENSSL_CONF, encoding="utf-8")
    f = {k: str(folder / k) for k in ("ca.key", "ca.pem", "leaf.key", "leaf.csr", "leaf.pem")}
    env = dict(os.environ, OPENSSL_CONF=str(conf), MSYS_NO_PATHCONV="1")

    def sh(*args):
        subprocess.run([openssl, *args], check=True, env=env, cwd=str(folder),
                       stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)

    sh("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", f["ca.key"], "-out",
       f["ca.pem"], "-days", "2", "-subj", "/CN=flagman test CA", "-config", str(conf),
       "-extensions", "ca")
    sh("req", "-new", "-newkey", "rsa:2048", "-nodes", "-keyout", f["leaf.key"], "-out",
       f["leaf.csr"], "-subj", "/CN=127.0.0.1", "-config", str(conf))
    sh("x509", "-req", "-in", f["leaf.csr"], "-CA", f["ca.pem"], "-CAkey", f["ca.key"],
       "-set_serial", "2", "-days", "2", "-out", f["leaf.pem"], "-extfile", str(conf),
       "-extensions", "leaf")
    return f


def server_tls(certs: dict) -> ssl.SSLContext:
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(certs["leaf.pem"], certs["leaf.key"])
    return ctx
