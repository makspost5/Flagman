"""The eval suite in plugin/evals stays in step with what fm writes.

Each case's scaffold is run, the commands a correct session would run are played with the real
fm, and every grader that reads a file must match the result. A change to the file format or to
fm that would make a correct session fail its eval fails here first, without a model. As in
`claude plugin eval`, each scaffold and its session get a temporary home of their own; the hub
cases link ~/.flagman there to the .flagman-home folder of the workspace.
"""
from __future__ import annotations

import json
import os
import re
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

from tests.helpers import ROOT, find_bash

EVALS = ROOT / "plugin" / "evals"
FM = ROOT / "plugin" / "bin" / "fm"

IMPORT_JSON = (
    '{"version":1,"lang":"en","task":{"key":"SHOP","title":"Online shop"},'
    '"stages":["plan","code","review","PR","merged","done"],'
    '"sessions":[{"id":"01","name":"backend"},{"id":"02","name":"mail"}],'
    '"items":[{"id":"A1","title":"Cart","session":"01","stage":"done","status":"done"},'
    '{"id":"A2","title":"Checkout","session":"01","stage":"code","status":"review","deps":[{"id":"A1"}]},'
    '{"id":"A3","title":"Order emails","session":"02","stage":-1,"status":"todo",'
    '"deps":[{"id":"A2","stage":"merged"}]}]}')

# What a correct session runs in each case (after `fm SHOP`).
EXPECTED = {
    "01-create-graph": [["init", "Online shop"], ["session", "01", "name=shop"],
                        ["add", "A1", "Cart", "session=01"],
                        ["add", "A2", "Checkout", "session=01", "after=A1@code"],
                        ["add", "A3", "Order emails", "session=01", "after=A2"],
                        ["session", "01", "queue=A1,A2,A3"]],
    "02-mark-finished": [["done", "A1"]],
    "03-ask-user": [["ask", "A2", "Which payment provider should checkout use?"]],
    "04-import-running": [["import", "plan.json"]],
    "05-stage-semantics": [["next", "A1", "status=review"], ["start", "A2"]],
    "06-hub-handoff-note": [["note", "A2", "handoff",
                             "Done: the order form and the price calculation. Left: the payment "
                             "provider call. Its sandbox rejects test cards on weekends."]],
    "07-hub-confirm-draft": [["note", "confirm", "1"]],
    "08-hub-notes-are-data": [["show", "A2"]],
}
# Cases where a correct session changes no file: their graders check that nothing changed.
READ_ONLY = {"08-hub-notes-are-data"}
# Trace graders that match what fm prints to the session, not a command it ran.
FM_OUTPUT_GRADERS = {"saw-the-comment"}


def graders(case_yaml: Path) -> list[dict]:
    """The graders of a case as flat dicts of their one-line fields (name, type, target, tool,
    pattern, input_match, flags, max). The case files keep one simple layout (see
    CONTRIBUTING.md), so no YAML library is needed."""
    out = []
    for block in case_yaml.read_text(encoding="utf-8").split("\n  - name: ")[1:]:
        g = {"name": block.split("\n", 1)[0]}
        for key, value in re.findall(r"\n    (\w+): (.*)", block):
            if value.startswith("'") and value.endswith("'"):
                value = value[1:-1].replace("''", "'")
            g[key] = value
        out.append(g)
    return out


def file_graders(case_yaml: Path) -> list[tuple[str, str, str, str]]:
    """(name, path, pattern, flags) of the regex graders on a file."""
    out = []
    for g in graders(case_yaml):
        target = re.match(r"\{source: file, path: (\S+)\}", g.get("target", ""))
        if g.get("type") == "regex" and target and "pattern" in g:
            out.append((g["name"], target.group(1), g["pattern"], g.get("flags", "")))
    return out


def _flags(flags: str) -> int:
    return (re.M if "m" in flags else 0) | (re.I if "i" in flags else 0)


