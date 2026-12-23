"""The local hub: a Flagman hub for one person on their own machine (docs/hub/local.md).

`fm hub install --local` downloads the hub binary of the plugin's version from the GitHub
release, checks the release's signature (hubverify), and runs it from ~/.flagman/hub in the
local mode: on 127.0.0.1 only, its owner signed in with the key file the hub keeps in its data
directory. `fm hub start | stop | open | uninstall` manage it, and fm starts it when it needs
the hub and finds it stopped. After the person said yes it also starts when they log in to the
computer (`fm hub autostart`, hubautostart).
"""
from __future__ import annotations

import http.client
import io
import json
import os
import platform
import socket
import subprocess
import sys
import tarfile
import time
import urllib.error
import urllib.request
import zipfile
from pathlib import Path

from . import hubautostart, hubclient, hubhome, hubverify
from .hubclient import HubFailure

DEFAULT_PORT = 8780
PORT_TRIES = 20
RELEASES = "https://github.com/makspost5/Flagman/releases/download/v%s/%s"
MAX_DOWNLOAD = 200 * 1024 * 1024
PLUGIN_JSON = Path(__file__).resolve().parents[2] / ".claude-plugin" / "plugin.json"
SUPPORTED = ("windows_amd64", "linux_amd64", "linux_arm64", "darwin_arm64")
KEY_FILE = "local-owner.key"
RUN_WAIT = 600  # seconds for flagman-hub backup or restore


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
    except (urllib.error.URLError, OSError, ValueError, http.client.HTTPException):
        return False  # HTTPException: not a hub, e.g. a connection to itself on a free port


_sleep = time.sleep  # tests replace these two
_now = time.monotonic
READY_WAIT = 15.0  # seconds for a started hub to answer /readyz
RACE_WAIT = 2.0  # seconds for another start of the hub, which took the port first, to answer
STOP_WAIT = 10.0  # seconds for a hub to exit after /api/v1/local/shutdown


def _hub_env(p: Paths) -> dict:
    """The environment for the local hub: hub.env alone sets it up, so no FLAGMAN_HUB_*
    variable of the person's (they win over the config file) reaches it."""
    env = {k: v for k, v in os.environ.items() if not k.upper().startswith("FLAGMAN_HUB_")}
    env["FLAGMAN_HUB_CONFIG"] = str(p.env)
    return env


def _spawn(p: Paths):
    """Start the hub detached from fm, its console and its job, as hubstate.spawn does."""
    env = _hub_env(p)
    log = open(str(p.log), "ab")
    common = dict(stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT, close_fds=True,
                  cwd=str(p.root), env=env)
    try:
        if os.name == "nt":
            flags = (getattr(subprocess, "DETACHED_PROCESS", 0x8)
                     | getattr(subprocess, "CREATE_NEW_PROCESS_GROUP", 0x200)
                     | getattr(subprocess, "CREATE_NO_WINDOW", 0x8000000))
            breakaway = getattr(subprocess, "CREATE_BREAKAWAY_FROM_JOB", 0x1000000)
            try:  # out of the job, so that closing the agent's terminal does not stop the hub
                return subprocess.Popen([str(p.bin), "serve"], creationflags=flags | breakaway, **common)
            except OSError:
                return subprocess.Popen([str(p.bin), "serve"], creationflags=flags, **common)
        return subprocess.Popen([str(p.bin), "serve"], start_new_session=True, **common)
    finally:
        log.close()


def _log_tail(p: Paths, lines: int = 5) -> str:
    try:
        text = p.log.read_text(encoding="utf-8", errors="replace")
    except OSError:
        return ""
    return " | ".join(line.strip() for line in text.splitlines()[-lines:] if line.strip())


def _no_sandbox(what: str) -> None:
    from . import sandbox
    if sandbox.in_codex_command():
        raise HubFailure("%s starts the hub, a program that must outlive the command, and Codex "
                         "ends what its commands start: run it in your own terminal" % what)


