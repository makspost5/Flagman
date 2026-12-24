"""Tests for the fm command (taskgraph.cli) and its launchers."""
from __future__ import annotations

import io
import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from tests import helpers
from tests.helpers import find_bash, make_graph, make_task
from taskgraph import cli, model, store


def run(argv, cwd=None):
    out, err = io.StringIO(), io.StringIO()
    code = cli.main(argv, cwd=cwd, out=out, err=err)
    return code, out.getvalue(), err.getvalue()


class CliTestCase(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.tmp = Path(self._tmp.name)
        # a home of its own: the user's ~/.flagman (a hub address for the page copy, published
        # graphs) must not leak into these tests
        home = self.tmp / "home"
        home.mkdir()
        env = mock.patch.dict(os.environ, {"HOME": str(home), "USERPROFILE": str(home)})
        env.start()
        self.addCleanup(env.stop)

    def task(self, lang="en"):
        self.folder = make_task(self.tmp, make_graph(lang))
        return str(self.folder)

    def graph(self):
        return store.load(self.folder)

    def item(self, iid):
        return next(i for i in self.graph()["items"] if i["id"] == iid)

    def raw(self):
        return (self.folder / "taskgraph.js").read_bytes()


class InitTests(CliTestCase):
    def test_init_then_show(self):
        folder = self.tmp / "T-9"
        folder.mkdir()
        code, out, err = run([str(folder), "init", "Demo", "lang=en", "due=2026-12-01",
                              "link=Doc|https://x/y"])
        self.assertEqual((code, err), (0, ""), out)
        self.assertTrue(out.startswith("ok:"))
        g = store.load(folder)
        self.assertEqual(g["stages"], model.DEFAULT_STAGES["en"])
        self.assertEqual(g["task"]["key"], "T-9")
        self.assertEqual(g["task"]["title"], "Demo")
        self.assertEqual(g["task"]["due"], "2026-12-01")
        self.assertEqual(g["task"]["links"], [{"label": "Doc", "href": "https://x/y"}])
        code, out, _ = run([str(folder), "show"])
        self.assertEqual(code, 0)
        self.assertIn("no items yet", out)

    def test_init_default_lang_is_en(self):
        helpers.no_settings(self)
        for extra in ([], ["lang="], ["lang=${user_config.lang}"]):
            with self.subTest(extra=extra):
                folder = self.tmp / ("L-%d" % len(list(self.tmp.iterdir())))
                folder.mkdir()
                code, out, err = run([str(folder), "init", "T"] + extra)
                self.assertEqual((code, err), (0, ""), out)
                g = store.load(folder)
                self.assertEqual(g["lang"], "en")
                self.assertEqual(g["stages"], model.DEFAULT_STAGES["en"])

    def test_init_lang_ru_on_request(self):
        folder = self.tmp / "R-1"
        folder.mkdir()
        code, out, err = run([str(folder), "init", "T", "lang=ru"])
        self.assertEqual((code, err), (0, ""), out)
        g = store.load(folder)
        self.assertEqual((g["lang"], g["stages"]), ("ru", model.DEFAULT_STAGES["ru"]))

    def test_init_rejects_unknown_lang(self):
        folder = self.tmp / "X-1"
        folder.mkdir()
        code, _, err = run([str(folder), "init", "T", "lang=de"])
        self.assertEqual(code, 1)
        self.assertIn("unknown lang 'de'", err)
        self.assertFalse((folder / "taskgraph.js").exists())

    def test_show_empty_graph(self):
        folder = self.tmp / "T-8"
        folder.mkdir()
        run([str(folder), "init", "Empty"])
        code, out, _ = run([str(folder), "show"])
        self.assertEqual(code, 0)
        self.assertIn("no items yet", out)

    def test_init_refuses_existing_and_missing_folder(self):
        arg = self.task()
        before = self.raw()
        code, _, err = run([arg, "init", "Again"])
        self.assertEqual(code, 1)
        self.assertTrue(err.startswith("error:"))
        self.assertEqual(self.raw(), before)
        code, _, err = run([str(self.tmp / "nope"), "init", "X"])
        self.assertEqual(code, 1)
        self.assertTrue(err.startswith("error:"))


class ShortcutTests(CliTestCase):
    def test_start(self):
        arg = self.task()
        code, out, err = run([arg, "start", "3"])
        self.assertEqual((code, err), (0, ""))
        self.assertTrue(out.startswith("ok: start 3 status=doing"), out)
        it = self.item("3")
        self.assertEqual((it["stage"], it["status"]), (-1, "doing"))

    def test_start_clears_wait(self):
        arg = self.task()
        run([arg, "start", "2"])
        it = self.item("2")
        self.assertEqual((it["stage"], it["status"], it["wait"]), (1, "doing", ""))

    def test_done(self):
        arg = self.task()
        self.assertEqual(run([arg, "done", "2"])[0], 0)
        it = self.item("2")
        self.assertEqual((it["stage"], it["status"], it["wait"]), (5, "done", ""))

    def test_ask(self):
        arg = self.task()
        code, out, err = run([arg, "ask", "3", "pick the provider", "summary=blocked on a choice"])
        self.assertEqual((code, err), (0, ""))
        it = self.item("3")
        self.assertEqual((it["status"], it["wait"], it["summary"]),
                         ("wait-me", "pick the provider", "blocked on a choice"))
        self.assertEqual(it["stage"], -1)

    def test_ask_needs_question(self):
        arg = self.task()
        before = self.raw()
        for argv in ([arg, "ask", "3"], [arg, "ask", "3", "  "]):
            with self.subTest(argv=argv):
                code, _, err = run(argv)
                self.assertNotEqual(code, 0)
                self.assertIn("error:", err)
        self.assertEqual(self.raw(), before)

    def test_next_walks_the_stages(self):
        arg = self.task()
        stages = model.DEFAULT_STAGES["en"]
        for i in range(len(stages) - 1):
            code, out, err = run([arg, "next", "3"])
            self.assertEqual((code, err), (0, ""))
            self.assertIn("stage=%s" % stages[i], out)
            it = self.item("3")
            self.assertEqual((it["stage"], it["status"]), (i, "doing"))
        run([arg, "next", "3"])
        it = self.item("3")
        self.assertEqual((it["stage"], it["status"]), (len(stages) - 1, "done"))
        code, _, err = run([arg, "next", "3"])
        self.assertEqual(code, 1)
        self.assertIn("already at the last stage", err)

    def test_next_with_status_and_summary(self):
        arg = self.task()
        code, _, err = run([arg, "next", "2", "status=review", "summary=PR open"])
        self.assertEqual((code, err), (0, ""))
        it = self.item("2")
        self.assertEqual((it["stage"], it["status"], it["wait"], it["summary"]),
                         (2, "review", "", "PR open"))

    def test_next_uses_the_graph_stages(self):
        g = model.new_graph("C-1", "Custom", "en")
        g["stages"] = ["draft", "ship"]
        g["items"] = [{"id": "A", "title": "a", "stage": -1, "status": "todo"}]
        self.folder = make_task(self.tmp, g)
        code, out, _ = run([str(self.folder), "next", "A"])
        self.assertIn("stage=draft", out)
        self.assertEqual((self.item("A")["stage"], self.item("A")["status"]), (0, "doing"))
        run([str(self.folder), "next", "A"])
        self.assertEqual((self.item("A")["stage"], self.item("A")["status"]), (1, "done"))

    def test_shortcut_errors(self):
        arg = self.task()
        before = self.raw()
        for argv in ([arg, "start"], [arg, "start", "nope"], [arg, "done", "3", "status=todo"],
                     [arg, "start", "3", "extra"], [arg, "next", "3", "stage=code"]):
            with self.subTest(argv=argv):
                code, _, err = run(argv)
                self.assertNotEqual(code, 0)
                self.assertIn("error:", err)
        self.assertEqual(self.raw(), before)


class EditTests(CliTestCase):
    def test_set_stage_status(self):
        arg = self.task()
        code, out, err = run([arg, "set", "3", "stage=code", "status=doing"])
        self.assertEqual((code, err), (0, ""))
        self.assertTrue(out.startswith("ok:"))
        for word in ("3", "code", "doing", "rev"):
            self.assertIn(word, out)
        self.assertEqual(out.count("\n"), 1)
        it = self.item("3")
        self.assertEqual((it["stage"], it["status"]), (1, "doing"))

    def test_set_done_rules(self):
        arg = self.task()
        run([arg, "set", "3", "status=done"])
        self.assertEqual(self.item("3")["stage"], 5)
        run([arg, "set", "2", "status=todo"])
        self.assertEqual(self.item("2")["wait"], "")
        # reset: item 2 back to wait-me, then status=doing clears wait
        run([arg, "set", "2", "status=wait-me", "wait=decide"])
        self.assertEqual(self.item("2")["wait"], "decide")
        run([arg, "set", "2", "status=doing"])
        self.assertEqual(self.item("2")["wait"], "")
        run([arg, "set", "4", "stage=done"])
        self.assertEqual(self.item("4")["status"], "done")
        run([arg, "set", "2", "status=wait-me", "wait=again"])
        run([arg, "set", "2", "stage=done"])
        it = self.item("2")
        self.assertEqual((it["status"], it["wait"]), ("done", ""))

    def test_set_status_review(self):
        arg = self.task()
        run([arg, "set", "2", "status=wait-me", "wait=decide"])
        code, out, err = run([arg, "set", "2", "status=review"])
        self.assertEqual((code, err), (0, ""))
        it = self.item("2")
        self.assertEqual((it["status"], it["wait"]), ("review", ""))

    def test_add_with_deps_and_lists(self):
        arg = self.task()
        code, out, err = run([arg, "add", "5", "New", "after=3,2@review:part",
                              "detail=a", "detail=b", "file=x.md",
                              "link=PR|https://x", "group=G", "session=01"])
        self.assertEqual((code, err), (0, ""), out)
        it = self.item("5")
        self.assertEqual(it["title"], "New")
        self.assertEqual(len(it["deps"]), 2)
        self.assertEqual(it["deps"][0]["id"], "3")
        self.assertEqual(it["deps"][1]["id"], "2")
        self.assertEqual(it["deps"][1]["stage"], 2)
        self.assertEqual(it["deps"][1]["kind"], "part")
        self.assertEqual(it["details"], ["a", "b"])
        self.assertEqual(it["files"], ["x.md"])
        self.assertEqual(it["links"], [{"label": "PR", "href": "https://x"}])
        self.assertEqual((it["stage"], it["status"]), (-1, "todo"))

    def test_set_adds_renames_and_removes_links(self):
        arg, pr, doc = self.task(), "https://github.com/o/r/pull/7", "https://x/doc"
        code, out, err = run([arg, "set", "1", "link=" + pr, "link=Doc|" + doc])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(self.item("1")["links"],
                         [{"label": pr, "href": pr}, {"label": "Doc", "href": doc}])
        run([arg, "set", "1", "link=Fix|" + pr])  # the same address: its label changes in place
        self.assertEqual(self.item("1")["links"],
                         [{"label": "Fix", "href": pr}, {"label": "Doc", "href": doc}])
        run([arg, "set", "1", "link=" + pr])  # the bare address does not wipe a label
        self.assertEqual(self.item("1")["links"][0], {"label": "Fix", "href": pr})
        code, out, err = run([arg, "set", "1", "link=-" + pr, "status=done"])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(self.item("1")["links"], [{"label": "Doc", "href": doc}])

    def test_set_link_errors_change_nothing(self):
        arg = self.task()
        before = self.raw()
        code, _, err = run([arg, "set", "1", "summary=x", "link=-https://x/none"])
        self.assertEqual(code, 1)
        self.assertIn("item '1' has no link 'https://x/none'", err)
        for empty in ("link=", "link=-", "link=Doc|", "link= "):
            code, _, err = run([arg, "set", "1", empty])
            self.assertEqual(code, 2, empty)
            self.assertIn("link needs an address", err)
        for turned in ("link=https://x/a|b", "link=https://x/a|Doc"):  # LABEL|URL the wrong way round
            code, _, err = run([arg, "set", "1", turned])
            self.assertEqual(code, 2, turned)
            self.assertIn("link=LABEL|URL", err)
        self.assertEqual(self.raw(), before)

    def test_set_replaces_the_details(self):
        arg = self.task()
        code, out, err = run([arg, "set", "1", "detail=a", "detail=b"])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(self.item("1")["details"], ["a", "b"])
        run([arg, "set", "1", "detail=c"])
        self.assertEqual(self.item("1")["details"], ["c"])
        run([arg, "set", "1", "detail="])
        self.assertEqual(self.item("1")["details"], [])

    def test_set_link_on_an_item_that_follows_a_subgraph(self):
        arg = self.task()
        store.update(self.folder, lambda g: g["items"][2].update(sub={"hub": "abc"}) or "linked")
        code, out, err = run([arg, "set", "3", "link=https://x/1", "detail=what to do"])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual((self.item("3")["links"][0]["href"], self.item("3")["details"]),
                         ("https://x/1", ["what to do"]))

    def test_rm_refused_when_referenced(self):
        arg = self.task()
        before = self.raw()
        code, _, err = run([arg, "rm", "1"])
        self.assertEqual(code, 1)
        self.assertIn("3", err)
        self.assertEqual(self.raw(), before)
        code, out, _ = run([arg, "rm", "4"])
        self.assertEqual(code, 0, out)
        self.assertEqual([i["id"] for i in self.graph()["items"]], ["1", "2", "3"])

    def test_dep_add_remove_note(self):
        arg = self.task()
        code, out, err = run([arg, "dep", "4", "+1", "-3", "note=why"])
        self.assertEqual((code, err), (0, ""), out)
        deps = self.item("4")["deps"]
        self.assertEqual([d["id"] for d in deps], ["2", "1"])
        self.assertEqual(deps[1]["note"], "why")

    def _group(self, gid: str) -> dict:
        return next(x for x in self.graph()["groups"] if x["id"] == gid)

    def test_group_frames(self):
        arg = self.task()
        self.assertEqual(run([arg, "group", "W1", "title=Wave 1", "frame=on"])[0], 0)
        self.assertEqual(self._group("W1"), {"id": "W1", "title": "Wave 1", "frame": 1})
        # after= makes frames of both groups and says when the one it names holds nothing yet
        code, out, err = run([arg, "group", "W2", "after=G,W1"])
        self.assertEqual(code, 0, err)
        self.assertEqual(self._group("W2"), {"id": "W2", "title": "W2", "frame": 1, "after": ["G", "W1"]})
        self.assertEqual(self._group("G")["frame"], 1)
        self.assertIn("created group W2 after=G,W1", out)
        self.assertEqual(err, "note: group W1 has no items yet, so it holds nothing\n")
        code, _, err = run([arg, "group", "W2", "after="])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self._group("W2"), {"id": "W2", "title": "W2", "frame": 1})
        self.assertEqual(run([arg, "group", "W2", "frame=off"])[0], 0)
        self.assertNotIn("frame", self._group("W2"))

    def test_group_frame_errors(self):
        arg = self.task()
        self.assertEqual(run([arg, "group", "W2", "after=G"])[0], 0)
        before = self.graph()
        for args, expect in (
                (["W2", "frame=off"], "group 'W2' waits for G; drop that first: after="),
                (["G", "frame=off"], "group 'G' is waited for by W2; drop that first: group W2 after="),
                (["W3", "after=G", "frame=off"], "after= needs a frame"),
                (["W2", "frame=yes"], "frame must be on or off"),
                (["W2", "after=W9"], "unknown group 'W9'"),
                (["W2", "after=W2"], "waits for itself"),
                (["G", "after=W2"], "dependency cycle")):
            code, _, err = run([arg, "group"] + args)
            self.assertNotEqual(code, 0, args)
            self.assertIn(expect, err)
            self.assertEqual(self.graph(), before)

    def test_show_an_item_of_a_waiting_wave(self):
        arg = self.task()
        run([arg, "group", "W2", "after=G"])
        run([arg, "add", "9", "Later", "group=W2"])
        _, out, _ = run([arg, "show", "9"])
        self.assertIn("  waits for group G (Group) 1/4", out)
        # as with dependencies, starting it is the person's call
        self.assertEqual(run([arg, "start", "9"])[0], 0)
        self.assertNotIn("waits for group", run([arg, "show", "9"])[1])

    def test_session_group_conflict(self):
        arg = self.task()
        code, _, err = run([arg, "session", "03", "name=03-n", "dir=sessions/03",
                            "queue=3,4"])
        self.assertEqual((code, err), (0, ""))
        s = next(x for x in self.graph()["sessions"] if x["id"] == "03")
        self.assertEqual(s["queue"], ["3", "4"])
        self.assertNotIn("state", s)
        code, _, err = run([arg, "session", "03", "note=hi"])
        self.assertEqual((code, err), (0, ""))
        s = next(x for x in self.graph()["sessions"] if x["id"] == "03")
        self.assertEqual((s["note"], s["queue"]), ("hi", ["3", "4"]))
        code, _, err = run([arg, "group", "H", "title=Hh", "estimate=2d"])
        self.assertEqual((code, err), (0, ""))
        g = next(x for x in self.graph()["groups"] if x["id"] == "H")
        self.assertEqual((g["title"], g["estimate"]), ("Hh", "2d"))
        code, _, err = run([arg, "conflict", "3", "4", "same file"])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.graph()["conflicts"],
                         [{"a": "3", "b": "4", "why": "same file"}])
        code, _, err = run([arg, "conflict", "3", "4", "-"])
        self.assertEqual((code, err), (0, ""))
        self.assertEqual(self.graph()["conflicts"], [])

    def test_check(self):
        arg = self.task()
        code, out, _ = run([arg, "check"])
        self.assertEqual((code, out.strip()), (0, "ok"))

    def test_check_and_writes_refuse_a_newer_format(self):
        g = make_graph()
        g["version"] = 2
        self.folder = make_task(self.tmp, g)
        before = self.raw()
        code, _, err = run([str(self.folder), "check"])
        self.assertEqual(code, 1)
        self.assertIn("update the plugin", err)
        code, _, err = run([str(self.folder), "start", "3"])
        self.assertEqual(code, 1)
        self.assertIn("update the plugin", err)
        self.assertEqual(self.raw(), before)


