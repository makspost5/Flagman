"""~/.flagman: the hub settings (config.json) and the person's tokens (credentials.json).

No config.json means the hub is off and fm behaves as in 1.0. Nothing here creates the
directory unless a hub command asks to write.

Tokens are protected as docs/hub/protocol.md and the design ask: on Windows the token part
of credentials.json is encrypted with DPAPI for the current user; elsewhere the file has
mode 0600 in a 0700 directory. The agent runs as the same OS user, so this keeps tokens out
of backups, shared folders and other accounts, not out of the agent's reach; what limits a
stolen token is its lifetime and revocation on the web.
"""
from __future__ import annotations

import base64
import json
import os
import re
import sys
import time
from pathlib import Path

CONFIG_KEYS = ("hub", "notes", "publish", "ca_file")
NOTES_POLICIES = ("manual", "agent", "agent-confirm")
DEFAULT_NOTES = "agent-confirm"
PUBLISH_POLICIES = ("auto", "manual")  # auto: a new graph goes to the hub by itself
DEFAULT_PUBLISH = "auto"
PUBLISH_AUTO_LINE = ("new graphs go to this hub by themselves; to publish only on request: "
                     "fm hub config publish=manual")
CREDENTIALS_VERSION = 1
TOKEN = re.compile(r"^[\x21-\x7e]{1,1024}\Z")  # not $: it lets a final newline through
_ENTROPY = b"flagman hub credentials v1"  # DPAPI optional entropy: ties blobs to this use


class HomeError(Exception):
    """A file in ~/.flagman cannot be read or written."""


def flagman_dir() -> Path:
    return Path.home() / ".flagman"


def config_path() -> Path:
    return flagman_dir() / "config.json"


def credentials_path() -> Path:
    return flagman_dir() / "credentials.json"


def hub_enabled() -> bool:
    """The cheap check the rest of fm and the hook make before touching anything else."""
    try:
        return config_path().is_file()
    except OSError:  # closed to this process (store.hub_hidden)
        return False


# ---------------------------------------------------------------- files


def _ensure_dir(private: bool = False) -> Path:
    """Create ~/.flagman with mode 0700. `private`: also narrow a directory that already
    exists (the hook may have made it with the umask's mode) before tokens go into it."""
    d = flagman_dir()
    if not d.is_dir():
        try:
            d.mkdir(mode=0o700, parents=True)
        except FileExistsError:
            pass
        except OSError as exc:
            raise HomeError("cannot create %s: %s" % (d, exc)) from None
    if private and os.name != "nt":
        try:
            st = d.stat()
            if st.st_mode & 0o077 and st.st_uid == os.getuid():
                os.chmod(str(d), 0o700)
        except OSError as exc:
            raise HomeError("cannot make %s private: %s" % (d, exc)) from None
    return d


def _write_atomic(path: Path, data: bytes, private: bool) -> None:
    """Write a temp file next to `path` and rename it over, so readers never see half a file.

    `private` creates the temp file with mode 0600 from the start (no window in which another
    account could open it); Windows ignores the mode, DPAPI protects the tokens there.
    """
    _ensure_dir(private)
    tmp = path.with_name("%s.tmp-%d" % (path.name, os.getpid()))
    # O_EXCL after removing a leftover: the file is always new, with this mode, not a link
    flags = (os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_BINARY", 0)
             | getattr(os, "O_NOFOLLOW", 0))
    try:
        try:
            tmp.unlink()
        except FileNotFoundError:
            pass
        fd = os.open(str(tmp), flags, 0o600 if private else 0o644)
        try:
            with os.fdopen(fd, "wb") as fh:
                fh.write(data)
                fh.flush()
                os.fsync(fh.fileno())
            for attempt in range(20):  # on Windows a reader holding the file refuses it
                try:
                    os.replace(str(tmp), str(path))
                    break
                except PermissionError:
                    if attempt == 19:
                        raise
                    time.sleep(0.05)
        except BaseException:
            try:
                tmp.unlink()
            except OSError:
                pass
            raise
    except OSError as exc:
        raise HomeError("cannot write %s: %s" % (path, exc)) from None


def _read_json(path: Path) -> dict | None:
    try:
        text = path.read_text(encoding="utf-8")
    except FileNotFoundError:
        return None
    except OSError as exc:
        raise HomeError("cannot read %s: %s" % (path, exc)) from None
    try:
        data = json.loads(text)
    except ValueError as exc:
        raise HomeError("%s is not valid JSON: %s" % (path, exc)) from None
    if not isinstance(data, dict):
        raise HomeError("%s must hold a JSON object" % path)
    return data


def _dump(data: dict) -> bytes:
    return (json.dumps(data, ensure_ascii=False, indent=2, sort_keys=True) + "\n").encode("utf-8")


# ---------------------------------------------------------------- config.json


def load_config() -> dict | None:
    """The settings, or None when the hub is off. Keys fm does not know are kept as they are."""
    return _read_json(config_path())


def save_config(config: dict) -> None:
    _write_atomic(config_path(), _dump(config), private=False)