def start_hub(p: Paths) -> str:
    """Start the local hub unless it runs; wait until it answers. Returns its URL."""
    url = hub_url(p)
    if not url or not p.bin.exists():
        raise HubFailure("no local hub is installed; run: fm hub install --local")
    if is_running(p):
        return url
    _no_sandbox("fm hub start")
    before = _pid(p)
    deadline = _now() + READY_WAIT
    proc = ended = None
    while True:
        # the autostart may have started the hub a moment ago: wait for that one
        if proc is None and not (before and _pid_alive(before) and _is_hub_process(before, p)):
            proc = _spawn(p)
            p.pid.write_text("%d\n" % proc.pid, encoding="ascii")
        gone = proc is not None and proc.poll() is not None
        if is_running(p):
            if gone and before and _pid(p) == proc.pid:  # the autostart was first: its hub.pid again
                p.pid.write_text("%d\n" % before, encoding="ascii")
            return url
        if gone and ended is None:
            ended = _now()
        if ended is not None and _now() - ended >= RACE_WAIT:
            raise HubFailure("the hub stopped right after it started: %s (log: %s)"
                             % (_log_tail(p) or "no output", p.log))
        if _now() > deadline:
            raise HubFailure("the hub did not answer at %s within %g s (log: %s)" % (url, READY_WAIT, p.log))
        _sleep(0.2)


def _pid(p: Paths) -> int | None:
    try:
        text = p.pid.read_text(encoding="ascii").strip()
    except OSError:
        return None
    return int(text) if text.isdigit() else None


def _pid_alive(pid: int) -> bool:
    if os.name == "nt":
        import ctypes
        k32 = ctypes.windll.kernel32
        handle = k32.OpenProcess(0x1000, False, pid)  # PROCESS_QUERY_LIMITED_INFORMATION
        if not handle:
            return False
        try:
            code = ctypes.c_ulong()
            return bool(k32.GetExitCodeProcess(handle, ctypes.byref(code))) and code.value == 259
        finally:
            k32.CloseHandle(handle)
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    return True


def _exe_of(pid: int) -> str | None:
    """The full path of the program process pid runs, or None."""
    try:
        if os.name == "nt":
            import ctypes
            from ctypes import wintypes
            k32 = ctypes.windll.kernel32
            handle = k32.OpenProcess(0x1000, False, pid)  # PROCESS_QUERY_LIMITED_INFORMATION
            if not handle:
                return None
            try:
                buf = ctypes.create_unicode_buffer(32768)
                size = wintypes.DWORD(len(buf))
                if not k32.QueryFullProcessImageNameW(handle, 0, buf, ctypes.byref(size)):
                    return None
                return buf.value
            finally:
                k32.CloseHandle(handle)
        if os.path.exists("/proc/%d/exe" % pid):
            return os.readlink("/proc/%d/exe" % pid)
        if sys.platform == "darwin":
            try:
                import ctypes
                libsystem = ctypes.CDLL("/usr/lib/libSystem.B.dylib")
                buf = ctypes.create_string_buffer(4096)  # PROC_PIDPATHINFO_MAXSIZE
                if libsystem.proc_pidpath(ctypes.c_int(pid), buf, ctypes.c_uint32(len(buf))) > 0:
                    return os.fsdecode(buf.value)
            except (OSError, AttributeError):
                pass  # fall back to ps
        out = subprocess.run(["ps", "-p", str(pid), "-o", "comm="], stdout=subprocess.PIPE,
                             stderr=subprocess.DEVNULL, timeout=10).stdout  # fallback
        return out.decode("utf-8", "replace").strip() or None
    except (OSError, subprocess.SubprocessError, AttributeError):
        return None


def _same_file(a: str, b: Path) -> bool:
    try:
        return os.path.samefile(a, str(b))
    except OSError:
        return os.path.normcase(os.path.abspath(a)) == os.path.normcase(os.path.abspath(str(b)))


def _is_hub_process(pid: int, p: Paths | None = None) -> bool:
    """Whether pid runs this machine's local hub binary (p.bin), so that fm never kills
    another program, or another flagman-hub, that took over the number."""
    exe = _exe_of(pid)
    return bool(exe) and _same_file(exe, (p or paths()).bin)


def _other_process(pid: int, p: Paths) -> bool:
    """pid now runs a program other than our binary (the number was reused). An unreadable
    path does not count: the hub may still be running."""
    exe = _exe_of(pid)
    return exe is not None and not _same_file(exe, p.bin)


