"""The `fm hub` commands in the code blocks and inline code of the README and docs/hub/guide.md
name real subcommands, and every flag they use is one some hub command takes."""
from __future__ import annotations

import re
import unittest
from pathlib import Path

from tests import helpers  # noqa: F401  (puts plugin/scripts on sys.path)
from taskgraph import hubcli

ROOT = Path(__file__).resolve().parent.parent
SCRIPTS = ROOT / "plugin" / "scripts" / "taskgraph"
DOCS = [ROOT / "README.md", ROOT / "docs" / "hub" / "guide.md"]


def hub_commands(text: str) -> list[str]:
    """Every `fm hub ...` line in the fenced blocks and inline code of a document."""
    found = []
    for block in re.findall(r"^```[a-z]*\n(.*?)^```", text, flags=re.M | re.S):
        found += [m.group(0) for m in re.finditer(r"fm hub [^\n#]*", block)]
    found += re.findall(r"`!? ?(fm hub [^`]*)`", text)
    return [c.strip() for c in found]


class HubGuideTests(unittest.TestCase):
    def test_documented_hub_commands_exist(self):
        code = "".join(p.read_text(encoding="utf-8") for p in SCRIPTS.glob("hub*.py"))
        flags = set(re.findall(r"[\"'](--[a-z][a-z-]*)[\"']", code))
        for doc in DOCS:
            commands = hub_commands(doc.read_text(encoding="utf-8"))
            self.assertTrue(commands, doc)
            for line in commands:
                words = line.split()
                sub = words[2].split("/")[0] if len(words) > 2 else ""
                self.assertIn(sub, hubcli.COMMANDS, f"{doc.name}: {line}")
                for w in words[3:]:
                    flag = w.strip("[]|,`").split("=")[0]
                    if flag.startswith("--"):
                        self.assertIn(flag, flags, f"{doc.name}: {line}")

    def test_the_readme_links_the_guide(self):
        readme = (ROOT / "README.md").read_text(encoding="utf-8")
        self.assertIn("(docs/hub/guide.md)", readme)
        self.assertIn("(hub/guide.md)", (ROOT / "docs" / "workflow.md").read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