class ErrorTests(CliTestCase):
    def test_errors(self):
        arg = self.task()
        before = self.raw()
        code, out, err = run([arg, "set", "99", "stage=code"])
        self.assertEqual((code, out), (1, ""))
        self.assertIn("error: unknown item", err)
        code, _, err = run([arg, "set", "3", "stage=nope"])
        self.assertEqual(code, 1)
        self.assertIn("plan, code, review", err)
        code, _, err = run([arg, "set", "3", "status=weird"])
        self.assertEqual(code, 1)
        self.assertTrue(err.startswith("error:"))
        code, _, err = run([arg, "frobnicate"])
        self.assertEqual(code, 2)
        self.assertIn("usage", err.lower())
        code, _, err = run([arg])
        self.assertEqual(code, 2)
        code, _, err = run([])
        self.assertEqual(code, 2)
        code, _, err = run([arg, "set", "3", "bogus=1"])
        self.assertEqual(code, 2)
        self.assertEqual(self.raw(), before)

    def test_unknown_task(self):
        code, _, err = run(["nope-task", "show"], cwd=str(self.tmp))
        self.assertEqual(code, 1)
        self.assertTrue(err.startswith("error:"))

    def test_root_option(self):
        self.task()
        code, out, _ = run(["--root", str(self.tmp / ".tasks"), "K-1", "show"],
                           cwd=str(self.tmp / "elsewhere"))
        self.assertEqual(code, 0, out)
        self.assertIn("K-1", out)


