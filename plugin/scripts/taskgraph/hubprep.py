"""What fm sends to the hub: a local graph prepared as docs/hub/protocol.md asks in "What the
client must do before sending", and the secret scanner.

The allow-list is snapshot-fields.json next to this file, a byte-for-byte copy of
docs/hub/fixtures/snapshot-fields.json (the plugin ships only plugin/). Nothing here touches
the network or ~/.flagman.
"""
from __future__ import annotations

import hashlib
import ipaddress
import json
import os
import re
import socket
from pathlib import Path

FIELDS_FILE = Path(__file__).resolve().parent / "snapshot-fields.json"
SNAPSHOT_BYTES = 1048576
# the form of a hub graph id (protocol "Conventions"); fullmatch, so a trailing newline fails
GRAPH_ID = re.compile(r"[a-z0-9]{1,64}")
ENTRY_BODY_BYTES = 4096
HOST_MIN = 4  # shorter host names are not replaced: they match ordinary words

# control characters (tab and line feed allowed) and bidirectional overrides and isolates
CONTROL = re.compile("[\\x00-\\x08\\x0b-\\x1f\\x7f-\\x9f\\u202a-\\u202e\\u2066-\\u2069]")
# an unpaired surrogate: fm check lets it through, but it cannot be encoded as UTF-8
SURROGATE = re.compile("[\\ud800-\\udfff]")
# an absolute http(s) URL with an ASCII host and no user name or password (fixtures README)
URL_FORM = re.compile(r"""(?i:https?)://
    (?:[A-Za-z0-9][A-Za-z0-9.-]*|\[(?P<ip6>[0-9A-Fa-f:.]+)\])   # ASCII host name or [IPv6]
    (?::[0-9]{1,5})?                                            # numeric port
    (?:[/?#](?:[^\s%]|%[0-9A-Fa-f]{2})*)?                       # path, query, fragment
    """, re.X | re.A)

# What the scanner looks for. A match refuses the whole snapshot or entry, so the patterns
# are specific: a token prefix, a key header, a password inside a connection string. The
# name says what was found; the value itself is never printed.
SECRETS = [(name, re.compile(rx)) for name, rx in (
    ("a Flagman hub token", r"\bfmh_[A-Za-z0-9]{2}_[A-Za-z0-9_-]{8,}"),
    ("a GitHub token", r"\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})"),
    ("a GitLab token", r"\bgl(?:pat|dt|rt|ptt|cbt|ft|imt|oas|soat|agent)-[A-Za-z0-9_-]{20,}"),
    ("an AWS access key", r"\b(?:AKIA|ASIA|ABIA|ACCA)[A-Z0-9]{16}\b"),
    ("an AWS secret key", r"(?i)aws_?secret_?(?:access_?)?key\W{0,4}[A-Za-z0-9/+=]{40}"),
    ("a Slack token", r"\bxox[abposre]-[A-Za-z0-9-]{10,}"),
    ("a Slack webhook", r"(?i)hooks\.slack\.com/(?:services|workflows)/[A-Za-z0-9/_-]{20,}"),
    ("a Google API key", r"\bAIza[0-9A-Za-z_-]{35}"),
    ("a Stripe key", r"\b(?:sk|rk)_live_[0-9A-Za-z]{20,}"),
    ("an npm token", r"\bnpm_[A-Za-z0-9]{36}\b"),
    ("an API key", r"\bsk-[A-Za-z0-9_-]{32,}"),
    ("a Telegram bot token", r"\b[0-9]{8,10}:AA[A-Za-z0-9_-]{33}\b"),
    ("a JSON Web Token", r"\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}"),
    ("a private key", r"-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----"
                      r"|PuTTY-User-Key-File-[0-9]"),
    ("a password in a URL", r"(?i)\b[a-z][a-z0-9+.-]{1,20}://[^\s/:@]+:[^\s/@]+@[^\s/]"),
    ("a password in a connection string",
     r"(?i)(?:^|[;\s\"'])(?:password|pwd)\s*=\s*[^;\s\"']{3,}\s*(?:;|$)"),
    ("an authorization header", r"(?i)\bauthorization\s*:\s*(?:bearer|basic|token)\s+\S{12,}"),
)]


