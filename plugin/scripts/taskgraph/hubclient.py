"""HTTP client for the team hub (docs/hub/protocol.md), on urllib only.

- TLS: `ca_file` from ~/.flagman/config.json, else SSL_CERT_FILE, else the system store.
  A `ca_file` replaces the system certificates, as a corporate CA bundle usually does.
- Proxies: HTTPS_PROXY, HTTP_PROXY and NO_PROXY as urllib reads them (on Windows, the system
  proxy settings when none of these is set).
- Redirects are not followed: the protocol has none, and urllib would carry the
  Authorization header to whatever host a redirect names.
- Timeouts on every request. Errors come out as HubError (the hub answered with an error),
  HubUnreachable (no usable answer) or NotSignedIn; none of them carries a token.
"""
from __future__ import annotations

import http.client
import json
import os
import re
import socket
import ssl
import time
import urllib.error
import urllib.parse
import urllib.request

from . import hubhome

API = 1
MAX_RESPONSE_BYTES = 16 * 1024 * 1024
_TOKEN = re.compile(r"^[\x21-\x7e]{1,1024}$")
# what the protocol forbids in strings, plus C1 and bidi controls: never echo them to a terminal
_UNSAFE = re.compile("[\x00-\x08\x0b-\x1f\x7f-\x9f‪-‮⁦-⁩]")


class HubFailure(Exception):
    """Base of the errors below: one line for the person, no token in it."""


class HubError(HubFailure):
    """The hub answered with an error (protocol "Errors"), or with something that is not a
    Flagman answer (code "bad_response")."""

    def __init__(self, status: int, code: str, message: str, field=None, details=None):
        self.status, self.code, self.field, self.details = status, code, field, details
        self.text = message
        super().__init__("the hub answered %d %s: %s" % (status, code, message))


class HubUnreachable(HubFailure):
    """No answer: DNS, connection, TLS, proxy or timeout."""


class NotSignedIn(HubFailure):
    """No credentials, or the hub no longer accepts them."""


def clean(text, limit: int = 300) -> str:
    """Text from the hub made safe to print: no control or bidi characters, bounded length."""
    s = _UNSAFE.sub("", str(text))
    return s if len(s) <= limit else s[:limit - 1] + "…"


def normalize_url(url: str) -> str:
    """The hub's base URL as fm stores it, or ValueError saying what is wrong."""
    try:
        p = urllib.parse.urlsplit(url.strip())
        port = p.port  # ValueError when not a number in range
    except ValueError:
        raise ValueError("not a valid URL: %s" % clean(url)) from None
    scheme = p.scheme.lower()
    if scheme not in ("https", "http"):
        raise ValueError("the hub URL must start with https:// (or http://)")
    if not p.hostname:
        raise ValueError("the hub URL has no host")
    if p.username is not None or p.password is not None:
        raise ValueError("the hub URL must not contain a user name or password")
    if p.query or p.fragment:
        raise ValueError("the hub URL must not contain ? or #")
    if _UNSAFE.search(url) or any(c.isspace() for c in url.strip()):
        raise ValueError("the hub URL contains spaces or control characters")
    host = p.hostname.lower()
    if ":" in host:
        host = "[%s]" % host
    netloc = host if port is None else "%s:%d" % (host, port)
    return urllib.parse.urlunsplit((scheme, netloc, p.path.rstrip("/"), "", ""))


def _ssl_context(ca_file: str | None) -> ssl.SSLContext:
    cafile = ca_file or os.environ.get("SSL_CERT_FILE") or None
    try:
        return ssl.create_default_context(cafile=cafile)
    except (OSError, ssl.SSLError) as exc:
        where = "ca_file" if ca_file else "SSL_CERT_FILE"
        raise HubFailure("cannot load CA certificates from %s (%s): %s"
                         % (cafile, where, exc)) from None


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None  # urllib then raises HTTPError with the 3xx status