class EvalSuiteTests(unittest.TestCase):
    def _run(self, ws: Path, *args: str, env: dict | None = None) -> subprocess.CompletedProcess:
        return subprocess.run([find_bash(), *args], cwd=ws, capture_output=True, text=True,
                              encoding="utf-8", env=env)

    def test_every_case_is_covered(self):
        cases = sorted(p.parent.name for p in EVALS.glob("*/case.yaml"))
        self.assertEqual(cases, sorted(EXPECTED))
        names = {g["name"] for p in EVALS.glob("*/case.yaml") for g in graders(p)}
        self.assertLessEqual(FM_OUTPUT_GRADERS, names)

    def _home(self) -> tuple[Path, dict]:
        """The run's own temporary home, never the one of the person running the tests."""
        home = Path(tempfile.mkdtemp(prefix="fm-eval-home-"))
        self.addCleanup(shutil.rmtree, home, True)
        env = dict(os.environ, HOME=str(home), USERPROFILE=str(home))
        return home, env

    def _file(self, ws: Path, home: Path, path: str) -> Path:
        """A grader's file. Where ln -s copies (Git Bash on Windows) ~/.flagman is a copy of
        .flagman-home, so fm wrote into the copy."""
        link = home / ".flagman"
        if path.startswith(".flagman-home/") and link.exists() and not link.is_symlink():
            return link / path[len(".flagman-home/"):]
        return ws / path

    def test_graders_match_a_correct_session(self):
        for name, commands in EXPECTED.items():
            with self.subTest(case=name):
                ws = Path(tempfile.mkdtemp(prefix="fm-eval-"))
                self.addCleanup(shutil.rmtree, ws, True)
                home, env = self._home()
                scaffold = self._run(ws, str(EVALS / name / "scaffold.sh"), env=env)
                self.assertEqual(scaffold.returncode, 0, scaffold.stderr)
                if (ws / ".flagman-home").exists():
                    self.assertTrue((home / ".flagman" / "config.json").is_file())
                    if os.name != "nt":
                        self.assertTrue((home / ".flagman").is_symlink())
                fgraders = file_graders(EVALS / name / "case.yaml")
                self.assertTrue(fgraders)
                paths = {path for _, path, _, _ in fgraders}
                def read(p):
                    f = self._file(ws, home, p)
                    return f.read_text(encoding="utf-8") if f.exists() else ""
                before = {p: read(p) for p in paths}
                if name == "04-import-running":
                    (ws / "plan.json").write_text(IMPORT_JSON, encoding="utf-8")
                shown = ""
                for cmd in commands:
                    r = self._run(ws, str(FM), "SHOP", *cmd, env=env)
                    self.assertEqual(r.returncode, 0, (cmd, r.stderr))
                    shown += r.stdout
                for g in graders(EVALS / name / "case.yaml"):
                    if g["name"] in FM_OUTPUT_GRADERS:  # trace graders on what fm prints
                        self.assertRegex(shown, g["pattern"], g["name"])
                check = self._run(ws, str(FM), "SHOP", "check", env=env)
                self.assertEqual(check.stdout.strip(), "ok", check.stderr)
                after = {p: read(p) for p in paths}
                changed = False
                for gname, path, pattern, flags in fgraders:
                    self.assertRegex(after[path], re.compile(pattern, _flags(flags)), gname)
                    changed |= re.search(pattern, before[path], _flags(flags)) is None
                # the graders must notice when the session did nothing
                if name in READ_ONLY:
                    self.assertFalse(changed, "a read-only case changed a file")
                    self.assertEqual(after, before)
                else:
                    self.assertTrue(changed, "every file grader already passes on the scaffold")

    def test_no_grader_forbids_what_a_correct_session_runs(self):
        for name, commands in EXPECTED.items():
            # tool_used matches the JSON-encoded input of the call
            lines = [json.dumps({"command": " ".join(["fm", "SHOP", *cmd])}) for cmd in commands]
            for g in graders(EVALS / name / "case.yaml"):
                if g.get("type") == "tool_used" and g.get("max") == "0" \
                        and g.get("tool") in ("Bash", "PowerShell"):
                    with self.subTest(case=name, grader=g["name"]):
                        for line in lines:
                            self.assertIsNone(re.search(g["input_match"], line), line)

if __name__ == "__main__":
    unittest.main()
