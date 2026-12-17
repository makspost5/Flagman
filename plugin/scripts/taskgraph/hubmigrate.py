"""`fm hub migrate`: publish every local graph found under some folders, the ones the hub
does not have yet, in one go (moving a machine from Flagman 1.0 to 2.0)."""
from __future__ import annotations

import os
import stat
from pathlib import Path

from .store import FILE

MAX_DEPTH = 8  # folders below each root
JUNCTION = 0xA0000003  # IO_REPARSE_TAG_MOUNT_POINT; OneDrive folders carry other tags
SKIP = {".git", "node_modules", "venv", ".venv", "__pycache__"}


def _walk_into(parent: str, name: str) -> bool:
    if name in SKIP or (name.startswith(".") and name != ".tasks"):
        return False
    try:
        st = os.lstat(os.path.join(parent, name))
    except OSError:
        return False
    # a symlink or a junction may lead anywhere, even outside the root: not followed
    return not (stat.S_ISLNK(st.st_mode) or getattr(st, "st_reparse_tag", 0) == JUNCTION)


def find_graphs(roots: list[Path]) -> list[Path]:
    """Graph folders (holding taskgraph.js) under `roots`, nested ones too: resolved, each
    once, sorted by path without regard to case."""
    found: dict[str, Path] = {}
    for root in roots:
        top = Path(root).resolve()
        base = len(top.parts)
        for here, dirs, files in os.walk(str(top), followlinks=False):
            if FILE in files:
                path = Path(here).resolve()
                found.setdefault(os.path.normcase(str(path)), path)
            if len(Path(here).parts) - base >= MAX_DEPTH:
                dirs[:] = []
                continue
            dirs[:] = [d for d in dirs if _walk_into(here, d)]
    return sorted(found.values(), key=lambda p: str(p).lower())
