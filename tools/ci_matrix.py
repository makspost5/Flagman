"""Pick the test jobs of .github/workflows/tests.yml.

GitHub's macOS runners are scarce: a job can wait for one for a quarter of an hour and then
be cancelled without running. So a pull request never runs macOS (nor Python 3.13 on
Windows); main, the nightly run and a manual run test everything. Usage, in CI:

    python3 tools/ci_matrix.py    # writes matrix=<json> to $GITHUB_OUTPUT
"""
from __future__ import annotations

import json
import os
import subprocess
import sys

UBUNTU = "ubuntu-24.04"  # ubuntu-latest (26.04) has no Python 3.9 builds
WINDOWS = "windows-latest"
MACOS = "macos-latest"
OLDEST, NEWEST = "3.9", "3.13"


def _job(os_name: str, python: str) -> dict:
    return {"os": os_name, "python": python}


def _is_docs(path: str) -> bool:
    if path.startswith("docs/hub/fixtures/"):
        return False  # test data
    return path.startswith("docs/") or path.endswith(".md") or path == "LICENSE"


def pick(event: str, files: list[str] | None) -> list[dict]:
    """The jobs for this event; files are the paths a pull request changes (None: unknown)."""
    if event != "pull_request":
        return [_job(os_name, python) for os_name in (UBUNTU, WINDOWS, MACOS)
                for python in (OLDEST, NEWEST)]
    if files is not None and all(_is_docs(path) for path in files):
        return [_job(UBUNTU, NEWEST)]  # some tests read the docs
    return [_job(UBUNTU, OLDEST), _job(UBUNTU, NEWEST), _job(WINDOWS, OLDEST)]


def _changed_files() -> list[str] | None:
    # A pull request is checked out as its merge commit: the first parent is the base.
    # --no-renames: a renamed file counts under its old path too.
    try:
        out = subprocess.run(["git", "diff", "--name-only", "--no-renames", "HEAD^1", "HEAD"],
                             check=True, capture_output=True, text=True).stdout
    except (OSError, subprocess.CalledProcessError) as e:
        print(f"no list of changed files ({e}): running the pull request matrix", file=sys.stderr)
        return None
    return [line for line in out.splitlines() if line]


def main() -> int:
    event = os.environ.get("GITHUB_EVENT_NAME", "")
    files = _changed_files() if event == "pull_request" else []
    jobs = pick(event, files)
    if files:
        print("changed:", *files, sep="\n  ")
    print("jobs:", *(f"{j['os']} / Python {j['python']}" for j in jobs), sep="\n  ")
    with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as out:
        out.write("matrix=" + json.dumps({"include": jobs}) + "\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
