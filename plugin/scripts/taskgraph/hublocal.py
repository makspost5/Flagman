"""The local hub: a Flagman hub for one person on their own machine (docs/hub/local.md).

`fm hub install --local` downloads the hub binary of the plugin's version from the GitHub
release, checks the release's signature (hubverify), and runs it from ~/.flagman/hub in the
local mode: on 127.0.0.1 only, its owner signed in with the key file the hub keeps in its data
directory. `fm hub start | stop | open | uninstall` manage it, and fm starts it when it needs
the hub and finds it stopped.
"""
from __future__ import annotations

import io
import json
import os
import platform
import socket
import subprocess
import sys
import tarfile
import urllib.error
import urllib.request
import zipfile
from pathlib import Path

from . import hubclient, hubhome, hubverify
from .hubclient import HubFailure

DEFAULT_PORT = 8780
PORT_TRIES = 20
RELEASES = "https://github.com/makspost5/Flagman/releases/download/v%s/%s"
MAX_DOWNLOAD = 200 * 1024 * 1024
PLUGIN_JSON = Path(__file__).resolve().parents[2] / ".claude-plugin" / "plugin.json"
SUPPORTED = ("windows_amd64", "linux_amd64", "linux_arm64", "darwin_arm64")
KEY_FILE = "local-owner.key"


class Usage(Exception):
    """A bad command line (hubcli turns it into HubUsage)."""


class Paths:
    """Where the local hub lives: ~/.flagman/hub/{bin/flagman-hub, data/, hub.env, hub.log, hub.pid}."""

    def __init__(self, root: Path) -> None:
        self.root = root
        self.bin = root / "bin" / ("flagman-hub.exe" if os.name == "nt" else "flagman-hub")
        self.data = root / "data"
        self.env = root / "hub.env"
        self.log = root / "hub.log"
        self.pid = root / "hub.pid"


def paths() -> Paths:
    return Paths(hubhome.flagman_dir() / "hub")


def _platform_tag() -> str:
    os_ = {"win32": "windows", "linux": "linux", "darwin": "darwin"}.get(
        sys.platform, "linux" if sys.platform.startswith("linux") else sys.platform)
    machine = platform.machine().lower()
    arch = {"amd64": "amd64", "x86_64": "amd64", "x64": "amd64",
            "arm64": "arm64", "aarch64": "arm64"}.get(machine, machine)
    tag = "%s_%s" % (os_, arch)
    if tag not in SUPPORTED:
        raise HubFailure("there is no hub binary for this machine (%s); build the hub from source "
                         "or run it in Docker: see docs/hub in the Flagman repository" % tag)
    return tag


def platform_tag() -> str:
    """The release's name for this machine: windows_amd64, linux_amd64, linux_arm64 or darwin_arm64."""
    return _platform_tag()


def plugin_version() -> str:
    try:
        return str(json.loads(PLUGIN_JSON.read_text(encoding="utf-8"))["version"])
    except (OSError, ValueError, KeyError, TypeError) as exc:
        raise HubFailure("cannot read the plugin version from %s: %s" % (PLUGIN_JSON, exc)) from None