def notes_policy(config: dict | None) -> str:
    value = (config or {}).get("notes")
    return value if value in NOTES_POLICIES else DEFAULT_NOTES


def publish_policy(config: dict | None) -> str:
    value = (config or {}).get("publish")
    return value if value in PUBLISH_POLICIES else DEFAULT_PUBLISH


# ---------------------------------------------------------------- credentials.json


def load_credentials() -> dict | None:
    """{"hub", "user", "refresh_token", "access_token", "access_expires_at"} or None.

    A file this machine cannot decrypt (copied from another account or machine) or of an
    unknown version counts as no credentials, with the reason in HomeError.
    """
    data = _read_json(credentials_path())
    if data is None:
        return None
    if data.get("version") != CREDENTIALS_VERSION:
        raise HomeError("%s has an unknown version; run fm hub login again" % credentials_path())
    if "tokens_dpapi" in data:
        if os.name != "nt":
            raise HomeError("%s was written on Windows; run fm hub login again"
                            % credentials_path())
        try:
            raw = _dpapi(base64.b64decode(data["tokens_dpapi"]), protect=False)
            tokens = json.loads(raw.decode("utf-8"))
        except (OSError, ValueError, TypeError):
            raise HomeError("cannot decrypt %s (written by another Windows account?); "
                            "run fm hub login again" % credentials_path()) from None
    else:
        tokens = data.get("tokens")
    if not isinstance(tokens, dict) or not _is_token(tokens.get("refresh_token")):
        raise HomeError("%s has no valid refresh token; run fm hub login again"
                        % credentials_path())
    access = tokens.get("access_token")
    expires = tokens.get("access_expires_at")
    valid = _is_token(access) and isinstance(expires, (int, float)) \
        and not isinstance(expires, bool)
    return {"hub": data.get("hub"), "user": data.get("user"),
            "refresh_token": tokens["refresh_token"],
            "access_token": access if valid else None,  # a bad one is simply refreshed
            "access_expires_at": expires if valid else 0}


def _is_token(value) -> bool:
    """Printable ASCII without spaces: safe in a header and never echoed by an error."""
    return isinstance(value, str) and TOKEN.match(value) is not None


def save_credentials(hub: str, user: dict | None, refresh_token: str,
                     access_token: str | None, access_expires_at: float) -> None:
    tokens = {"refresh_token": refresh_token, "access_token": access_token,
              "access_expires_at": int(access_expires_at)}
    data = {"version": CREDENTIALS_VERSION, "hub": hub, "user": user,
            "saved_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())}
    if os.name == "nt":
        blob = _dpapi(json.dumps(tokens).encode("utf-8"), protect=True)
        data["tokens_dpapi"] = base64.b64encode(blob).decode("ascii")
    else:
        data["tokens"] = tokens
    _write_atomic(credentials_path(), _dump(data), private=True)


def delete_credentials() -> bool:
    """Remove credentials.json; False when there was none."""
    try:
        credentials_path().unlink()
    except FileNotFoundError:
        return False
    except OSError as exc:
        raise HomeError("cannot delete %s: %s" % (credentials_path(), exc)) from None
    return True


# ---------------------------------------------------------------- DPAPI (Windows)


def _dpapi(data: bytes, protect: bool) -> bytes:
    """CryptProtectData / CryptUnprotectData for the current user, through ctypes."""
    if sys.platform != "win32":
        raise OSError("DPAPI is only on Windows")
    import ctypes
    from ctypes import wintypes

    class Blob(ctypes.Structure):
        _fields_ = [("cbData", wintypes.DWORD), ("pbData", ctypes.POINTER(ctypes.c_char))]

    def blob(b: bytes):
        buf = ctypes.create_string_buffer(b, len(b))
        return Blob(len(b), ctypes.cast(buf, ctypes.POINTER(ctypes.c_char))), buf

    crypt32 = ctypes.WinDLL("crypt32", use_last_error=True)
    kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
    fn = crypt32.CryptProtectData if protect else crypt32.CryptUnprotectData
    fn.argtypes = [ctypes.POINTER(Blob), ctypes.c_void_p, ctypes.POINTER(Blob), ctypes.c_void_p,
                   ctypes.c_void_p, wintypes.DWORD, ctypes.POINTER(Blob)]
    fn.restype = wintypes.BOOL
    kernel32.LocalFree.argtypes = [ctypes.c_void_p]
    kernel32.LocalFree.restype = ctypes.c_void_p
    src, keep_src = blob(data)
    entropy, keep_entropy = blob(_ENTROPY)
    out = Blob()
    CRYPTPROTECT_UI_FORBIDDEN = 0x1
    if not fn(ctypes.byref(src), None, ctypes.byref(entropy), None, None,
              CRYPTPROTECT_UI_FORBIDDEN, ctypes.byref(out)):
        raise ctypes.WinError(ctypes.get_last_error())
    try:
        return ctypes.string_at(out.pbData, out.cbData)
    finally:
        kernel32.LocalFree(ctypes.cast(out.pbData, ctypes.c_void_p))