class ImportTests(CliTestCase):
    def test_import(self):
        arg = self.task()
        rev0 = self.graph()["task"]["rev"]
        new = model.new_graph("K-1", "Imported", "en")
        new["items"] = [{"id": "X", "title": "x", "group": None, "session": None,
                         "stage": -1, "status": "todo", "wait": "", "deps": [],
                         "summary": "", "details": [], "links": [], "files": []}]
        src = self.tmp / "in.json"
        src.write_text(json.dumps(new), encoding="utf-8")
        code, out, err = run([arg, "import", str(src)])
        self.assertEqual((code, err), (0, ""), out)
        g = self.graph()
        self.assertEqual([i["id"] for i in g["items"]], ["X"])
        self.assertGreater(g["task"]["rev"], rev0)
        before = self.raw()
        bad = self.tmp / "bad.json"
        bad.write_text("{nope", encoding="utf-8")
        code, _, err = run([arg, "import", str(bad)])
        self.assertEqual(code, 1)
        self.assertTrue(err.startswith("error:"))
        code, _, err = run([arg, "import", str(self.tmp / "missing.json")])
        self.assertEqual(code, 1)
        self.assertEqual(self.raw(), before)


class OpenTests(CliTestCase):
    def test_open_copies_page(self):
        self.task()
        code, out, err = run([str(self.folder), "open", "--no-browser"])
        self.assertEqual((code, err), (0, ""), out)
        page = self.folder / "taskgraph.html"
        template = helpers.ROOT / "plugin" / "page" / "taskgraph.html"
        self.assertEqual(page.read_bytes(), template.read_bytes())
        self.assertIn(str(page), out)

    def test_update_refreshes_a_stale_page_copy(self):
        # a copy left by an older plugin: the next graph update replaces it with the current page
        self.task()
        page = self.folder / "taskgraph.html"
        page.write_text("<html>old page</html>", encoding="utf-8")
        code, out, err = run([str(self.folder), "start", "3"])
        self.assertEqual((code, err), (0, ""), out)
        template = helpers.ROOT / "plugin" / "page" / "taskgraph.html"
        self.assertEqual(page.read_bytes(), template.read_bytes())

    def test_update_does_not_create_a_page(self):
        # only `fm open` puts a page in the task folder
        self.task()
        code, out, err = run([str(self.folder), "start", "3"])
        self.assertEqual((code, err), (0, ""), out)
        self.assertFalse((self.folder / "taskgraph.html").exists())

    def test_read_commands_leave_the_page_copy(self):
        self.task()
        page = self.folder / "taskgraph.html"
        page.write_text("<html>old page</html>", encoding="utf-8")
        for command in ("show", "check"):
            run([str(self.folder), command])
        self.assertEqual(page.read_text(encoding="utf-8"), "<html>old page</html>")