def _kill(pid: int) -> None:
    import signal
    try:
        os.kill(pid, signal.SIGTERM)  # on Windows: TerminateProcess
    except OSError:
        pass  # gone already, or not ours to end; the caller checks again


def _key(p: Paths) -> str:
    try:
        return (p.data / KEY_FILE).read_text(encoding="ascii").strip()
    except OSError as exc:
        raise HubFailure("cannot read the local hub's key %s: %s" % (p.data / KEY_FILE, exc)) from None


def _local_request(p: Paths, path: str, user_agent: str = "flagman-fm") -> dict:
    url = hub_url(p)
    client = hubclient.Client(url, timeout=10, user_agent=user_agent, direct=True)
    _, body, _ = client.request("POST", path, headers={"Authorization": "Local " + _key(p)})
    return body or {}


def stop_hub(p: Paths, err=None) -> bool:
    """Stop the local hub: the clean way through /api/v1/local/shutdown, then, if it does not
    exit, by its process id (only if that process is flagman-hub). False: it was not running."""
    pid = _pid(p)
    if not is_running(p) and not (pid and _pid_alive(pid) and _is_hub_process(pid, p)):
        _forget_pid(p)
        return False
    try:
        _local_request(p, "/api/v1/local/shutdown")
    except HubFailure:
        pass  # the wait below decides
    deadline = _now() + STOP_WAIT
    while _now() <= deadline:
        if not is_running(p) and not (pid and _pid_alive(pid) and not _other_process(pid, p)):
            _forget_pid(p)
            return True
        _sleep(0.2)
    if pid and _is_hub_process(pid, p):
        _kill(pid)
        _forget_pid(p)
        if err is not None:
            err.write("warning: the hub did not stop in %g s; it was ended (pid %d)\n" % (STOP_WAIT, pid))
        return True
    raise HubFailure("the hub at %s did not stop in %g s and process %s is not flagman-hub; stop it "
                     "yourself" % (hub_url(p), STOP_WAIT, pid if pid else "(unknown)"))


def _forget_pid(p: Paths) -> None:
    try:
        p.pid.unlink()
    except OSError:
        pass


def login_by_key(url: str, user_agent: str) -> None:
    """Sign fm in to the local hub with the owner's key, in place of the device flow."""
    p = paths()
    body = _local_request(p, "/api/v1/local/token", user_agent)
    access = hubclient.check_token(body.get("access_token"), "access token")
    refresh = hubclient.check_token(body.get("refresh_token"), "refresh token")
    user = hubclient.public_user(body["user"]) if isinstance(body.get("user"), dict) else None
    hubhome.save_credentials(url, user, refresh, access, hubclient.expires_at(body.get("expires_in")))
    from . import hubstate
    hubstate.save_backoff(None)
    try:
        if hubstate.marked():
            hubstate.spawn()
    except Exception:
        pass


def is_local(config: dict | None) -> bool:
    """fm is set up for the local hub of this machine."""
    return bool(config and config.get("local") and config.get("hub") and config["hub"] == hub_url(paths()))


def reviver(config: dict | None):
    """For hubclient.Client(revive=): starts the local hub when fm finds it stopped. None for a
    team hub and inside a command in Codex's sandbox (the hub would die with the command)."""
    if not is_local(config):
        return None
    from . import sandbox
    if sandbox.in_codex_command():
        return None
    return lambda: start_hub(paths())


def _hub_version(p: Paths) -> str | None:
    try:
        _, body, _ = hubclient.Client(hub_url(p), timeout=3, direct=True).request("GET", "/api/v1/info")
    except HubFailure:
        return None
    v = (body or {}).get("hub_version")
    return hubclient.clean(v, 40) if isinstance(v, str) else None


def status_line() -> list:
    """Lines about the local hub for fm hub status; [] when none is installed."""
    p = paths()
    url = hub_url(p)
    if not url or not p.bin.exists():
        return []
    if not is_running(p):
        return ["local hub: stopped (%s, data in %s); fm starts it when it needs it, or: fm hub start"
                % (url, p.data), "  " + autostart_line(p)]
    version = _hub_version(p)
    lines = ["local hub: running at %s, version %s, data in %s" % (url, version or "?", p.data)]
    try:
        plugin = plugin_version()
    except HubFailure:
        plugin = None
    if version and plugin and version != plugin:
        lines.append("  the plugin is %s; update the hub: fm hub install --local" % plugin)
    lines.append("  " + autostart_line(p))
    return lines