class PrepareError(Exception):
    """The client refuses to send: `code` as the hub would name it (or `secret`), `field` the
    path in the local graph (`items[0].id`, empty for the graph as a whole)."""

    def __init__(self, code: str, field: str, what: str | None = None) -> None:
        self.code, self.field, self.what = code, field, what
        where = " at %s" % field if field else ""
        if code == "secret":
            text = "%s looks like %s; not sent" % (field or "the text", what)
        elif code == "too_large":
            text = "the snapshot is over %d bytes; not sent" % SNAPSHOT_BYTES
        else:
            text = "%s%s; not sent" % (code, where)
        super().__init__(text)


def scan(value: str) -> str | None:
    """The kind of secret the text holds, or None."""
    for name, rx in SECRETS:
        if rx.search(value):
            return name
    return None


def is_url(value: str) -> bool:
    """The URL grammar of the fixtures README."""
    m = URL_FORM.fullmatch(value)
    if not m or CONTROL.search(value):
        return False
    if m.group("ip6") is not None:
        try:
            ipaddress.IPv6Address(m.group("ip6"))
        except ValueError:
            return False
        tail = m.group("ip6").rsplit(":", 1)[-1]  # older Pythons accept 01.2.3.4; Go does not
        if "." in tail and any(len(o) > 1 and o[0] == "0" for o in tail.split(".")):
            return False
    return True


_FIELDS: dict = {}


def fields() -> dict:
    if not _FIELDS:
        with open(FIELDS_FILE, encoding="utf-8") as fh:
            _FIELDS.update(json.load(fh))
    return _FIELDS


def _resolve(node: dict) -> dict:
    ref = node.get("$ref")
    return fields()["definitions"][ref] if ref else node


def _is_int(v) -> bool:
    """A JSON integer the hub takes: 64 bits (docs/hub/fixtures/README.md, int)."""
    return isinstance(v, int) and not isinstance(v, bool) and -2 ** 63 <= v < 2 ** 63


_TYPES = {"object": lambda v: isinstance(v, dict), "list": lambda v: isinstance(v, list),
          "string": lambda v: isinstance(v, str), "int": _is_int}


_FQDN: dict = {}


FQDN_WAIT = 2.0  # seconds; some systems (macOS runners, a VPN without DNS) take far longer


def _fqdn(name: str) -> str:
    """socket.getfqdn(), once per process and waiting at most FQDN_WAIT: it asks DNS, which
    may hang for half a minute. A late answer is still kept for the next call; until then
    "" (the caller may know the name from an earlier run)."""
    if name not in _FQDN:
        import threading

        def ask() -> None:
            try:
                _FQDN[name] = socket.getfqdn()
            except OSError:
                _FQDN[name] = ""
        if name not in _ASKING:  # wait only the first time; later calls take what is there
            t = _ASKING[name] = threading.Thread(target=ask, daemon=True)
            t.start()
            t.join(FQDN_WAIT)
    return _FQDN.get(name, "")


_ASKING: dict = {}


def local_context(known: tuple = ()) -> dict:
    """This machine's home directory and host names, for step 3. May ask DNS for the full
    host name: call it from the background sync or a command a person waits for, never
    from a graph write. `known`: full names from earlier runs, replaced too, so
    that a slow or failing DNS does not send the domain ("fqdn" in the result is the name
    DNS gave now, to remember)."""
    hosts = set()
    for name in (socket.gethostname(), os.environ.get("COMPUTERNAME") or ""):
        if name:
            hosts.update((name, name.split(".")[0]))
    full = _fqdn(socket.gethostname())
    if "." not in full:  # DNS failed fast and gave the short name back: not a full name
        full = ""
    for name in (full, *known):  # all: replacing too much only costs a word
        if name and not name.startswith("localhost"):
            hosts.update((name, name.split(".")[0]))
    return {"os": "windows" if os.name == "nt" else "posix", "home": str(Path.home()),
            "hosts": sorted(h for h in hosts if h), "fqdn": full or ""}


