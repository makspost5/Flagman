"""The plugin's settings (tasks_dir, lang, watch_files, auto_graph, auto_graph_min).

Claude Code asks for them when the plugin is enabled and hands them to the hooks as
CLAUDE_PLUGIN_OPTION_*. Other agents have no such place, so `fm config` keeps them in
~/.flagman.json. A setting given by the host wins over the file.

Not in ~/.flagman: that folder holds the hub token and is closed to others, and an agent's
sandbox on Windows counts as others.
"""
from __future__ import annotations

import json
import os
from pathlib import Path

KEYS = ("tasks_dir", "lang", "watch_files", "auto_graph", "auto_graph_min")
DEFAULTS = {"tasks_dir": "", "lang": "en", "watch_files": "status.md,plan.md",
            "auto_graph": "ask", "auto_graph_min": "6"}
ENV = "CLAUDE_PLUGIN_OPTION_"
UNFILLED = "${user_config."  # a placeholder the host left as it is


def path() -> Path:
    return Path.home() / ".flagman.json"


def clean(value) -> str:
    """The value, or "" when it is not set or is a placeholder nobody filled in."""
    text = value.strip() if isinstance(value, str) else ""
    return "" if text.startswith(UNFILLED) else text


def load() -> dict:
    """The file's settings; {} when it is missing. ValueError when it is damaged."""
    try:
        text = path().read_text(encoding="utf-8-sig")
    except OSError:
        return {}
    data = json.loads(text)
    if not isinstance(data, dict):
        raise ValueError("not a JSON object")
    return {k: str(data[k]) for k in KEYS
            if isinstance(data.get(k), (str, int)) and not isinstance(data.get(k), bool)}


def save(data: dict) -> None:
    """Replace the file in one step, so a reader never sees half of it. Raises OSError."""
    tmp = path().with_name("%s.tmp-%d" % (path().name, os.getpid()))
    try:
        with open(tmp, "w", encoding="utf-8", newline="\n") as fh:
            fh.write(json.dumps(data, ensure_ascii=False, indent=2, sort_keys=True) + "\n")
        os.replace(str(tmp), str(path()))
    finally:
        try:
            tmp.unlink()
        except OSError:
            pass


def lookup(key: str) -> tuple[str, str]:
    """(value, where it is from): "plugin", "file" or, with an empty value, ""."""
    value = clean(os.environ.get(ENV + key.upper()))
    if value:
        return value, "plugin"
    try:
        value = clean(load().get(key))
    except ValueError:  # `fm config` reports a damaged file; everything else goes on without it
        value = ""
    return value, "file" if value else ""


def get(key: str) -> str:
    """The setting as text, "" when it is not set."""
    return lookup(key)[0]
