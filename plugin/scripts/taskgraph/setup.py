"""`fm config` and `fm skill`: using Flagman outside Claude Code (docs/agents.md)."""
from __future__ import annotations

from pathlib import Path

from . import autograph, model, settings
from .model import GraphError

PLUGIN = Path(__file__).resolve().parent.parent.parent
SKILL = PLUGIN / "skills" / "graph" / "SKILL.md"
SKILL_NAME = "flagman-graph"  # in a shared skills folder "graph" alone says too little
SOURCES = {"plugin": "set in the plugin's settings", "file": "set", "": "default"}


def _checked(key: str, value: str, cwd: str) -> str:
    if key == "lang" and value not in model.LANGS:
        raise GraphError("lang is one of %s" % ", ".join(model.LANGS))
    if key == "auto_graph" and value not in autograph.MODES:
        raise GraphError("auto_graph is one of %s" % ", ".join(autograph.MODES))
    if key == "auto_graph_min" and not (value.isascii() and value.isdigit() and int(value) >= 2):
        raise GraphError("auto_graph_min is a number, 2 or more")
    if key == "tasks_dir":
        folder = Path(cwd, Path(value).expanduser())
        if not folder.is_dir():
            raise GraphError("tasks_dir: no folder %s" % folder)
        return folder.resolve().as_posix()
    return value


def config(args: list[str], cwd: str, out) -> int:
    """Show the settings, or change those given as KEY=VALUE."""
    try:
        data = settings.load()
    except ValueError as exc:
        raise GraphError("%s is damaged (%s); fix or delete it" % (settings.path(), exc)) from None
    except OSError as exc:
        raise GraphError("cannot read %s: %s" % (settings.path(), exc)) from None
    for arg in args:
        key, sep, value = arg.partition("=")
        if not sep or key not in settings.KEYS:
            raise GraphError("config takes KEY=VALUE; keys: %s" % ", ".join(settings.KEYS))
        value = value.strip()
        if value:
            data[key] = _checked(key, value, cwd)
        else:
            data.pop(key, None)
    if args:
        try:
            settings.save(data)
        except OSError as exc:
            raise GraphError("cannot write %s: %s" % (settings.path(), exc)) from None
    for key in settings.KEYS:
        value, source = settings.lookup(key)
        out.write("%s=%s (%s)\n" % (key, value or settings.DEFAULTS[key], SOURCES[source]))
    return 0


def skill(args: list[str], cwd: str, out) -> int:
    """Write the skill into DIR/flagman-graph for an agent that reads SKILL.md folders but not
    plugins. The text gets this copy's path to fm, so it needs no variables from the agent."""
    if len(args) != 1 or args[0].startswith("-"):
        raise GraphError("skill takes one folder, e.g. fm skill ~/.agents/skills")
    text = SKILL.read_text(encoding="utf-8")
    text = text.replace("\nname: graph\n", "\nname: %s\n" % SKILL_NAME, 1)
    text = text.replace("${CLAUDE_PLUGIN_ROOT}", PLUGIN.as_posix())
    target = Path(cwd, Path(args[0]).expanduser()) / SKILL_NAME / "SKILL.md"
    try:
        target.parent.mkdir(parents=True, exist_ok=True)
        with open(target, "w", encoding="utf-8", newline="\n") as fh:
            fh.write(text)
    except OSError as exc:
        raise GraphError("cannot write %s: %s" % (target, exc)) from None
    out.write("ok: %s\nRun this again after you update Flagman or move its folder.\n" % target)
    return 0