class ImportCreateTests(CliTestCase):
    def test_import_creates_graph_in_empty_folder(self):
        folder = self.tmp / "NEW-1"
        folder.mkdir()
        src = self.tmp / "in.json"
        src.write_text(json.dumps(model.new_graph("NEW-1", "Fresh", "en")),
                       encoding="utf-8")
        code, out, err = run([str(folder), "import", str(src)])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(store.load(folder)["task"]["rev"], 1)
        self.assertEqual(store.load(folder)["task"]["title"], "Fresh")

    def test_import_into_missing_folder(self):
        src = self.tmp / "in.json"
        src.write_text(json.dumps(model.new_graph("N", "x", "en")), encoding="utf-8")
        code, _, err = run([str(self.tmp / "nope"), "import", str(src)])
        self.assertEqual(code, 1)
        self.assertIn("not found", err)
        self.assertFalse((self.tmp / "nope").exists())


class LogTests(CliTestCase):
    def test_every_update_is_logged_and_log_prints_the_last(self):
        t = self.task()
        run([t, "start", "3"])
        run([t, "next", "3", "summary=parser written"])
        code, out, err = run([t, "log"])
        self.assertEqual((code, err), (0, ""))
        lines = out.splitlines()
        self.assertEqual(len(lines), 2)
        self.assertRegex(lines[0], r"^rev 1  \d{4}-\d\d-\d\d \d\d:\d\d:\d\d  start 3 status=doing$")
        self.assertTrue(lines[1].startswith("rev 2  "))
        self.assertTrue(lines[1].endswith("next 3 stage=plan status=doing summary=parser written"))
        self.assertEqual([h["rev"] for h in self.graph()["history"]], [1, 2])
        code, out, _ = run([t, "log", "n=1"])
        self.assertEqual(out.splitlines(), lines[1:])

    def test_log_of_a_graph_without_history(self):
        code, out, _ = run([self.task(), "log"])
        self.assertEqual(code, 0)
        self.assertIn("no history yet", out)

    def test_log_reads_only(self):
        t = self.task()
        before = self.raw()
        run([t, "log"])
        self.assertEqual(self.raw(), before)

    def test_log_rejects_a_bad_count(self):
        t = self.task()
        for arg in ("n=0", "n=-3", "n=x"):
            code, _, err = run([t, "log", arg])
            self.assertEqual(code, 2, arg)
            self.assertIn("positive number", err)
        code, _, err = run([t, "log", "m=3"])
        self.assertEqual(code, 2)
        self.assertIn("unknown key 'm'", err)

    def test_history_keeps_the_last_entries_and_short_messages(self):
        t = self.task()
        for k in range(model.HISTORY_MAX + 5):
            run([t, "set", "3", "summary=%d" % k])
        run([t, "set", "3", "summary=" + "x" * 500])
        hist = self.graph()["history"]
        self.assertEqual(len(hist), model.HISTORY_MAX)
        self.assertEqual(hist[-1]["rev"], model.HISTORY_MAX + 6)
        self.assertEqual(len(hist[-1]["msg"]), model.HISTORY_MSG_MAX)
        self.assertTrue(hist[-1]["msg"].endswith("…"))

    def test_a_broken_history_starts_over(self):
        g = make_graph()
        g["history"] = "not a list"
        t = str(make_task(self.tmp, g))
        self.folder = Path(t)
        self.assertEqual(run([t, "start", "3"])[0], 0)
        self.assertEqual([h["msg"] for h in self.graph()["history"]], ["start 3 status=doing"])

    def test_import_keeps_the_history(self):
        t = self.task()
        run([t, "start", "3"])
        src = self.tmp / "new.json"
        new = make_graph()
        new["history"] = [{"rev": 99, "at": "2020-01-01T00:00:00", "msg": "from elsewhere"}]
        src.write_text(json.dumps(new), encoding="utf-8")
        self.assertEqual(run([t, "import", str(src)])[0], 0)
        self.assertEqual([h["msg"] for h in self.graph()["history"]],
                         ["start 3 status=doing", "imported 4 items"])