def _home_pattern(home: str, windows: bool):
    parts = re.split(r"[\\/]", home.rstrip("\\/")) if windows else home.rstrip("/").split("/")
    sep = r"[\\/]" if windows else "/"
    return re.compile(sep.join(re.escape(p) for p in parts) + r"(?![A-Za-z0-9_.-])", re.I)


def encode(body: dict) -> bytes:
    """The bytes fm sends: compact JSON in UTF-8, non-ASCII characters as they are."""
    return json.dumps(body, ensure_ascii=False, separators=(",", ":")).encode("utf-8")


class Preparer:
    """Steps 3 and 4 (local names, cleaning) for one machine; prepare() runs all seven."""

    def __init__(self, context: dict) -> None:
        windows = context.get("os") == "windows"
        home = context.get("home")
        # a home of / or C:\ would replace every path; such a home is not replaced
        self.home = _home_pattern(home, windows) \
            if home and len(home.strip("\\/:")) > 2 else None
        # the fully qualified name first, so that its domain goes with it
        hosts = sorted({h for h in context.get("hosts", []) if len(h) >= HOST_MIN},
                       key=lambda h: (-len(h), h))
        # whole words: letters, digits, _ and - around the name make a longer word; a dot
        # does not, so pc.lan becomes <host>.lan
        self.hosts = [re.compile(r"(?<![A-Za-z0-9_-])%s(?![A-Za-z0-9_-])" % re.escape(h),
                                 re.I | re.A) for h in hosts]

    def text(self, value: str) -> str:
        if self.home:
            value = self.home.sub("~", value)
        for pattern in self.hosts:
            value = pattern.sub("<host>", value)
        value = value.replace("\r\n", "\n").replace("\r", "\n")
        return SURROGATE.sub("\ufffd", CONTROL.sub("", value))


def _check_secret(value: str, path: str) -> None:
    found = scan(value)
    if found:
        raise PrepareError("secret", path, found)


def hub_links(local: dict) -> dict:
    """The local graph with each item's `sub` object replaced by the hub graph id it holds
    (snapshot field `sub`), or removed when it holds none: a folder name never goes to the
    hub. A shallow copy; the graph passed in is not changed."""
    items = local.get("items")
    if not isinstance(items, list) or not any(
            isinstance(it, dict) and "sub" in it for it in items):
        return local
    out = []
    for it in items:
        if isinstance(it, dict) and "sub" in it:
            it = dict(it)
            sub = it.pop("sub")
            if isinstance(sub, dict) and isinstance(sub.get("hub"), str):
                it["sub"] = sub["hub"]
        out.append(it)
    return dict(local, items=out)


FRAME_FIELDS = ("frame", "after")  # of a group; protocol feature "group_frames"


def has_frames(local: dict) -> bool:
    groups = local.get("groups")
    return isinstance(groups, list) and any(
        isinstance(g, dict) and any(k in g for k in FRAME_FIELDS) for g in groups)


def without_frames(local: dict) -> dict:
    """The graph for a hub that does not know frames: groups lose `frame` and `after`.
    A shallow copy; the graph passed in is not changed."""
    if not has_frames(local):
        return local
    return dict(local, groups=[
        {k: v for k, v in g.items() if k not in FRAME_FIELDS} if isinstance(g, dict) else g
        for g in local["groups"]])


