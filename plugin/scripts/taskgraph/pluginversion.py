"""Is this session running an older copy of the plugin than the one installed?

Claude Code keeps each installed version in its own folder (.../flagman/<version>) and a
session keeps the folder it started with: after an update, sessions opened before it go on
running the old hooks and the old fm until they are restarted. Old copies may lack fixes
the hub relies on (2.0 does not survive the hub's refresh token rotation), so fm says so.

Only the folder layout is read: <root> named after its own version, next to the others.
A checkout (plugin/) or any other layout is never "stale".
"""
from __future__ import annotations

import json
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent.parent
_VERSION = re.compile(r"^(\d{1,4})\.(\d{1,4})\.(\d{1,4})$")
_MAX_SIBLINGS = 64


def _version(root: Path) -> tuple | None:
    try:
        with open(root / ".claude-plugin" / "plugin.json", encoding="utf-8") as fh:
            value = json.load(fh).get("version")
    except (OSError, ValueError, AttributeError):
        return None
    m = _VERSION.match(value) if isinstance(value, str) else None
    return tuple(int(p) for p in m.groups()) if m else None


def _text(version: tuple) -> str:
    return "%d.%d.%d" % version


def newer_installed(root: Path | None = None) -> tuple[str, str] | None:
    """(this version, the newest installed) when a newer copy sits next to this one,
    else None. Never raises."""
    root = ROOT if root is None else Path(root)
    try:
        own = _version(root)
        if own is None or root.name != _text(own):
            return None
        best = own
        for n, sibling in enumerate(root.parent.iterdir()):
            if n >= _MAX_SIBLINGS:
                break
            if sibling == root or not _VERSION.match(sibling.name):
                continue
            other = _version(sibling)
            # a folder whose name is not its own version is something else
            if other is not None and sibling.name == _text(other) and other > best:
                best = other
        return (_text(own), _text(best)) if best > own else None
    except OSError:
        return None


def restart_hint(found: tuple[str, str]) -> str:
    return ("this session runs Flagman %s, but %s is installed; its hooks and fm stay on %s "
            "until the session restarts (/exit, then claude --resume)" % (found[0], found[1],
                                                                          found[0]))