def _run_hub(p: Paths, args: list[str]) -> str:
    """flagman-hub ARGS with the hub's settings (backup, restore): what it printed, or
    HubFailure with its error."""
    res = subprocess.run([str(p.bin), *args], env=_hub_env(p), cwd=str(p.root), stdin=subprocess.DEVNULL,
                         stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=RUN_WAIT)
    if res.returncode != 0:
        why = hubclient.clean(res.stderr.decode("utf-8", "replace").strip())
        raise HubFailure(why or "flagman-hub %s ended with code %d" % (args[0], res.returncode))
    return res.stdout.decode("utf-8", "replace")


def backup(p: Paths) -> None:
    """flagman-hub backup into data/backups, before the binary is replaced."""
    try:
        _run_hub(p, ["backup"])
    except HubFailure as exc:
        raise HubFailure("the backup before the update failed, nothing was changed: %s" % exc) from None


# ---------------------------------------------------------------- backup and restore


def _installed(p: Paths) -> str:
    url = hub_url(p)
    if not url or not p.bin.exists():
        raise HubFailure("no local hub is installed; run: fm hub install --local")
    return url


def _print(out, text: str) -> None:
    for line in text.splitlines():
        if line.strip():
            out.write(hubclient.clean(line) + "\n")


def backup_cmd(args: list[str], out) -> int:
    """fm hub backup [PATH]: a copy of the local hub's database, whether the hub runs or not."""
    if len(args) > 1 or (args and args[0].startswith("-")):
        raise Usage("backup takes one PATH: a file to write or an existing folder")
    p = paths()
    _installed(p)
    target = [str(Path(args[0]).expanduser().resolve())] if args else []
    _print(out, _run_hub(p, ["backup", *target]))
    return 0


def _restore_args(args: list[str]) -> tuple:
    """(FILE or None, the --from hub URL or None, --yes)."""
    file, source, yes = None, None, False
    it = iter(args)
    for a in it:
        if a == "--yes":
            yes = True
        elif a == "--from":
            value = next(it, None)
            if value is None:
                raise Usage("--from needs the URL of the hub the graphs were published on")
            try:
                source = hubclient.normalize_url(value)
            except ValueError as exc:
                raise Usage("--from: %s" % exc) from None
        elif a.startswith("-") or file is not None:
            raise Usage("restore takes one FILE, a backup of a hub's database, [--from URL] and --yes")
        else:
            file = a
    if file is None and source is None:
        raise Usage("restore takes one FILE, a backup of a hub's database, [--from URL] and --yes")
    return file, source, yes


def restore(args: list[str], out, err, user_agent: str) -> int:
    """fm hub restore FILE [--from URL]: the local hub's database replaced by FILE, a backup of
    this hub or of another hub of the same person (a Docker hub at URL). Then the graphs of this
    machine that are in it, published here or on URL, are the owner's and fm syncs them with the
    local hub. Without FILE only that last step, to try it again."""
    file, source, yes = _restore_args(args)
    config = hubhome.load_config()
    if not is_local(config):
        hub = (config or {}).get("hub")
        raise HubFailure("fm hub restore puts a backup into the local hub, and fm uses %s; run "
                         "fm hub install --local --switch first" % hubclient.clean(hub) if hub else
                         "no local hub is set up; run: fm hub install --local")
    p = paths()
    url = hub_url(p)
    if file is None:
        _no_sandbox("fm hub restore")
        start_hub(p)
        try:
            creds = hubhome.load_credentials()
        except hubhome.HomeError:
            creds = None
        if not creds or creds.get("hub") != url:
            login_by_key(url, user_agent)
        return _report(*_take_graphs(url, source, user_agent), url, source, out, err)
    src = Path(file).expanduser().resolve()
    if not src.is_file():
        raise HubFailure("no backup at %s" % src)
    _no_sandbox("fm hub restore")
    if not yes:
        if not sys.stdin or not sys.stdin.isatty():
            raise Usage("restore replaces the local hub's database with %s; confirm with --yes" % src)
        if input("Replace the local hub's database with %s? [y/N] " % src).strip().lower() not in ("y", "yes"):
            out.write("ok: nothing was changed\n")
            return 0
    stop_hub(p, err)
    try:
        text = _run_hub(p, ["restore", str(src)])
    except HubFailure as exc:
        try:
            start_hub(p)
        except HubFailure as again:
            err.write("warning: the hub did not start again: %s\n" % again)
        raise HubFailure("the restore failed, the hub keeps its database: %s" % exc) from None
    _print(out, text)
    try:
        start_hub(p)
    except HubFailure as exc:
        kept = [line.rsplit(" kept as ", 1)[1].strip() for line in text.splitlines() if " kept as " in line]
        raise HubFailure("%s. To go back to the database it had: fm hub restore %s"
                         % (exc, hubclient.clean(kept[0]) if kept else
                            str(p.data / "hub.db.before-restore-<time>"))) from None
    login_by_key(url, user_agent)
    return _report(*_take_graphs(url, source, user_agent), url, source, out, err)