def prepare(local: dict, context: dict, base_rev: int | None = None,
            scan: bool = True) -> dict:
    """The snapshot fm sends for a local graph, or PrepareError. base_rev None measures the
    body of POST /graphs; a number, the body of a PUT. scan=False skips the secret scanner,
    for what comes from the hub (`fm hub pull`): it is there already, and refusing it would
    only keep the graph out of reach."""
    prep = Preparer(context)
    check = _check_secret if scan else (lambda value, path: None)

    def walk(node: dict, value, path: str):
        """The prepared value, or None when the value must be dropped."""
        node = _resolve(node)
        if not _TYPES[node["type"]](value):
            return None
        kind = node["type"]
        if kind == "object":
            out = {}
            for key, sub in node["fields"].items():
                if key not in value:
                    continue
                if value[key] is None:
                    out[key] = None
                    continue
                got = walk(sub, value[key], "%s.%s" % (path, key) if path else key)
                if got is not None:
                    out[key] = got
            if any(out.get(k) is None for k in node.get("required", [])):
                return None
            return out
        if kind == "list":
            out, seen = [], set()
            for n, v in enumerate(value):
                got = walk(node["of"], v, "%s[%d]" % (path, n))
                if got is None:
                    continue
                # fm check does not catch duplicate group or session ids; the hub does
                key = node.get("unique_key")
                mark = got.get(key) if key else got if node.get("unique") else None
                if mark is not None:
                    if mark in seen:
                        raise PrepareError("invalid", "%s[%d]%s"
                                           % (path, n, "." + key if key else ""))
                    seen.add(mark)
                out.append(got)
            if len(out) > node.get("max", len(out)):
                raise PrepareError("too_many", path)
            return out
        if kind == "string":
            if node.get("cut"):
                check(value, path)  # before cutting: a cut must not hide half a token
                value = prep.text(value)
                check(value, path)
                if len(value) > node["max"]:
                    value = value[:node["max"] - 1] + "\u2026"
                return value
            if node.get("url"):
                ok = len(value) <= node["max"] and is_url(value) and not SURROGATE.search(value)
                if ok:
                    check(value, path)
                return value if ok else None
            if "enum" in node and value not in node["enum"]:
                return None
            # ids and stage names are never changed: refuse instead
            check(value, path)
            if CONTROL.search(value) or SURROGATE.search(value) or "\r" in value:
                raise PrepareError("invalid", path)
            if len(value) > node.get("max", len(value)):
                raise PrepareError("too_long", path)
            if node.get("format") == "graph-id" and not GRAPH_ID.fullmatch(value):
                raise PrepareError("invalid", path)
            return value
        low, high = node.get("min"), node.get("max")
        if ("enum" in node and value not in node["enum"]) \
                or (low is not None and value < low) or (high is not None and value > high):
            return None
        return value

    out = walk(fields()["snapshot"], hub_links(local), "")
    if out is None:
        raise PrepareError("invalid", "")
    body = {"snapshot": out} if base_rev is None else {"base_rev": base_rev, "snapshot": out}
    if len(encode(body)) > SNAPSHOT_BYTES:
        raise PrepareError("too_large", "")
    return out


def prepare_entry_body(body: str, context: dict) -> str:
    """An entry body after steps 3, 4 and 5; over 4096 bytes is refused, not cut."""
    _check_secret(body, "body")
    text = Preparer(context).text(body)
    _check_secret(text, "body")
    if len(text.encode("utf-8")) > ENTRY_BODY_BYTES:
        raise PrepareError("too_long", "body")
    return text


def without_nulls(value):
    if isinstance(value, dict):
        return {k: without_nulls(v) for k, v in value.items() if v is not None}
    if isinstance(value, list):
        return [without_nulls(v) for v in value]
    return value


def content_hash(snapshot: dict) -> str:
    """Equal for snapshots equal by content (protocol "GET .../snapshot"): nulls removed, keys
    in any order. Numbers are ints in a snapshot, so their text is their value."""
    data = json.dumps(without_nulls(snapshot), ensure_ascii=False, sort_keys=True,
                      separators=(",", ":"))
    return hashlib.sha256(data.encode("utf-8", "surrogatepass")).hexdigest()
