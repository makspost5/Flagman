"""What fm does inside an agent's sandbox.

Codex runs shell commands in a sandbox that by default can write only to the session's folder
(and the temp folder) and has no network. It marks such commands with environment variables.
A background process started there can die with its command, even when the network is allowed.
Its hooks run outside the sandbox, so in Codex they send changes to the hub, not fm.
"""
from __future__ import annotations

import os

DOCS = "docs/agents.md in the Flagman repository"


def in_codex_hook() -> bool:
    """Codex gives a plugin's hooks its folder under both names, Claude Code only under one."""
    root = os.environ.get("PLUGIN_ROOT")
    return bool(root) and root == os.environ.get("CLAUDE_PLUGIN_ROOT")


def in_codex_command() -> bool:
    """A command the agent runs, in the sandbox or approved to leave it."""
    return not in_codex_hook() and (active() or bool(os.environ.get("CODEX_THREAD_ID")))


def blocked(exc: BaseException | None) -> bool:
    """The error comes from a refused file or connection, which leaving the sandbox would fix."""
    while exc is not None:
        if isinstance(exc, OSError) and not isinstance(exc, FileNotFoundError):
            return True
        exc = exc.__cause__ or exc.__context__
    return False


def active() -> bool:
    """In the sandbox, as far as Codex tells: with the network allowed it does not."""
    return any(os.environ.get(name) for name in ("CODEX_SANDBOX_NETWORK_DISABLED",
                                                 "CODEX_SANDBOX"))


NOT_SENT = ("note: the change is saved. If the graph is on the team hub, Flagman's hooks send it "
            "there when this turn ends; they must be trusted (/hooks)\n")
HIDDEN = ("hub: not readable in this sandbox; for the link and people's notes run this command "
          "with approval to leave the sandbox")
HUB_HINT = ("hint: this command needs the network or files in your home folder, which the "
            "agent's sandbox blocks by default. Run it again with approval to leave the sandbox: "
            "see %s\n" % DOCS)