class SessionDirTests(CliTestCase):
    def test_new_session_gets_default_dir(self):
        arg = self.task()
        run([arg, "session", "05", "name=api"])
        run([arg, "session", "06"])
        run([arg, "session", "07", "name=x", "dir=custom/x"])
        by_id = {s["id"]: s for s in self.graph()["sessions"]}
        self.assertEqual(by_id["05"]["dir"], "sessions/api")
        self.assertEqual(by_id["06"]["dir"], "sessions/06")
        self.assertEqual(by_id["07"]["dir"], "custom/x")
        run([arg, "session", "05", "name=renamed"])
        self.assertEqual(
            {s["id"]: s for s in self.graph()["sessions"]}["05"]["dir"],
            "sessions/api")


class IdAndStageTests(CliTestCase):
    def write(self, data):
        src = self.tmp / "in.json"
        src.write_text(json.dumps(data), encoding="utf-8")
        return str(src)

    def test_import_requires_stages(self):
        arg = self.task()
        before = self.raw()
        new = model.new_graph("K-1", "T", "en")
        del new["stages"]
        code, _, err = run([arg, "import", self.write(new)])
        self.assertEqual(code, 1)
        self.assertIn("stages", err)
        self.assertEqual(self.raw(), before)

    def test_session_state_is_not_set_by_hand(self):
        arg = self.task()
        before = self.raw()
        code, _, err = run([arg, "session", "01", "state=doing"])
        self.assertNotEqual(code, 0)
        self.assertIn("computed from its items", err)
        self.assertEqual(self.raw(), before)

    def test_session_update_drops_stored_state(self):
        g = make_graph()
        g["sessions"][0]["state"] = "done"  # written by an older version
        self.folder = make_task(self.tmp, g)
        code, _, err = run([str(self.folder), "session", "01", "note=x"])
        self.assertEqual((code, err), (0, ""))
        self.assertNotIn("state", self.graph()["sessions"][0])

    def test_show_lists_sessions_by_their_items(self):
        arg = self.task()
        code, out, _ = run([arg, "show"])
        self.assertEqual(code, 0)
        self.assertIn("sessions: 01-a todo, 02-x wait-me", out)
        run([arg, "start", "3"])
        _, out, _ = run([arg, "show"])
        self.assertIn("sessions: 01-a doing, 02-x wait-me", out)

    def test_import_without_session_state(self):
        arg = self.task()
        new = make_graph()
        code, out, err = run([arg, "import", self.write(new)])
        self.assertEqual((code, err), (0, ""), out)

    def test_import_converts_numeric_ids(self):
        arg = self.task()
        new = model.new_graph("K-1", "T", "en")
        new["groups"] = [{"id": 7, "title": "g"}]
        new["sessions"] = [{"id": 1, "name": "n", "dir": "sessions/n",
                            "note": "", "queue": [1, 2]}]
        item = {"title": "x", "group": 7, "session": 1, "stage": -1, "status": "todo",
                "wait": "", "summary": "", "details": [], "links": [], "files": []}
        new["items"] = [dict(item, id=1, deps=[]),
                        dict(item, id=2, deps=[{"id": 1, "note": ""}])]
        new["conflicts"] = [{"a": 1, "b": 2, "why": "w"}]
        code, out, err = run([arg, "import", self.write(new)])
        self.assertEqual((code, err), (0, ""), out)
        g = self.graph()
        self.assertEqual([i["id"] for i in g["items"]], ["1", "2"])
        self.assertEqual(g["items"][1]["deps"][0]["id"], "1")
        self.assertEqual((g["items"][0]["group"], g["items"][0]["session"]), ("7", "1"))
        self.assertEqual(g["sessions"][0]["queue"], ["1", "2"])
        self.assertEqual((g["conflicts"][0]["a"], g["conflicts"][0]["b"]), ("1", "2"))
        code, out, err = run([arg, "set", "1", "status=doing"])
        self.assertEqual((code, err), (0, ""), out)

    def test_import_accepts_stage_names(self):
        arg = self.task()
        new = {"version": 1, "lang": "en", "task": {"key": "K-1", "title": "T"},
               "stages": ["plan", "code", "done"],
               "items": [{"id": "A1", "title": "a", "stage": "Code", "status": "doing"},
                         {"id": "A2", "title": "b", "stage": "-", "status": "todo",
                          "deps": [{"id": "A1", "stage": "code"}]},
                         {"id": "A3", "title": "c", "stage": "1", "status": "doing",
                          "deps": [{"id": "A1", "stage": 2}, {"id": "A2"}]}]}
        code, out, err = run([arg, "import", self.write(new)])
        self.assertEqual((code, err), (0, ""), out)
        items = self.graph()["items"]
        self.assertEqual([i["stage"] for i in items], [1, -1, 1])
        self.assertEqual(items[1]["deps"], [{"id": "A1", "stage": 1}])
        self.assertEqual(items[2]["deps"], [{"id": "A1", "stage": 2}, {"id": "A2"}])

    def test_import_rejects_unknown_stage_name(self):
        arg = self.task()
        before = self.raw()
        new = model.new_graph("K-1", "T", "en")
        new["items"] = [{"id": "A1", "title": "a", "stage": -1, "status": "todo"},
                        {"id": "A2", "title": "b", "stage": -1, "status": "todo",
                         "deps": [{"id": "A1", "stage": "deploy"}]}]
        code, _, err = run([arg, "import", self.write(new)])
        self.assertEqual(code, 1)
        self.assertIn("unknown stage 'deploy'", err)
        self.assertIn("plan, code", err)
        self.assertEqual(self.raw(), before)

    def test_import_without_version_gets_current(self):
        arg = self.task()
        new = model.new_graph("K-1", "T", "en")
        del new["version"]
        code, out, err = run([arg, "import", self.write(new)])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(self.graph()["version"], model.VERSION)

    def test_import_drops_session_state(self):
        arg = self.task()
        new = model.new_graph("K-1", "T", "en")
        new["sessions"] = [{"id": "01", "name": "cli"},
                           {"id": "02", "name": "old", "state": "done"}]
        new["items"] = [{"id": "A1", "title": "a", "session": "01", "stage": -1,
                         "status": "todo"}]
        code, out, err = run([arg, "import", self.write(new)])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual([s.get("state") for s in self.graph()["sessions"]], [None, None])