def _report(moved: list, gone: list, failed: list, url: str, source, out, err) -> int:
    out.write("ok: %d graph%s of this machine sync%s with %s\n"
              % (len(moved), "" if len(moved) == 1 else "s", "s" if len(moved) == 1 else "", url))
    for entry in gone:
        out.write("  not in the backup: %s (%s)\n" % (entry["folder"], hubclient.clean(entry.get("hub"))))
    if gone:
        out.write("  publish one again if you want it on this hub: fm hub publish TASK\n")
    from . import hubstate
    if source is None and any(e.get("hub") != url for e in hubstate.load_registry()):
        out.write("  graphs this machine published on another hub of yours (a Docker hub) come over "
                  "with: fm hub restore --from URL\n")
    for entry, why in failed:
        err.write("error: %s was not taken over: %s\n" % (entry["folder"], why))
    if failed:
        err.write("try again (the backup is in place already): fm hub restore --from %s\n"
                  % hubclient.clean(source or url))
        return 1
    return 0


class _WebSession:
    """The owner signed in to the local hub's pages, as the browser is by the link of
    fm hub open. Handing a graph over takes an admin on the web: fm's token acts for its person
    but never as an admin, and the owner's key already gives fm that sign-in."""

    def __init__(self, p: Paths, url: str, user_agent: str) -> None:
        self.url, self.user_agent = url, user_agent
        link = _local_request(p, "/api/v1/local/signin-link", user_agent).get("url")
        if not isinstance(link, str) or not link.startswith(url + "/auth/local?"):
            raise HubFailure("the hub gave no sign-in link")
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), hubclient._NoRedirect())
        try:
            with opener.open(urllib.request.Request(link, headers={"User-Agent": user_agent}), timeout=10):
                headers = None  # no redirect: the link did not sign in
        except urllib.error.HTTPError as exc:
            headers = exc.headers if exc.code in (302, 303) else None
            exc.close()
        except (urllib.error.URLError, OSError) as exc:
            raise HubFailure("cannot sign in to the hub's pages: %s" % exc) from None
        except ValueError:  # its text could hold the link's code
            raise HubFailure("cannot sign in to the hub's pages: the sign-in link is not a URL") from None
        self.cookie = None
        for value in (headers.get_all("Set-Cookie") or []) if headers is not None else []:
            pair = value.split(";", 1)[0].strip()
            name, _, cookie = pair.partition("=")
            if (name == "flagman_session" or name.startswith(("flagman_session_", "__Host-flagman_session"))) and cookie:
                self.cookie = pair
        if self.cookie is None:
            raise HubFailure("the hub's sign-in link did not sign fm in to its pages")
        self.client = hubclient.Client(url, timeout=10, user_agent=user_agent, direct=True)

    def post(self, path: str, body: dict | None = None):
        # Origin: the hub takes a web write only from its own pages
        return self.client.request("POST", path, body, headers={"Cookie": self.cookie, "Origin": self.url})

    def close(self) -> None:
        try:
            self.post("/auth/signout")
        except HubFailure:
            pass  # it answers with a redirect to the sign-in page; the session is gone either way


