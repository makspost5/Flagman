"""Starting the local hub when the person logs in to the computer (docs/hub/local.md).

Only what the person can do without admin rights, in the place their system has for it: the
Run key on Windows, a LaunchAgent on macOS, a systemd user service on Linux. Nothing here
decides anything: hublocal turns it on after the person said yes.

enable, disable and state take hublocal.Paths.
"""
from __future__ import annotations

import os
import plistlib
import re
import subprocess
import sys
from pathlib import Path

from .hubclient import HubFailure

NAME = "FlagmanHub"
RUN_KEY = r"Software\Microsoft\Windows\CurrentVersion\Run"
APPROVED_KEY = r"Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run"
LABEL = "io.github.makspost5.flagman-hub"
UNIT = "flagman-hub.service"

# The hub is a console program: started from the Run key it would sit in a console window. So
# Windows starts this file with pythonw, which has none. It imports nothing of the plugin,
# whose folder changes with every version, and starts the hub as hublocal._spawn does.
LAUNCHER = '''\
# Written by "fm hub autostart on": starts the local Flagman hub when you log in to Windows.
# To turn it off: fm hub autostart off
import os
import socket
import subprocess

root = os.path.dirname(os.path.abspath(__file__))
conf = os.path.join(root, "hub.env")


def answers():
    with open(conf, encoding="utf-8") as fh:
        addr = [line.partition("=")[2].strip() for line in fh if line.startswith("FLAGMAN_HUB_ADDR=")][0]
    host, _, port = addr.rpartition(":")
    try:
        socket.create_connection((host, int(port)), 2).close()
    except OSError:
        return False
    return True


if os.path.isfile(conf) and not answers():
    env = {k: v for k, v in os.environ.items() if not k.upper().startswith("FLAGMAN_HUB_")}
    env["FLAGMAN_HUB_CONFIG"] = conf
    with open(os.path.join(root, "hub.log"), "ab") as log:
        # DETACHED_PROCESS, CREATE_NEW_PROCESS_GROUP, CREATE_NO_WINDOW
        hub = subprocess.Popen([os.path.join(root, "bin", "flagman-hub.exe"), "serve"], cwd=root, env=env,
                               stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT,
                               creationflags=0x8 | 0x200 | 0x8000000)
    with open(os.path.join(root, "hub.pid"), "w", encoding="ascii") as fh:
        fh.write("%d\\n" % hub.pid)
'''


def _system() -> str:
    return {"win32": "windows"}.get(sys.platform, sys.platform)


def enable(p) -> None:
    """Start the hub of p at every login from now on. HubFailure: this system cannot."""
    system = _system()
    try:
        if system == "windows":
            _win_enable(p)
        elif system == "darwin":
            _mac_enable(p)
        elif system == "linux":
            _linux_enable(p)
        else:
            raise HubFailure("fm cannot start the hub at login on this system (%s)" % system)
    except OSError as exc:
        raise HubFailure("cannot set the hub to start at login: %s" % exc) from None


def disable(p) -> bool:
    """Stop starting it at login. False: it was not set to."""
    system = _system()
    try:
        if system == "windows":
            return _win_disable(p)
        if system == "darwin":
            return _unlink(_mac_plist())
        if system == "linux":
            return _linux_disable()
    except OSError as exc:
        raise HubFailure("cannot stop the hub from starting at login: %s" % exc) from None
    return False


def state(p) -> str:
    """"on"; "off"; "blocked": set, but turned off in the system's own settings; "broken": set,
    but what it starts is gone."""
    system = _system()
    try:
        if system == "windows":
            return _win_state()
        if system == "darwin":
            return ("on" if p.bin.is_file() else "broken") if _mac_plist().is_file() else "off"
        if system == "linux":
            return _linux_state(p)
    except OSError:
        pass
    return "off"


def _unlink(path: Path) -> bool:
    try:
        path.unlink()
    except FileNotFoundError:
        return False
    return True


# ---------------------------------------------------------------- Windows


def _launcher(p) -> Path:
    return p.root / "autostart.pyw"


def _pythonw() -> Path | None:
    """pythonw.exe of the installed Python, not of a virtual environment that may go away."""
    for folder in (sys.base_prefix, os.path.dirname(getattr(sys, "_base_executable", None) or sys.executable)):
        exe = Path(folder) / "pythonw.exe"
        if exe.is_file():
            return exe
    return None


