"""Is this session running an older copy of the plugin than the one installed?

Claude Code keeps each installed version in its own folder (plugins/cache/<marketplace>/
<plugin>/<version>) and a session keeps the folder it started with: after an update,
sessions opened before it go on running the old hooks and the old fm until they are
restarted. Old copies may lack fixes the hub relies on (2.0 does not survive the hub's
refresh token rotation), so fm says so.

What is installed comes from plugins/installed_plugins.json; folders left in the cache are
not "installed" (a person who went back to an older version keeps the newer folder). A copy
that is installed in any scope is never stale. Without that file, or with a shape this code
does not know, nothing is said; so a checkout (plugin/) or Codex is never "stale".
"""
from __future__ import annotations

import json
import os
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent.parent
_VERSION = re.compile(r"^(\d{1,4})\.(\d{1,4})\.(\d{1,4})$")
_MAX_REGISTRY = 4 * 1024 * 1024


def _parse(value) -> tuple | None:
    m = _VERSION.match(value) if isinstance(value, str) else None
    return tuple(int(p) for p in m.groups()) if m else None


def _text(version: tuple) -> str:
    return "%d.%d.%d" % version


def _norm(path) -> str:
    return os.path.normcase(os.path.realpath(str(path)))


def _same(a, b) -> bool:
    return _norm(a) == _norm(b)


def _installed(registry: Path) -> list:
    """installPath values of every installed plugin, or [] when the file is missing or
    unknown."""
    try:
        if registry.stat().st_size > _MAX_REGISTRY:
            return []
        with open(registry, encoding="utf-8") as fh:
            data = json.load(fh)
    except (OSError, ValueError):
        return []
    plugins = data.get("plugins") if isinstance(data, dict) else None
    if not isinstance(plugins, dict):
        return []
    paths = []
    for entries in plugins.values():
        for entry in entries if isinstance(entries, list) else []:
            path = entry.get("installPath") if isinstance(entry, dict) else None
            if isinstance(path, str) and path:
                paths.append(Path(path))
    return paths


def newer_installed(root: Path | None = None) -> tuple[str, str] | None:
    """(this version, the newest installed one) when this copy is not installed and a newer
    copy of the same plugin is, else None. Never raises."""
    root = ROOT if root is None else Path(root)
    try:
        own = _parse(root.name)
        if own is None or len(root.parents) < 4:
            return None
        newest = None
        for path in _installed(root.parents[3] / "installed_plugins.json"):
            if _same(path, root):
                return None  # installed (in some scope): the person chose this one
            version = _parse(path.name)
            if version is not None and _same(path.parent, root.parent) and \
                    (newest is None or version > newest):
                newest = version
        return (_text(own), _text(newest)) if newest is not None and newest > own else None
    except (OSError, ValueError):
        return None


def restart_hint(found: tuple[str, str]) -> str:
    return ("this session runs Flagman %s, but %s is installed; its hooks and fm stay on %s "
            "until the session restarts (/exit, then claude --resume)" % (found[0], found[1],
                                                                          found[0]))