class RobustnessTests(CliTestCase):
    def test_hand_edited_file_gives_one_line_error(self):
        arg = self.task()
        g = make_graph()
        g["items"][2]["deps"] = ["1"]
        make_task(self.tmp, g)
        code, out, err = run([arg, "set", "3", "status=doing"])
        self.assertEqual((code, out), (1, ""))
        self.assertTrue(err.startswith("error:"), err)
        self.assertEqual(err.count(chr(10)), 1, err)

    def test_store_oserror_gives_one_line_error(self):
        arg = self.task()
        real = store.update

        def boom(*a, **k):
            raise OSError("disk is read-only")
        store.update = boom
        try:
            code, _, err = run([arg, "set", "3", "status=doing"])
        finally:
            store.update = real
        self.assertEqual(code, 1)
        self.assertIn("read-only", err)


class UnknownKeyTests(CliTestCase):
    def test_unknown_key_one_line(self):
        arg = self.task()
        before = self.raw()
        for args in (["set", "3", "stat=doing"],
                     ["set", "3", "status=doing", "note=x"]):
            code, out, err = run([arg] + args)
            self.assertEqual((code, out), (2, ""))
            self.assertTrue(err.startswith("error: unknown key '"), err)
            self.assertIn("for set (allowed: ", err)
            self.assertIn("status", err)
            self.assertEqual(err.count(chr(10)), 1, err)
            self.assertNotIn("usage", err.lower())
        self.assertEqual(self.raw(), before)

    def test_key_like_titles_still_work(self):
        arg = self.task()
        code, out, err = run([arg, "add", "5", "a=b"])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(self.item("5")["title"], "a=b")
        code, out, err = run([arg, "add", "x=1", "Title"])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(self.item("x=1")["title"], "Title")
        folder = self.tmp / "T-7"
        folder.mkdir()
        code, out, err = run([str(folder), "init", "a=b"])
        self.assertEqual((code, err), (0, ""), out)
        self.assertEqual(store.load(folder)["task"]["title"], "a=b")