def _take_graphs(url: str, source, user_agent: str) -> tuple:
    """After a restore: every graph of the registry published on this hub or on `source` that
    the restored hub has becomes the owner's (an admin hands it over), points at this hub, and
    its sync state starts over from the hub's. (moved, not found, [(entry, why)]) entries."""
    from . import hubstate, hubsync
    sess = hubsync._session(hubhome.load_config(), user_agent, 10)
    me = ((hubhome.load_credentials() or {}).get("user") or {}).get("login")
    if not isinstance(me, str) or not me:
        raise HubFailure("the local hub did not say who its owner is; run: fm hub login")
    entries = hubstate.load_registry()
    moved, gone, failed, web = [], [], [], None
    try:
        for entry in entries:
            gid = entry.get("id")
            if entry.get("hub") not in (url, source) or not isinstance(gid, str) \
                    or not hubsync.valid_id(gid):
                continue
            try:
                body = sess.request("GET", "/api/v1/graphs/%s" % gid)[1] or {}
                owner = body.get("owner") if isinstance(body.get("owner"), dict) else {}
                if owner.get("login") != me:
                    if web is None:
                        web = _WebSession(paths(), url, user_agent)
                    web.post("/api/v1/graphs/%s/owner" % gid, {"login": me})
            except hubclient.HubError as exc:
                if exc.status == 404:
                    if entry.get("hub") != url:  # fm hub publish then publishes it here
                        entry.update(hub=url, url="%s/g/%s" % (url, gid), problem=None)
                        state = hubstate.load_state(gid)
                        state.update(problem={"code": "gone"}, put=None)
                        hubstate.save_state(gid, state)
                    gone.append(entry)
                else:
                    failed.append((entry, str(exc)))
                continue
            except HubFailure as exc:
                failed.append((entry, str(exc)))
                continue
            entry.update(hub=url, url="%s/g/%s" % (url, gid), problem=None)
            _start_over(gid, body)
            moved.append(entry)
    finally:
        if web is not None:
            web.close()
        hubstate.save_registry(entries)  # what was moved before a failure stays moved
    for entry in moved:
        hubstate.mark(entry["folder"])  # changes made since the backup go up
    if moved:
        hubstate.spawn()
    return moved, gone, failed


def _start_over(gid: str, meta: dict) -> None:
    """The sync state of a graph the restored hub holds: its revision and journal are the
    hub's now. The next sync sends the graph on that revision; the journal entries kept after
    the hub's last one came from the hub before, and the next pull brings what this one has."""
    from . import hubjournal, hubstate
    state = hubstate.load_state(gid)
    rev = meta.get("rev") if isinstance(meta.get("rev"), int) and meta["rev"] >= 0 else 0
    last = meta.get("last_seq") if isinstance(meta.get("last_seq"), int) and meta["last_seq"] >= 0 else 0
    state.update(rev=rev, sent=None, put=None, problem=None)
    if not isinstance(state.get("seq"), int) or state["seq"] > last:
        state["seq"] = last
        kept = [e for e in hubjournal.load_inbox(gid) if e["seq"] <= last]
        path = hubjournal.inbox_path(gid)
        if path.exists():
            hubhome._write_atomic(path, hubjournal._lines(kept), private=True)
    hubstate.save_state(gid, state)
    for path in hubstate.state_dir(gid).glob("reported-*.json"):  # what agent sessions were told
        try:
            seen = hubhome._read_json(path) or {}
        except hubhome.HomeError:
            continue
        if not isinstance(seen.get("seq"), int) or seen["seq"] > last:
            hubstate._write(path, {"seq": last})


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
            "switch": False, "new_key": False, "autostart": None}
    it = iter(args)
    for a in it:
        if a in ("--local", "--switch", "--new-key"):
            opts[a[2:].replace("-", "_")] = True
        elif a in ("--autostart", "--no-autostart"):
            if opts["autostart"] is not None:
                raise Usage("install takes --autostart or --no-autostart once")
            opts["autostart"] = a == "--autostart"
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
        return _install_team(opts["team"], out, err)
    return _install_local(opts, out, err, user_agent)