def _win_enable(p) -> None:
    import winreg
    exe = _pythonw()
    if exe is None:
        raise HubFailure("cannot set the hub to start at login: there is no pythonw.exe next to %s"
                         % sys.executable)
    _launcher(p).write_text(LAUNCHER, encoding="utf-8")
    # -I: nothing from the environment or the launcher's folder is imported
    with winreg.CreateKey(winreg.HKEY_CURRENT_USER, RUN_KEY) as key:
        winreg.SetValueEx(key, NAME, 0, winreg.REG_SZ, '"%s" -I "%s"' % (exe, _launcher(p)))


def _win_disable(p) -> bool:
    import winreg
    _unlink(_launcher(p))
    try:
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, RUN_KEY, 0, winreg.KEY_SET_VALUE) as key:
            winreg.DeleteValue(key, NAME)
    except FileNotFoundError:
        return False
    return True


def _win_value(key_name: str):
    import winreg
    try:
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, key_name) as key:
            return winreg.QueryValueEx(key, NAME)[0]
    except FileNotFoundError:
        return None


def _win_state() -> str:
    command = _win_value(RUN_KEY)
    if command is None:
        return "off"
    files = re.match(r'^"([^"]+)" -I "([^"]+)"$', str(command))
    if not files or not all(os.path.isfile(f) for f in files.groups()):
        return "broken"
    # Task Manager and Settings > Apps > Startup keep the entry and note here that it is off
    # (an odd first byte)
    approved = _win_value(APPROVED_KEY)
    return "blocked" if isinstance(approved, bytes) and approved and approved[0] & 1 else "on"


# ---------------------------------------------------------------- macOS


def _mac_plist() -> Path:
    return Path.home() / "Library" / "LaunchAgents" / (LABEL + ".plist")


def _mac_enable(p) -> None:
    # launchd reads the folder at login. No KeepAlive: fm hub stop must stop the hub.
    path = _mac_plist()
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(plistlib.dumps({
        "Label": LABEL,
        "ProgramArguments": [str(p.bin), "serve"],
        "EnvironmentVariables": {"FLAGMAN_HUB_CONFIG": str(p.env)},
        "WorkingDirectory": str(p.root),
        "RunAtLoad": True,
        "StandardOutPath": str(p.log),
        "StandardErrorPath": str(p.log),
    }))


# ---------------------------------------------------------------- Linux


def _units() -> Path:
    return Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config") / "systemd" / "user"


def _quote(text: str) -> str:
    """One word of a systemd unit file."""
    for char, escaped in (("\\", "\\\\"), ('"', '\\"'), ("%", "%%")):
        text = text.replace(char, escaped)
    return '"%s"' % text


def _systemctl(*args: str) -> None:
    try:
        res = subprocess.run(["systemctl", "--user", *args], stdin=subprocess.DEVNULL,
                             stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, timeout=30)
    except (OSError, subprocess.SubprocessError):
        raise HubFailure("this system has no systemd user services; start the hub with fm hub start "
                         "from what your desktop runs at login") from None
    if res.returncode != 0:
        raise HubFailure("systemctl --user %s: %s"
                         % (" ".join(args), res.stderr.decode("utf-8", "replace").strip() or "failed"))


def _linux_enable(p) -> None:
    unit = _units() / UNIT
    unit.parent.mkdir(parents=True, exist_ok=True)
    unit.write_text("# Written by fm hub autostart on; to turn it off: fm hub autostart off\n"
                    "[Unit]\nDescription=Flagman local hub\n\n"
                    "[Service]\nExecStart=%s serve\nEnvironment=%s\n\n"
                    "[Install]\nWantedBy=default.target\n"
                    % (_quote(str(p.bin)), _quote("FLAGMAN_HUB_CONFIG=%s" % p.env)), encoding="utf-8")
    try:
        _systemctl("enable", UNIT)
    except HubFailure:
        _unlink(unit)
        raise


def _linux_disable() -> bool:
    unit = _units() / UNIT
    if not unit.is_file():
        return False
    try:
        _systemctl("disable", UNIT)
    except HubFailure:
        _unlink(unit.parent / "default.target.wants" / UNIT)
    return _unlink(unit)


def _linux_state(p) -> str:
    unit = _units() / UNIT
    if not unit.is_file():
        return "off"
    if not os.path.lexists(str(unit.parent / "default.target.wants" / UNIT)):
        return "blocked"
    return "on" if p.bin.is_file() else "broken"