def fetch(url: str) -> bytes:
    """GET url (GitHub releases redirect to their storage), at most MAX_DOWNLOAD bytes."""
    req = urllib.request.Request(url, headers={"User-Agent": "flagman-fm"})
    try:
        with urllib.request.urlopen(req, timeout=60) as resp:
            data = resp.read(MAX_DOWNLOAD + 1)
    except urllib.error.HTTPError as exc:
        raise HubFailure("cannot download %s: HTTP %s" % (url, exc.code)) from None
    except (urllib.error.URLError, OSError) as exc:
        raise HubFailure("cannot download %s: %s" % (url, getattr(exc, "reason", exc))) from None
    if len(data) > MAX_DOWNLOAD:
        raise HubFailure("%s is larger than %d MB" % (url, MAX_DOWNLOAD // (1024 * 1024)))
    return data


# ---------------------------------------------------------------- hub.env


def read_env(p: Paths) -> dict:
    """hub.env as a dict; {} when there is none."""
    try:
        text = p.env.read_text(encoding="utf-8")
    except OSError:
        return {}
    out = {}
    for line in text.splitlines():
        key, sep, value = line.partition("=")
        if sep and key.strip() and not key.startswith("#"):
            out[key.strip()] = value
    return out


def write_env(p: Paths, port: int) -> None:
    p.root.mkdir(parents=True, exist_ok=True)
    text = ("# written by fm hub install; change it with fm hub install, not by hand\n"
            "FLAGMAN_HUB_LOCAL=1\nFLAGMAN_HUB_ADDR=127.0.0.1:%d\nFLAGMAN_HUB_DATA_DIR=%s\n"
            % (port, p.data))
    tmp = p.env.with_name(p.env.name + ".new")
    tmp.write_text(text, encoding="utf-8")
    os.replace(str(tmp), str(p.env))


def hub_url(p: Paths) -> str | None:
    addr = read_env(p).get("FLAGMAN_HUB_ADDR")
    return "http://" + addr if addr else None


def env_port(p: Paths) -> int | None:
    addr = read_env(p).get("FLAGMAN_HUB_ADDR", "")
    port = addr.rsplit(":", 1)[-1]
    return int(port) if port.isdigit() else None


def _free(port: int) -> bool:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        try:
            s.bind(("127.0.0.1", port))
        except OSError:
            return False
    return True


def pick_port(preferred: int, fixed: bool = False) -> int:
    """`preferred` if it is free on 127.0.0.1, else the next free one (unless `fixed`)."""
    if _free(preferred):
        return preferred
    if fixed:
        raise HubFailure("port %d on 127.0.0.1 is in use; pick another with --port" % preferred)
    for port in range(preferred + 1, preferred + PORT_TRIES):
        if _free(port):
            return port
    raise HubFailure("ports %d-%d on 127.0.0.1 are all in use; pick one with --port"
                     % (preferred, preferred + PORT_TRIES - 1))


# ---------------------------------------------------------------- the process (Task 6)


def is_running(p: Paths) -> bool:
    """The hub of hub.env answers /readyz."""
    url = hub_url(p)
    if not url:
        return False
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    try:
        with opener.open(url + "/readyz", timeout=2) as resp:
            return resp.status == 200
    except (urllib.error.URLError, OSError, ValueError):
        return False


def start_hub(p: Paths) -> str:
    raise NotImplementedError


def stop_hub(p: Paths) -> bool:
    raise NotImplementedError


def login_by_key(url: str, user_agent: str) -> None:
    raise NotImplementedError


def backup(p: Paths) -> None:
    """flagman-hub backup into data/backups, before the binary is replaced."""
    env = dict(os.environ, FLAGMAN_HUB_CONFIG=str(p.env))
    res = subprocess.run([str(p.bin), "backup"], env=env, cwd=str(p.root), stdin=subprocess.DEVNULL,
                         stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=120)
    if res.returncode != 0:
        raise HubFailure("the backup before the update failed, nothing was changed: %s"
                         % hubclient.clean(res.stderr.decode("utf-8", "replace")))


# ---------------------------------------------------------------- install


def _binary_name(tag: str) -> str:
    return "flagman-hub.exe" if tag.startswith("windows") else "flagman-hub"


def archive_name(version: str, tag: str) -> str:
    return "flagman-hub_%s_%s.%s" % (version, tag, "zip" if tag.startswith("windows") else "tar.gz")


def extract_binary(name: str, archive: bytes, tag: str) -> bytes:
    """The hub binary out of the release archive: only the member TOP/flagman-hub[.exe] by its
    exact name and only a regular file; nothing else of the archive is written anywhere."""
    top = name[:-len(".tar.gz")] if name.endswith(".tar.gz") else name.rsplit(".", 1)[0]
    member = "%s/%s" % (top, _binary_name(tag))
    missing = HubFailure("the archive %s has no %s" % (name, member))
    try:
        if name.endswith(".zip"):
            with zipfile.ZipFile(io.BytesIO(archive)) as z:
                try:
                    info = z.getinfo(member)
                except KeyError:
                    raise missing from None
                if info.is_dir() or info.file_size > MAX_DOWNLOAD:
                    raise missing
                return z.read(info)
        with tarfile.open(fileobj=io.BytesIO(archive), mode="r:gz") as t:
            try:
                info = t.getmember(member)
            except KeyError:
                raise missing from None
            f = t.extractfile(info) if info.isreg() and info.size <= MAX_DOWNLOAD else None
            if f is None:
                raise missing
            return f.read()
    except (zipfile.BadZipFile, tarfile.TarError, OSError, EOFError) as exc:
        raise HubFailure("the archive %s cannot be read: %s" % (name, exc)) from None


def _release(version: str, tag: str, from_path: str | None) -> tuple:
    """(archive name, archive, SHA256SUMS, SHA256SUMS.sig)."""
    if from_path:
        path = Path(from_path).expanduser()
        try:
            archive = path.read_bytes()
            sums = (path.parent / "SHA256SUMS").read_bytes()
            sig = (path.parent / "SHA256SUMS.sig").read_bytes()
        except OSError as exc:
            raise HubFailure("--from needs the archive with SHA256SUMS and SHA256SUMS.sig of its "
                             "release next to it: %s" % exc) from None
        return path.name, archive, sums, sig
    name = archive_name(version, tag)
    return (name, fetch(RELEASES % (version, name)), fetch(RELEASES % (version, "SHA256SUMS")),
            fetch(RELEASES % (version, "SHA256SUMS.sig")))


def _parse(args: list[str]) -> dict:
    opts = {"local": False, "team": None, "port": None, "from": None, "release": None,
            "switch": False, "new_key": False}
    it = iter(args)
    for a in it:
        if a in ("--local", "--switch", "--new-key"):
            opts[a[2:].replace("-", "_")] = True
        elif a in ("--team", "--port", "--from", "--release"):
            value = next(it, None)
            if value is None:
                raise Usage("%s needs a value" % a)
            opts[a[2:]] = value
        else:
            raise Usage("install does not take %r" % a)
    if opts["local"] and opts["team"]:
        raise Usage("install takes --local or --team URL, not both")
    if opts["port"] is not None:
        if not opts["port"].isdigit() or not 1024 <= int(opts["port"]) <= 65535:
            raise Usage("--port takes a number from 1024 to 65535")
        opts["port"] = int(opts["port"])
    return opts


MODES = "fm hub install --local (a hub for yourself on this machine) or --team URL (your team's hub)"


def install(args: list[str], out, err, user_agent: str) -> int:
    opts = _parse(args)
    if not opts["local"] and not opts["team"]:
        if not sys.stdin or not sys.stdin.isatty():
            raise Usage("install needs a choice: " + MODES)
        answer = input("A hub for yourself on this machine, or your team's hub? [local/team] ").strip().lower()
        if answer.startswith("l"):
            opts["local"] = True
        elif answer.startswith("t"):
            opts["team"] = input("The team hub's URL: ").strip()
        else:
            raise Usage("install needs a choice: " + MODES)
    if opts["team"]:
        return _install_team(opts["team"], out)
    return _install_local(opts, out, err, user_agent)


def _install_team(url: str, out) -> int:
    try:
        url = hubclient.normalize_url(url)
    except ValueError as exc:
        raise Usage(str(exc)) from None
    config = dict(hubhome.load_config() or {})
    config["hub"] = url
    config.pop("local", None)
    hubhome.save_config(config)
    out.write("ok: fm will use the hub %s\n" % url)
    out.write("sign in (it opens a page for you to confirm): fm hub login %s\n" % url)
    return 0


def _install_local(opts: dict, out, err, user_agent: str) -> int:
    p = paths()
    config = dict(hubhome.load_config() or {})
    if config.get("hub") and not config.get("local") and not opts["switch"]:
        raise HubFailure("fm is set up for the hub %s; graphs published there stay there. Run "
                         "fm hub install --local --switch to use a local hub instead"
                         % hubclient.clean(config["hub"]))
    version = opts["release"] or plugin_version()
    tag = platform_tag()
    name, archive, sums, sig = _release(version, tag, opts["from"])
    try:
        hubverify.check_release(sums, sig, name, archive)
    except hubverify.VerifyError as exc:
        raise HubFailure("the hub release does not check out, nothing was installed: %s" % exc) from None
    binary = extract_binary(name, archive, tag)

    p.bin.parent.mkdir(parents=True, exist_ok=True)
    p.data.mkdir(parents=True, exist_ok=True)
    if os.name != "nt":
        os.chmod(str(p.data), 0o700)
    tmp = p.bin.with_name(p.bin.name + ".new")
    tmp.write_bytes(binary)
    if os.name != "nt":
        os.chmod(str(tmp), 0o755)

    running = p.bin.exists() and is_running(p)
    if opts["port"] is not None:
        port = opts["port"] if running and opts["port"] == env_port(p) else pick_port(opts["port"], True)
    elif running and env_port(p):
        port = env_port(p)
    else:
        port = pick_port(env_port(p) or DEFAULT_PORT)
    if running:
        backup(p)
        stop_hub(p)
    os.replace(str(tmp), str(p.bin))
    write_env(p, port)
    if opts["new_key"]:
        try:
            (p.data / KEY_FILE).unlink()
        except FileNotFoundError:
            pass

    url = start_hub(p)
    old = None
    if config.get("hub") and config["hub"] != url:
        try:
            old = hubhome.load_credentials()
        except Exception:
            old = None
    login_by_key(url, user_agent)
    new = dict(config)
    new["hub"] = url
    new["local"] = True
    hubhome.save_config(new)
    if old and old.get("hub") != url:
        from . import hubcli
        hubcli._revoke_quietly(old, config, user_agent)
    out.write("ok: flagman-hub %s runs at %s (data in %s)\n" % (version, url, p.data))
    out.write("web: fm hub open\n")
    return 0