def _install_team(url: str, out, err) -> int:
    try:
        url = hubclient.normalize_url(url)
    except ValueError as exc:
        raise Usage(str(exc)) from None
    config = dict(hubhome.load_config() or {})
    config["hub"] = url
    config.pop("local", None)
    if _drop_autostart(paths(), config, err):
        out.write("the local hub no longer starts when you log in\n")
    hubhome.save_config(config)
    out.write("ok: fm will use the hub %s\n" % url)
    out.write("sign in (it opens a page for you to confirm): fm hub login %s\n" % url)
    _publish_notice(config, out)
    return 0


def _install_local(opts: dict, out, err, user_agent: str) -> int:
    p = paths()
    config = dict(hubhome.load_config() or {})
    if config.get("hub") and not config.get("local") and not opts["switch"]:
        raise HubFailure("fm is set up for the hub %s; graphs published there stay there. Run "
                         "fm hub install --local --switch to use a local hub instead"
                         % hubclient.clean(config["hub"]))
    _no_sandbox("fm hub install")  # it (re)starts the hub: check before anything is downloaded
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

    old_local = hub_url(p)  # the same hub data, maybe at another port after this install
    running = p.bin.exists() and is_running(p)
    if opts["port"] is not None:
        port = opts["port"] if running and opts["port"] == env_port(p) else pick_port(opts["port"], True)
    elif running and env_port(p):
        port = env_port(p)
    else:
        port = pick_port(env_port(p) or DEFAULT_PORT)
    if running:
        backup(p)
        stop_hub(p, err)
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
        # a port change: the old token lives in the same data, now served at the new address
        target = dict(old, hub=url) if old.get("hub") == old_local else old
        hubcli._revoke_quietly(target, config, user_agent)
    out.write("ok: flagman-hub %s runs at %s (data in %s)\n" % (version, url, p.data))
    out.write("web: fm hub open\n")
    _publish_notice(new, out)
    decide_autostart(opts["autostart"], p, out, err)
    return 0


def _publish_notice(config: dict, out) -> None:
    if hubhome.publish_policy(config) == "auto":
        out.write(hubhome.PUBLISH_AUTO_LINE + "\n")


# ---------------------------------------------------------------- autostart

# config.json "autostart" is the person's decision: true, false, or no key when nobody asked
# them yet. Only their yes turns it on: here in a terminal, by the flag, or by the command.

AUTOSTART = {
    "on": "autostart: on, the hub starts when you log in; to turn it off: fm hub autostart off",
    "off": "autostart: off; to start the hub when you log in: fm hub autostart on",
    "blocked": "autostart: turned off in the system's startup settings; to turn it on: %s",
    "broken": "autostart: broken, what it starts is gone; to set it again: fm hub autostart on",
}


def autostart_line(p: Paths) -> str:
    state = hubautostart.state(p)
    return AUTOSTART[state] % hubautostart.settings() if state == "blocked" else AUTOSTART[state]


def _save_autostart(decision: bool | None) -> None:
    """None: nobody decided. Without a config.json nothing is saved: one would turn the hub on."""
    config = hubhome.load_config()
    if config is None or config.get("autostart") is decision:
        return
    config = {k: v for k, v in config.items() if k != "autostart"}
    if decision is not None:
        config["autostart"] = decision
    hubhome.save_config(config)


def decide_autostart(decision: bool | None, p: Paths, out, err) -> None:
    """After an install: the flag, else what the person decided before, else ask them. Without
    a terminal nothing changes. Never fails the install."""
    try:
        earlier = _decided(p) if decision is None else None
        if earlier is not None:
            decision = earlier
        elif decision is None and sys.stdin and sys.stdin.isatty():
            try:
                answer = input("Start the hub when you log in to this computer? [y/N] ")
                decision = answer.strip().lower() in ("y", "yes")
            except (EOFError, KeyboardInterrupt):  # the hub is installed; this stays open
                out.write("\n")
        # an update does not undo what the person turned off in the system's settings
        if decision and not (earlier and hubautostart.state(p) == "blocked"):
            hubautostart.enable(p)
        elif decision is False:
            hubautostart.disable(p)
        if decision is not None:
            _save_autostart(decision)
    except (HubFailure, hubhome.HomeError) as exc:
        err.write("warning: %s\n" % exc)
    out.write(autostart_line(p) + "\n")