class LauncherTests(CliTestCase):
    def test_cli_bash_launcher_cyrillic(self):
        g = make_graph("ru")
        g["items"].append({"id": "Я1", "title": "Я", "group": "G", "session": "02",
                           "stage": -1, "status": "todo", "wait": "", "deps": [],
                           "summary": "", "details": [], "links": [], "files": []})
        self.folder = make_task(self.tmp, g)
        res = subprocess.run(
            [find_bash(), str(helpers.ROOT / "plugin" / "bin" / "fm"), str(self.folder),
             "set", "Я1", "stage=код", "status=wait-me", "wait=решить"],
            capture_output=True)
        self.assertEqual(res.returncode, 0, res.stderr.decode("utf-8", "replace"))
        text = res.stdout.decode("utf-8")
        self.assertIn("Я1", text)
        self.assertIn("код", text)
        self.assertIn('"wait": "решить"',
                      (self.folder / "taskgraph.js").read_text(encoding="utf-8"))

    def test_launcher_path_with_spaces(self):
        self.task()
        dst = self.tmp / "dir with space" / "plugin"
        shutil.copytree(helpers.ROOT / "plugin", dst)
        res = subprocess.run([find_bash(), str(dst / "bin" / "fm"), str(self.folder),
                              "show"], capture_output=True)
        self.assertEqual(res.returncode, 0, res.stderr.decode("utf-8", "replace"))
        self.assertIn("K-1", res.stdout.decode("utf-8"))

    def test_usage_names_fm(self):
        code, out, err = run([])
        self.assertIn("usage: fm ", out + err)

    def test_bash_launcher_version(self):
        res = subprocess.run([find_bash(), str(helpers.ROOT / "plugin" / "bin" / "fm"),
                              "--version"], capture_output=True)
        self.assertEqual(res.returncode, 0, res.stderr.decode("utf-8", "replace"))
        self.assertEqual(res.stdout.decode("utf-8").strip(), "flagman " + plugin_version())


