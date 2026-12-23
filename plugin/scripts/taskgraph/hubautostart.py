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
pid_file = os.path.join(root, "hub.pid")


def answers():
    with open(conf, encoding="utf-8") as fh:
        addr = [line.partition("=")[2].strip() for line in fh if line.startswith("FLAGMAN_HUB_ADDR=")][0]
    host, _, port = addr.rpartition(":")
    try:
        socket.create_connection((host, int(port)), 2).close()
    except OSError:
        return False
    return True


def read_pid():
    try:
        with open(pid_file, encoding="ascii") as fh:
            return fh.read()
    except OSError:
        return ""


if os.path.isfile(conf) and not answers():
    env = {k: v for k, v in os.environ.items() if not k.upper().startswith("FLAGMAN_HUB_")}
    env["FLAGMAN_HUB_CONFIG"] = conf
    with open(os.path.join(root, "hub.log"), "ab") as log:
        # DETACHED_PROCESS, CREATE_NEW_PROCESS_GROUP, CREATE_NO_WINDOW
        hub = subprocess.Popen([os.path.join(root, "bin", "flagman-hub.exe"), "serve"], cwd=root, env=env,
                               stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT,
                               creationflags=0x8 | 0x200 | 0x8000000)
    before, mine = read_pid(), "%d\\n" % hub.pid
    with open(pid_file, "w", encoding="ascii") as fh:
        fh.write(mine)
    try:
        hub.wait(5)
    except subprocess.TimeoutExpired:
        pass  # it runs
    else:  # fm started a hub meanwhile and that one has the port
        if read_pid() == mine and before:
            with open(pid_file, "w", encoding="ascii") as fh:
                fh.write(before)
        elif read_pid() == mine:
            os.remove(pid_file)
'''

# The same for macOS and Linux, run by /bin/sh. exec keeps the process: hub.pid is the hub's, and
# launchd and systemd stop the hub itself.
SHELL_LAUNCHER = r'''#!/bin/sh
# Written by "fm hub autostart on": starts the local Flagman hub when you log in.
# To turn it off: fm hub autostart off
cd "$(dirname "$0")" || exit 1
# a hub that fm started a moment ago is left alone
old=$(cat hub.pid 2>/dev/null)
case "$(ps -p "${old:-0}" -o comm= 2>/dev/null)" in *flagman-hub*) exit 0 ;; esac
# hub.env alone sets the hub up: a FLAGMAN_HUB_* variable of yours would win over it
for name in $(env | sed -n 's/^\(FLAGMAN_HUB_[A-Za-z0-9_]*\)=.*/\1/p'); do unset "$name"; done
FLAGMAN_HUB_CONFIG="$(pwd)/hub.env"
export FLAGMAN_HUB_CONFIG
echo $$ > hub.pid
exec bin/flagman-hub serve >> hub.log 2>&1
'''

# where the person turns a startup entry off and on without fm
SETTINGS = {"windows": "Settings > Apps > Startup",
            "darwin": "System Settings > General > Login Items",
            "linux": "systemctl --user enable %s" % UNIT}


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
            _unlink(_shell_launcher(p))
            return _unlink(_mac_plist())
        if system == "linux":
            _unlink(_shell_launcher(p))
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
            return _mac_state(p)
        if system == "linux":
            return _linux_state(p)
    except OSError:
        pass
    return "off"


def settings() -> str:
    """Where a "blocked" entry is turned on again."""
    return SETTINGS.get(_system(), "the system's settings")


def _unlink(path: Path) -> bool:
    try:
        path.unlink()
    except FileNotFoundError:
        return False
    return True


def _shell_launcher(p) -> Path:
    return p.root / "autostart.sh"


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
    if "\\windowsapps\\" in sys.base_prefix.lower():
        # Windows gives a packaged app a registry of its own: the entry would look set to fm,
        # and nothing would start at login
        raise HubFailure("cannot set the hub to start at login: programs run by Python from the Microsoft "
                         "Store cannot add startup entries; install Python from python.org")
    exe = _pythonw()
    if exe is None:
        raise HubFailure("cannot set the hub to start at login: there is no pythonw.exe next to %s"
                         % sys.executable)
    # -I: nothing from the environment or the launcher's folder is imported
    command = '"%s" -I "%s"' % (exe, _launcher(p))
    if len(command) > 260:
        raise HubFailure("cannot set the hub to start at login: Windows runs commands of up to 260 "
                         "characters there, and this one is longer: %s" % command)
    _launcher(p).write_text(LAUNCHER, encoding="utf-8")
    with winreg.CreateKey(winreg.HKEY_CURRENT_USER, RUN_KEY) as key:
        winreg.SetValueEx(key, NAME, 0, winreg.REG_SZ, command)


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
    _shell_launcher(p).write_bytes(SHELL_LAUNCHER.encode("utf-8"))
    path = _mac_plist()
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(plistlib.dumps({
        "Label": LABEL, "ProgramArguments": ["/bin/sh", str(_shell_launcher(p))], "RunAtLoad": True}))


def _launchctl_disabled() -> str:
    """launchd's list of the agents the person turned off, "" when it does not say."""
    try:
        res = subprocess.run(["launchctl", "print-disabled", "gui/%d" % os.getuid()], stdin=subprocess.DEVNULL,
                             stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=10)
    except (OSError, subprocess.SubprocessError):
        return ""
    return res.stdout.decode("utf-8", "replace")


def _mac_state(p) -> str:
    if not _mac_plist().is_file():
        return "off"
    if not (p.bin.is_file() and _shell_launcher(p).is_file()):
        return "broken"
    # "label" => disabled; older systems write => true
    off = re.search(r'"%s"\s*=>\s*(disabled|true)\b' % re.escape(LABEL), _launchctl_disabled())
    return "blocked" if off else "on"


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
    new = not unit.is_file()
    _shell_launcher(p).write_bytes(SHELL_LAUNCHER.encode("utf-8"))
    unit.parent.mkdir(parents=True, exist_ok=True)
    unit.write_text("# Written by fm hub autostart on; to turn it off: fm hub autostart off\n"
                    "[Unit]\nDescription=Flagman local hub\n\n"
                    "[Service]\nExecStart=/bin/sh %s\n"
                    # a browser the hub opened outlives it, and does not take it along
                    "KillMode=process\nOOMPolicy=continue\n\n"
                    "[Install]\nWantedBy=default.target\n" % _quote(str(_shell_launcher(p))), encoding="utf-8")
    try:
        _systemctl("enable", UNIT)
    except HubFailure:
        if new:  # one that worked before still does
            _unlink(unit)
            _unlink(_shell_launcher(p))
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
    return "on" if p.bin.is_file() and _shell_launcher(p).is_file() else "broken"