def _decided(p: Paths) -> bool | None:
    """The decision in config.json. A yes whose entry is not on this computer does not count: the
    file came from another one, or the person removed the entry."""
    decision = (hubhome.load_config() or {}).get("autostart")
    if decision is True and hubautostart.state(p) == "off":
        _save_autostart(None)
        return None
    return decision if isinstance(decision, bool) else None


def autostart(args: list[str], out) -> int:
    if args not in ([], ["on"], ["off"]):
        raise Usage("autostart takes on or off")
    p = paths()
    if args == ["on"]:
        if not hub_url(p) or not p.bin.exists():
            raise HubFailure("no local hub is installed; run: fm hub install --local")
        hubautostart.enable(p)
        _save_autostart(True)
        if hubautostart.state(p) != "on":
            raise HubFailure(autostart_line(p))
    elif args == ["off"]:
        hubautostart.disable(p)
        _save_autostart(False)
    out.write(autostart_line(p) + "\n")
    return 0


def _drop_autostart(p: Paths, config: dict, err) -> bool:
    """The local hub goes away or is no longer used: do not start it, and forget the decision
    (in `config`, which the caller saves)."""
    config.pop("autostart", None)
    try:
        return hubautostart.disable(p)
    except HubFailure as exc:
        err.write("warning: %s\n" % exc)
        return False


# ---------------------------------------------------------------- start, stop, open, uninstall


def start(args: list[str], out) -> int:
    if args:
        raise Usage("start takes no arguments")
    p = paths()
    was = is_running(p)
    url = start_hub(p)
    out.write("ok: running at %s\n" % url if was else "ok: started the hub at %s\n" % url)
    return 0


def stop(args: list[str], out, err) -> int:
    if args:
        raise Usage("stop takes no arguments")
    if stop_hub(paths(), err):
        out.write("ok: stopped the local hub\n")
    else:
        out.write("ok: the local hub is not running\n")
    return 0


def open_web(args: list[str], out, user_agent: str) -> int:
    if args not in ([], ["--print"]):
        raise Usage("open takes only --print")
    config = hubhome.load_config()
    if not is_local(config):
        hub = (config or {}).get("hub")
        raise HubFailure("fm hub open signs you in to the local hub, and fm uses %s; open that in "
                         "the browser" % hubclient.clean(hub) if hub else
                         "no local hub is set up; run: fm hub install --local")
    p = paths()
    start_hub(p)
    link = _local_request(p, "/api/v1/local/signin-link", user_agent).get("url")
    if not isinstance(link, str) or not link.startswith(hub_url(p) + "/"):
        raise HubFailure("the hub gave no sign-in link")
    out.write("%s\n(the link works once, for 2 minutes)\n" % link)
    if not args:
        import webbrowser
        webbrowser.open(link)
    return 0


def uninstall(args: list[str], out, err, user_agent: str) -> int:
    purge = "--purge" in args
    yes = "--yes" in args
    if any(a not in ("--purge", "--yes") for a in args):
        raise Usage("uninstall takes --purge and --yes")
    p = paths()
    if purge and not yes:
        if not sys.stdin or not sys.stdin.isatty():
            raise Usage("--purge deletes the hub's data (%s); confirm with --yes" % p.data)
        if input("Delete the local hub's data in %s? [y/N] " % p.data).strip().lower() not in ("y", "yes"):
            out.write("ok: nothing was removed\n")
            return 0
    if p.bin.exists() and hub_url(p):
        stop_hub(p, err)
    config = dict(hubhome.load_config() or {})
    decided = "autostart" in config
    _drop_autostart(p, config, err)
    if decided:
        hubhome.save_config(config)
    if is_local(config) or config.get("local"):
        try:
            creds = hubhome.load_credentials()
        except Exception:
            creds = None
        if creds and creds.get("hub") == config.get("hub"):
            hubhome.delete_credentials()
        config.pop("hub", None)
        config.pop("local", None)
        hubhome.save_config(config)
    for f in (p.bin, p.env, p.pid):
        try:
            f.unlink()
        except FileNotFoundError:
            pass
    if purge:
        import shutil
        shutil.rmtree(str(p.data), ignore_errors=True)
        out.write("ok: removed the local hub and its data\n")
    else:
        out.write("ok: removed the local hub; its data stays in %s (fm hub uninstall --purge removes it)\n"
                  % p.data)
    return 0