def plugin_version() -> str:
    path = helpers.ROOT / "plugin" / ".claude-plugin" / "plugin.json"
    return json.loads(path.read_text(encoding="utf-8"))["version"]


class VersionTests(CliTestCase):
    def test_version_flag_and_command(self):
        for argv in (["--version"], ["version"]):
            code, out, err = run(argv)
            self.assertEqual((code, err), (0, ""), argv)
            self.assertEqual(out, "flagman %s\n" % plugin_version(), argv)

    def test_version_ignores_root(self):
        code, out, _ = run(["--root", str(self.tmp), "--version"])
        self.assertEqual((code, out), (0, "flagman %s\n" % plugin_version()))

    def test_task_named_version_still_works(self):
        self.task()
        named = self.tmp / ".tasks" / "version"
        named.mkdir()
        shutil.copy(self.folder / "taskgraph.js", named / "taskgraph.js")
        code, out, err = run(["version", "show"], cwd=str(self.tmp))
        self.assertEqual(code, 0, err)
        self.assertIn("K-1", out)

    def test_version_without_plugin_json(self):
        missing = self.tmp / "plugin.json"
        old = cli.PLUGIN_JSON
        cli.PLUGIN_JSON = missing
        try:
            code, out, err = run(["--version"])
        finally:
            cli.PLUGIN_JSON = old
        self.assertEqual((code, out), (1, ""))
        self.assertIn("plugin.json", err)

    def test_usage_mentions_version(self):
        self.assertIn("--version", cli.USAGE)


if __name__ == "__main__":
    unittest.main()


@unittest.skipUnless(__import__("os").name == "nt", "the .cmd launcher is for Windows")
class CmdLauncherTests(CliTestCase):
    """bin/fm.cmd: what PowerShell and cmd run for `fm` (an extensionless file would open the
    Windows "choose an app" dialog there)."""

    CMD = helpers.ROOT / "plugin" / "bin" / "fm.cmd"

    def _run_cmd(self, launcher, *args):
        return subprocess.run([str(launcher), *args], capture_output=True)

    def test_cmd_launcher_cyrillic_and_spaces(self):
        g = make_graph("ru")
        g["items"].append({"id": "Я1", "title": "x", "stage": -1, "status": "todo",
                           "session": "02"})
        folder = make_task(self.tmp, g)
        r = self._run_cmd(self.CMD, str(folder), "set", "Я1", "stage=код",
                          "status=wait-me", "wait=решить а=б")
        self.assertEqual(r.returncode, 0, r.stderr.decode("utf-8", "replace"))
        self.assertIn("Я1", r.stdout.decode("utf-8"))
        item = next(i for i in store.load(folder)["items"] if i["id"] == "Я1")
        self.assertEqual((item["stage"], item["status"], item["wait"]), (1, "wait-me", "решить а=б"))

    def test_cmd_launcher_exit_code_and_path_with_spaces(self):
        dst = self.tmp / "dir with space" / "plugin"
        shutil.copytree(helpers.ROOT / "plugin", dst)
        self.task()
        r = self._run_cmd(dst / "bin" / "fm.cmd", str(self.folder), "show")
        self.assertEqual(r.returncode, 0, r.stderr.decode("utf-8", "replace"))
        r = self._run_cmd(dst / "bin" / "fm.cmd", str(self.folder), "set", "nope", "status=doing")
        self.assertEqual(r.returncode, 1)
        self.assertIn("unknown item", r.stderr.decode("utf-8"))

    def _stub_env(self):
        """PATH with only a `python` that fails the version check (like the Store alias)."""
        import os
        fake = self.tmp / "stubbin"
        fake.mkdir()
        sysdir = Path(os.environ.get("SystemRoot", r"C:\Windows")) / "System32"
        # an .exe, not a .cmd: a batch file calling another .cmd without `call` never returns
        shutil.copyfile(sysdir / "where.exe", fake / "python.exe")
        return dict(os.environ, PATH=str(fake) + os.pathsep + str(sysdir))

    def test_cmd_launcher_rejects_failing_python(self):
        self.task()
        r = subprocess.run([str(self.CMD), str(self.folder), "show"], capture_output=True,
                           env=self._stub_env())
        self.assertEqual(r.returncode, 127, r.stdout)
        err = r.stderr.decode("utf-8", "replace")
        self.assertIn("Python 3.9+ not found", err)
        self.assertIn("python.org", err)
        self.assertEqual(r.stdout, b"")

    def test_cmd_launcher_is_crlf(self):
        data = self.CMD.read_bytes()
        self.assertEqual(data.count(b"\n"), data.count(b"\r\n"), self.CMD.name)

    def test_gitattributes_keep_installed_files_as_validated(self):
        # The plugin directory rejects line-ending conversion other than eol=lf: an installed
        # file must match the committed one. fm.cmd is stored with CRLF and marked -text.
        rules = (helpers.ROOT / ".gitattributes").read_text(encoding="utf-8").splitlines()
        rules = [r.split() for r in rules if r.strip() and not r.startswith("#")]
        for pattern, *attrs in rules:
            converts = any(a in ("text", "crlf") or a.startswith(("text=", "eol=")) for a in attrs)
            if converts:
                self.assertIn("eol=lf", attrs, pattern)
        self.assertIn(["*.cmd", "-text"], rules)