class Client:
    """Requests to one hub. `request` returns (status, JSON body or None, headers)."""

    def __init__(self, base_url: str, ca_file: str | None = None, timeout: float = 10.0,
                 user_agent: str = "flagman-fm") -> None:
        self.base = base_url.rstrip("/")
        self.timeout = timeout
        self.user_agent = user_agent
        handlers: list = [_NoRedirect()]
        if self.base.lower().startswith("https:"):
            handlers.append(urllib.request.HTTPSHandler(context=_ssl_context(ca_file)))
        # build_opener adds the default ProxyHandler, which reads the proxy settings now
        self._opener = urllib.request.build_opener(*handlers)

    def request(self, method: str, path: str, body: dict | None = None,
                token: str | None = None):
        headers = {"User-Agent": self.user_agent, "Accept": "application/json"}
        data = None
        if body is not None:
            data = json.dumps(body, ensure_ascii=False).encode("utf-8")
            headers["Content-Type"] = "application/json"
        if token is not None:
            headers["Authorization"] = "Bearer " + token
        req = urllib.request.Request(self.base + path, data=data, headers=headers,
                                     method=method)
        host = urllib.parse.urlsplit(self.base).netloc
        try:
            try:
                resp = self._opener.open(req, timeout=self.timeout)
            except urllib.error.HTTPError as exc:
                resp = exc
            with resp:
                status = resp.status if hasattr(resp, "status") else resp.code
                raw = resp.read(MAX_RESPONSE_BYTES + 1) if resp.fp is not None else b""
                rheaders = resp.headers
        except urllib.error.URLError as exc:
            raise HubUnreachable(self._why(host, exc.reason)) from None
        except (OSError, http.client.HTTPException) as exc:
            raise HubUnreachable(self._why(host, exc)) from None
        return status, self._body(status, raw, rheaders), rheaders

    def _why(self, host: str, reason) -> str:
        if isinstance(reason, ssl.SSLCertVerificationError):
            return ("the certificate of %s is not trusted (%s); if the hub uses a company CA, "
                    "run: fm hub config ca_file=PATH" % (host, clean(reason.verify_message
                                                                      or reason)))
        if isinstance(reason, (socket.timeout, TimeoutError)):
            return "no answer from %s in %g s" % (host, self.timeout)
        return "cannot reach %s: %s" % (host, clean(reason or "connection failed"))

    def _body(self, status: int, raw: bytes, headers):
        if 300 <= status < 400:
            raise HubError(status, "redirect", "a redirect to %s; check the hub URL"
                           % clean(headers.get("Location") or "?"))
        if len(raw) > MAX_RESPONSE_BYTES:
            raise HubError(status, "bad_response", "the answer is too large")
        data = None
        if raw:
            try:
                data = json.loads(raw.decode("utf-8"))
            except ValueError:
                data = None
            if not isinstance(data, dict):
                raise HubError(status, "bad_response",
                               "not a Flagman hub answer (is the URL right? a proxy page?)")
        if status >= 400:
            err = (data or {}).get("error")
            if not isinstance(err, dict) or not isinstance(err.get("code"), str):
                raise HubError(status, "bad_response", "an error without the hub's error body")
            raise HubError(status, clean(err["code"], 64), clean(err.get("message") or ""),
                           err.get("field"), err.get("details"))
        if data is None and status != 204:
            raise HubError(status, "bad_response", "an empty answer")
        return data


def check_token(value, what: str) -> str:
    if not isinstance(value, str) or not _TOKEN.match(value):
        raise HubError(200, "bad_response", "the hub sent no valid %s" % what)
    return value


class Session:
    """A Client signed in with the person's credentials.

    Refreshes the access token when it has expired or a request gets 401, then repeats the
    request once; a second 401 is final (protocol "Refresh"). A refresh token the hub has
    revoked or let expire ends in NotSignedIn.
    """

    def __init__(self, client: Client, credentials: dict) -> None:
        self.client = client
        self.creds = dict(credentials)

    def request(self, method: str, path: str, body: dict | None = None):
        token = self._access_token()
        try:
            return self.client.request(method, path, body, token=token)
        except HubError as exc:
            if exc.status != 401:
                raise
        token = self._refresh()
        try:
            return self.client.request(method, path, body, token=token)
        except HubError as exc:
            if exc.status == 401:
                raise NotSignedIn("the hub does not accept your sign-in; run: fm hub login") \
                    from None
            raise

    def _access_token(self) -> str:
        if self.creds.get("access_token") and self.creds["access_expires_at"] > time.time():
            return self.creds["access_token"]
        return self._refresh()

    def _refresh(self) -> str:
        try:
            body = self.client.request("POST", "/api/v1/token", {
                "grant_type": "refresh_token",
                "refresh_token": self.creds["refresh_token"]})[1] or {}
        except HubError as exc:
            if exc.code == "invalid_grant":
                raise NotSignedIn("your sign-in has expired or was revoked; run: fm hub login") \
                    from None
            raise
        access = check_token(body.get("access_token"), "access token")
        refresh = body.get("refresh_token")
        if refresh is not None:  # the hub rotates refresh tokens: keep the new one
            self.creds["refresh_token"] = check_token(refresh, "refresh token")
        self.creds["access_token"] = access
        self.creds["access_expires_at"] = expires_at(body.get("expires_in"))
        if isinstance(body.get("user"), dict):
            self.creds["user"] = public_user(body["user"])
        hubhome.save_credentials(self.creds["hub"], self.creds.get("user"),
                                 self.creds["refresh_token"], access,
                                 self.creds["access_expires_at"])
        return access


def expires_at(expires_in) -> float:
    """When to stop using an access token: a minute early, for clock skew and slow requests."""
    seconds = expires_in if isinstance(expires_in, int) and not isinstance(expires_in, bool) \
        else 3600
    return time.time() + max(0, seconds - 60)


def public_user(user: dict) -> dict:
    return {k: (clean(user[k], 200) if isinstance(user.get(k), str) else None)
            for k in ("id", "login", "name")}
