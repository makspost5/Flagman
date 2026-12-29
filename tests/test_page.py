from __future__ import annotations

import json
import os
import re
import shutil
import tempfile
import unittest
from html.parser import HTMLParser
from pathlib import Path

from tests.browser import dump_dom, find_browser
from tests.helpers import ROOT, make_graph
from taskgraph import model

PAGE = ROOT / "plugin" / "page" / "taskgraph.html"


class _Dom(HTMLParser):
    """A dumped DOM: start tags with attributes, visible text (no <script>/<style>), #err text."""

    def __init__(self, html: str) -> None:
        super().__init__(convert_charrefs=True)
        self.tags: list[tuple[str, dict]] = []
        self._text: list[str] = []
        self._err: list[str] = []
        self._in_err = 0
        self._in_code = 0
        self.feed(html)
        self.close()
        self.text = "".join(self._text)

    def handle_starttag(self, tag, attrs):
        a = {k: (v or "") for k, v in attrs}
        self.tags.append((tag, a))
        if tag in ("script", "style"):
            self._in_code += 1
        if self._in_err:
            self._in_err += 1
        elif a.get("id") == "err":
            self._in_err = 1

    def handle_endtag(self, tag):
        if tag in ("script", "style") and self._in_code:
            self._in_code -= 1
        if self._in_err:
            self._in_err -= 1

    def handle_data(self, data):
        if self._in_code:
            return
        self._text.append(data)
        if self._in_err:
            self._err.append(data)

    def first(self, tag: str, **attrs) -> dict | None:
        """Attributes of the first `tag` whose attributes match (data_dir= means data-dir=)."""
        for t, a in self.tags:
            if t == tag and all(a.get(k.replace("_", "-")) == v for k, v in attrs.items()):
                return a
        return None

    def nodes(self) -> dict[str, set[str]]:
        """data-id -> class tokens of every graph node."""
        out = {}
        for t, a in self.tags:
            classes = set(a.get("class", "").split())
            if t == "g" and "node" in classes and "data-id" in a:
                out[a["data-id"]] = classes
        return out

    def err_text(self) -> str:
        return "".join(self._err).strip()


def _classes(attrs: dict | None) -> set[str]:
    return set((attrs or {}).get("class", "").split())


def _fixture_reload(first: dict, later: str) -> str:
    """taskgraph.js: `first` on its first run, the JS expression `later` on every run after it."""
    return ("window.__tgLoads = (window.__tgLoads || 0) + 1;\n"
            "window.TASKGRAPH = window.__tgLoads < 2 ? %s : %s;\n"
            % (json.dumps(first, ensure_ascii=False), later))


def _item(iid: str, deps: list) -> dict:
    return {"id": iid, "title": "Item " + iid, "group": "G", "session": None, "stage": -1,
            "status": "todo", "wait": "", "deps": deps, "summary": "", "details": [],
            "links": [], "files": []}


class SharedRulesTest(unittest.TestCase):
    def test_the_page_carries_the_hubs_rules(self):
        """The page is one file that opens from disk, so it holds a copy of the rules."""
        shared = (ROOT / "hub" / "web" / "static" / "graphmodel.js").read_text(encoding="utf-8")
        begin, end = "/* graphmodel.js: begin */\n", "/* graphmodel.js: end */"
        page = PAGE.read_text(encoding="utf-8")
        self.assertEqual((page.count(begin), page.count(end)), (1, 1))
        self.assertEqual(page.split(begin)[1].split(end)[0], shared,
                         "copy hub/web/static/graphmodel.js between the marks in taskgraph.html")


class BrowserPresenceTest(unittest.TestCase):
    """In CI (TASKGRAPH_REQUIRE_BROWSER=1) a missing browser fails instead of skipping the page tests."""

    @unittest.skipUnless(os.environ.get("TASKGRAPH_REQUIRE_BROWSER"), "browser not required")
    def test_browser_found(self):
        self.assertIsNotNone(find_browser(),
                             "TASKGRAPH_REQUIRE_BROWSER is set, but no Chromium-based browser "
                             "was found (set TASKGRAPH_BROWSER)")


@unittest.skipIf(find_browser() is None, "no Chromium-based browser (set TASKGRAPH_BROWSER)")
class PageTests(unittest.TestCase):
    def _open(self, data_js: str, query: str = "", budget_ms: int = 2000, window: str = "") -> _Dom:
        folder = Path(tempfile.mkdtemp(prefix="fm-page-"))
        self.addCleanup(shutil.rmtree, folder, True)
        shutil.copyfile(PAGE, folder / "taskgraph.html")
        with open(folder / "taskgraph.js", "w", encoding="utf-8", newline="\n") as fh:
            fh.write(data_js)
        return _Dom(dump_dom(folder / "taskgraph.html", query, budget_ms, window))

    def _open_graph(self, graph: dict, query: str = "", budget_ms: int = 2000) -> _Dom:
        return self._open(model.dump(graph), query, budget_ms)

    def test_page_fit_never_below_readable_scale(self):
        graph = make_graph()
        graph["items"] = [_item(str(i), [str(i - 1)] if i > 1 else []) for i in range(1, 41)]
        script = """
        window.addEventListener("load", () => {
          const first = document.querySelector('.node[data-id="1"]').getBoundingClientRect();
          document.body.dataset.scale = parseInt(document.getElementById("scale").textContent, 10);
          document.body.dataset.left = first.left;
        });
        """
        dom = self._open(model.dump(graph) + script, "?tab=graph", window="1000,700")
        self.assertGreaterEqual(int(dom.first("body")["data-scale"]), 60)
        self.assertGreaterEqual(float(dom.first("body")["data-left"]), 0)
        self.assertLess(float(dom.first("body")["data-left"]), 1000)

    def _eval(self, expression: str, graph: dict | None = None, query: str = "", window: str = ""):
        """The value of a JavaScript expression on the page, by way of JSON."""
        dom = self._open(model.dump(graph or make_graph()) + """
        window.addEventListener("load", () => { document.body.dataset.value = JSON.stringify(%s); });
        """ % expression, query, window=window)
        self.assertIn("data-value", dom.first("body"), dom.err_text())
        return json.loads(dom.first("body")["data-value"])

    def test_the_progress_bar_has_a_row_of_its_own(self):
        """With every status on the page the bar keeps the width: the statuses are a row above it."""
        graph = make_graph()
        doing, review = _item("5", []), _item("6", [])
        doing.update(status="doing", stage=0)
        review.update(status="review", stage=2)
        graph["items"] += [doing, review]
        measure = """(() => {
          const at = id => document.getElementById(id).getBoundingClientRect();
          const names = Array.from(document.getElementById("legend").children, n => n.getBoundingClientRect().top);
          return {statuses: names.length, rows: new Set(names).size, legend: at("legend").height,
                  above: at("legend").bottom <= at("summary").top, bar: at("bar").width / innerWidth};
        })()"""
        for lang in ("en", "ru"):
            graph["lang"] = lang
            for window in ("1440,900", "1000,700"):
                with self.subTest(lang=lang, window=window):
                    got = self._eval(measure, graph, "?tab=graph", window)
                    self.assertEqual((got["statuses"], got["rows"], got["above"]), (6, 1, True), got)
                    self.assertGreater(got["legend"], 0, got)
                    self.assertGreater(got["bar"], 0.7, got)
        with self.subTest("a phone has no room for the statuses: they are in the panel"):
            got = self._eval(measure, graph, "?tab=graph", "600,800")
            self.assertEqual(got["legend"], 0, got)
            self.assertGreater(got["bar"], 0.4, got)
        with self.subTest("a graph with no items has no empty row above the bar"):
            graph["items"] = []
            around = """(() => {
              const at = q => document.querySelector(q).getBoundingClientRect();
              return [at("#summary").top - at(".overview").top, at(".overview").bottom - at("#summary").bottom];
            })()"""
            above, below = self._eval(around, graph, "?tab=graph", "1440,900")
            self.assertLess(abs(above - below), 2)  # the line under the row is 1 px

    def test_link_info_tells_tasks_and_pull_requests_by_the_address(self):
        links = [("", "https://github.com/o/r/pull/7/files"), ("Fix", "https://github.com/o/r/pull/7"),
                 ("", "https://gitlab.example.com/g/p/-/merge_requests/8"),
                 ("", "https://github.com/o/r/issues/9#issuecomment-1"),
                 ("", "https://jira.example.com/browse/SHOP-105"),
                 ("", "https://linear.app/team/issue/ENG-12/a-slug"), ("Doc", "https://x/doc"),
                 ("", "https://x/pull/latest"), ("Bad", "javascript:alert(1)//x/pull/1"),
                 ("Mail", "mailto:a@x?subject=/pull/2")]
        got = self._eval("%s.concat([null, {}, {href: 5}]).map(l => fmGraph.linkInfo(l))"
                         % json.dumps([{"label": a, "href": b} for a, b in links]))
        self.assertEqual([(x["kind"], x["name"]) for x in got],
                         [("pr", "#7"), ("pr", "#7"), ("pr", "!8"), ("task", "#9"),
                          ("task", "SHOP-105"), ("task", "ENG-12"), ("link", "Doc"),
                          ("link", "https://x/pull/latest"), ("link", "Bad"), ("link", "Mail"),
                          ("link", ""), ("link", ""), ("link", "")])
        self.assertEqual(got[1]["tip"], "Fix \u00b7 https://github.com/o/r/pull/7")

    def test_link_info_of_other_hosts_and_of_two_repositories(self):
        links = [("", "https://bitbucket.org/o/api/pull-requests/12/diff"), ("", "https://codeberg.org/o/web/pulls/12"),
                 ("", "https://dev.azure.com/o/p/_git/r/pullrequest/5"),
                 ("", "https://gitlab.example.com/g/one/-/merge_requests/3"),
                 ("", "https://gitlab.example.com/g/one/-/merge_requests/3#note_1"),
                 ("PR", "https://review.example.com/c/1"), ("mr !4", "https://review.example.com/c/2"),
                 ("PR rules", "https://x/doc"), ("PR", "javascript:alert(1)")]
        got = self._eval("fmGraph.linkInfos(%s)" % json.dumps([{"label": a, "href": b} for a, b in links]))
        self.assertEqual([(x["kind"], x["name"]) for x in got],
                         [("pr", "api #12"), ("pr", "web #12"), ("pr", "#5"), ("pr", "!3"), ("pr", "!3"),
                          ("pr", "PR"), ("pr", "mr !4"), ("link", "PR rules"), ("link", "PR")])
        self.assertEqual(self._eval("fmGraph.linkInfos(null)"), [])

    def _agent_text(self, key: str, lang: str, **item) -> str:
        graph = make_graph(lang)
        graph["task"]["key"] = key
        graph["items"][3].update(item)
        return self._eval("""fmGraph.agentText({graph: TASKGRAPH, item: TASKGRAPH.items[3], lang: "%s",
            met: d => d.id === "3", conflicts: [{id: "2", why: "one file"}]})""" % lang, graph)

    def test_agent_text(self):
        text = self._agent_text("SHOP-1", "en", title="Checkout", wait="Which bank?", summary="half",
                                details=["Cart, address.", "Use the client."],
                                links=[{"label": "x", "href": "https://github.com/o/r/pull/7"},
                                       {"label": "x", "href": "https://jira.example.com/browse/SHOP-105"},
                                       {"label": "Mockup", "href": "https://x/doc"}])
        self.assertEqual(text, "\n".join([
            "Take item 4 of the graph SHOP-1: Checkout",
            "Task: https://jira.example.com/browse/SHOP-105",
            "PR: https://github.com/o/r/pull/7",
            "Mockup: https://x/doc",
            "", "What to do:", "Cart, address.", "Use the client.",
            "", "Depends on: 2 (not ready yet), 3 (ready)",
            "Conflict with 2: one file",
            "Open question: Which bank?",
            "", "Keep the graph up to date:",
            "  started:             fm SHOP-1 start 4",
            "  finished a stage:    fm SHOP-1 next 4",
            "  opened a PR:         fm SHOP-1 set 4 link=URL",
            "  need my answer:      fm SHOP-1 ask 4 \"question\"",
            "  done:                fm SHOP-1 done 4"]))

    def test_agent_text_in_russian_quotes_a_key_with_a_space(self):
        text = self._agent_text("Мой граф", "ru", deps=[])
        self.assertTrue(text.startswith("Возьми пункт 4 графа Мой граф: Item 4\n"), text)
        self.assertIn('fm "Мой граф" start 4', text)
        self.assertNotIn("Зависит от", text)
        self.assertNotIn("Что сделать", text)

    def test_agent_text_has_no_shell_syntax_in_its_commands(self):
        """A key and an id can come from someone else's file, and the commands get pasted into a
        shell. PowerShell reads typographic quotes as quotes and drops the quotes around an
        argument of fm.cmd, so cmd.exe would run what follows & or |."""
        keys = ["a $(calc)", "x&calc", "x|calc", "x<y>z^", "a\u201d; calc #", "a\u201e\u201c\u2018`calc`",
                "a\"; calc", "%PATH%!x!", "a\u000fb\u202ec\u00a0d", "a\\", "'calc'", "a;calc", "(calc)", "{a,b}*?~="]
        graph = make_graph()
        got = self._eval("""%s.map(key => fmGraph.agentText({graph: {task: {key: key}}, lang: "en", met: () => true,
            item: Object.assign({}, TASKGRAPH.items[3], {id: key})}))""" % json.dumps(keys), graph)
        for key, text in zip(keys, got):
            commands = [line[23:] for line in text.split("Keep the graph up to date:\n")[1].splitlines()]
            self.assertEqual(len(commands), 5, key)
            for line in commands:
                self.assertRegex(line, r'^fm ([\w.-]+|"[\w ._/:#@+-]*") [a-z]+ ([\w.-]+|"[\w ._/:#@+-]*")'
                                       r'( link=URL| "question")?$', repr(key))
        self.assertIn('fm "Мой/граф: 2#1" start 4', self._agent_text("Мой/граф: 2#1", "ru"))
        # what is left must not name another graph: R&D is not RD
        self.assertIn('fm "R_D" start 4', self._agent_text("R&D", "ru"))

    def test_agent_text_names_the_folder_when_it_is_known(self):
        ask = """fmGraph.agentText({graph: {task: {key: "%s"}}, item: TASKGRAPH.items[0], lang: "en",
            met: () => true, %s}).split("\\n").filter((l, i) => !i || /start/.test(l))"""
        self.assertEqual(self._eval(ask % ("SHOP-1", 'task: "SHOP-2"')),
                         ["Take item 1 of the graph SHOP-1: Item 1", "  started:             fm SHOP-2 start 1"])
        self.assertEqual(self._eval(ask % ("", "")),
                         ["Take item 1 of the graph: Item 1", "  started:             fm TASK_FOLDER start 1"])
        # the page stands in the task folder, and a folder name wins over a key
        text = self._eval("[document.querySelector('#detail .agent pre').textContent, "
                          "decodeURIComponent(location.pathname).split('/').slice(-2)[0]]", query="#4")
        self.assertIn("fm %s start 4" % text[1], text[0])

    def test_agent_text_tells_an_answered_question(self):
        text = self._eval("""fmGraph.agentText({graph: TASKGRAPH, lang: "en", met: () => true, answered: true,
            item: Object.assign({}, TASKGRAPH.items[3], {wait: "Which bank?"})})""")
        self.assertIn("Open question: Which bank? (answered on the hub)", text)

    def test_lone_items(self):
        graph = make_graph()
        def state(i, status, **more):
            graph["items"].append(dict(_item(i, more.pop("deps", [])), status=status, **more))
        for i, status in (("d", "done"), ("t", "todo"), ("r", "review"), ("g", "doing"), ("w", "wait-me")):
            state(i, status)
        state("p", "todo", deps=[{"id": "1", "kind": "part"}])
        state("c1", "todo")
        state("c2", "todo")
        state("old1", "done")
        state("old2", "todo")
        graph["conflicts"] = [{"a": "c1", "b": "c2", "why": "x"}, {"a": "old1", "b": "old2", "why": "x"}]
        live = "c => ![c.a, c.b].some(id => TASKGRAPH.items.find(i => i.id === id).status === 'done')"
        ids = "fmGraph.loneItems(TASKGRAPH, %s).map(i => i.id)" % live
        self.assertEqual(self._eval(ids, graph), ["w", "g", "r", "t", "old2", "d", "old1"])
        graph["items"] = [i for i in graph["items"] if i["id"] in ("1", "2", "3", "4", "t")]
        graph["conflicts"] = []
        self.assertEqual(self._eval(ids, graph), [])

    FACTS = "Array.from(document.querySelectorAll('#detail .facts > *'), e => e.textContent)"

    def test_page_card_facts(self):
        graph = make_graph()
        graph["items"][3].update(
            details=["Cart, address."], files=["sessions/02-x/status.md"],
            links=[{"label": "Checkout", "href": "https://jira.example.com/browse/SHOP-105"},
                   {"label": "", "href": "https://github.com/o/r/pull/7"},
                   {"label": "Mockup", "href": "https://x/doc"},
                   {"label": "Trap", "href": "javascript:alert(1)//x/pull/1"}])
        self.assertEqual(self._eval(self.FACTS, graph, "#4"),
                         ["Task", "SHOP-105", "PR", "#7", "Links", "Mockup, Trap",
                          "Files", "sessions/02-x/status.md", "Group", "Group", "Session", "02-x"])
        card = "document.getElementById('detail').%s"
        self.assertIn("Description", self._eval(card % "innerText.replace(/DESCRIPTION/, 'Description')", graph, "#4"))
        self.assertIn("Cart, address.", self._eval(card % "textContent", graph, "#4"))
        self.assertEqual(self._eval("Array.from(document.querySelectorAll('#detail .facts a'), a => a.href)",
                                    graph, "#4")[:3],
                         ["https://jira.example.com/browse/SHOP-105", "https://github.com/o/r/pull/7",
                          "https://x/doc"])
        graph["items"][3]["links"] = [{"label": "Cost $& $1 <b>", "href": "https://x/pull/7?a=$&b='\""}]
        self.assertEqual(self._eval("document.querySelector('#detail .facts [title]').title", graph, "#4"),
                         "Cost $& $1 <b> \u00b7 https://x/pull/7?a=$&b='\"")

    def test_page_card_without_links(self):
        graph = make_graph()
        graph["items"][3].update(group=None, session=None)
        self.assertEqual(self._eval(self.FACTS, graph, "#4"),
                         ["Task", "no link", "PR", "not yet"])
        # nothing is missing in a finished item
        self.assertEqual(self._eval(self.FACTS, graph, "#1"), ["Group", "Group", "Session", "01-a"])

    def test_page_copy_for_the_agent(self):
        script = """
        window.addEventListener("load", () => {
          const said = [];
          Object.defineProperty(navigator, "clipboard", {configurable: true,
            value: {writeText: t => { said.push(t.split("\\n")[0]); return %s; }}});
          document.execCommand = () => false;
          document.querySelector("#detail [data-copy]").click();
          setTimeout(() => {
            document.body.dataset.value = JSON.stringify([said,
              document.querySelector("#detail [data-copy]").textContent,
              document.querySelector("#detail .agent details").open, String(getSelection()).split("\\n")[0]]);
          }, 100);
        });
        """
        graph, first = make_graph(), "Take item 4 of the graph K-1: Item 4"
        for answer, expect in (("Promise.resolve()", [[first], "Copied", False, ""]),
                               ("Promise.reject(new Error('no'))",
                                [[first], "Could not copy: the text is selected, press Ctrl+C", True, first])):
            dom = self._open(model.dump(graph) + script % answer, "#4")
            self.assertEqual(json.loads(dom.first("body")["data-value"]), expect)

    def test_page_offers_no_text_for_items_nobody_takes(self):
        graph = make_graph()
        graph["items"][2]["sub"] = {"hub": "abc"}
        has = "!!document.querySelector('#detail [data-copy]')"
        self.assertEqual([self._eval(has, graph, "#" + i) for i in "1234"], [False, True, False, True])

    LONE = """(() => {
      const at = n => n.getBoundingClientRect(), all = Array.from(document.querySelectorAll(".node"));
      const lone = all.filter(n => n.matches(".lone")), rest = all.filter(n => !n.matches(".lone"));
      const hit = all.some((a, i) => all.some((b, j) => { const p = at(a), q = at(b);
        return j > i && p.left < q.right - 1 && q.left < p.right - 1 && p.top < q.bottom - 1 && q.top < p.bottom - 1; }));
      const fold = document.querySelector(".fold");
      return {lone: lone.map(n => n.dataset.id), rest: rest.length, hit: hit, fold: fold && fold.textContent,
        below: !rest.length || Math.min(...lone.map(n => at(n).top)) > Math.max(...rest.map(n => at(n).bottom)),
        err: document.getElementById("err").textContent, scale: parseInt(document.getElementById("scale").textContent)};
    })()"""

    def _lone_graph(self, states: str, linked: bool = True) -> dict:
        graph = make_graph()
        if not linked:
            graph["items"] = []
        names = {"t": "todo", "d": "done", "g": "doing", "w": "wait-me", "r": "review"}
        for n, s in enumerate(states):
            graph["items"].append(dict(_item("L%d" % n, []), status=names[s],
                                       title="A rather long title of the item number %d to wrap" % n))
        return graph

    def test_page_gathers_unlinked_items(self):
        for query in ("?dir=lr", "?dir=tb"):
            got = self._eval(self.LONE, self._lone_graph("tdgwtd"), query)
            self.assertEqual((got["lone"], got["rest"], got["fold"].strip(), got["err"]),
                             (["L3", "L2", "L0", "L4"], 4, "\u25b8 Done: 2", ""), query)
            self.assertTrue(got["below"], got)
            self.assertFalse(got["hit"], got)

    def test_page_draws_a_dependency_cycle_beside_unlinked_items(self):
        graph = self._lone_graph("tt", linked=False)  # fm refuses a cycle, a hand edit does not
        graph["items"] += [_item("A", [{"id": "B"}]), _item("B", [{"id": "A"}])]
        for query in ("?dir=lr", "?dir=tb"):
            got = self._eval(self.LONE, graph, query)
            self.assertEqual((got["lone"], got["rest"], got["err"]), (["L0", "L1"], 2, ""), query)

    def test_page_with_no_links_at_all(self):
        got = self._eval(self.LONE, self._lone_graph("t" * 15, linked=False), "?dir=lr")
        self.assertEqual((len(got["lone"]), got["rest"], got["fold"], got["hit"], got["err"]),
                         (15, 0, None, False, ""))
        self.assertGreater(got["scale"], 60)
        got = self._eval(self.LONE, self._lone_graph("ddd", linked=False), "?dir=tb")
        self.assertEqual((got["lone"], got["fold"].strip(), got["err"]), ([], "\u25b8 Done: 3", ""))

    def test_page_unfolds_finished_unlinked_items(self):
        graph = self._lone_graph("tdd")
        press = """(() => { document.querySelector(".fold").%s; return %s; })()"""
        ids = "Array.from(document.querySelectorAll('.lone'), n => n.dataset.id)"
        key = "dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true}))"
        click = "dispatchEvent(new MouseEvent('click', {bubbles: true}))"
        for act in (click, key):
            self.assertEqual(self._eval(press % (act, ids), graph), ["L0", "L1", "L2"])
        # a link to a folded item opens the fold, and so does choosing it elsewhere on the page
        self.assertEqual(self._eval(ids, graph, "#L1"), ["L0", "L1", "L2"])
        graph["history"] = [{"rev": 1, "at": "2026-01-02T03:04:05", "msg": "done L2 status=done"}]
        self.assertEqual(self._eval(
            "(() => { document.querySelector('#changeList [data-go=\"L2\"]').click(); return %s; })()" % ids,
            graph), ["L0", "L1", "L2"])

    def _waves(self) -> dict:
        """Two waves, a frame of one item, a loose group; group "4" has the id of an item."""
        graph = make_graph()
        graph["groups"] = [{"id": "4", "title": "Wave <1>", "frame": 1}, {"id": "W2", "title": "Wave 2", "frame": 1, "after": ["4"]},
                           {"id": "ONE", "title": "Alone", "frame": 1}, {"id": "G", "title": "Group"}]
        rows = [("a", "4", "done", []), ("4", "4", "doing", []), ("b", "W2", "todo", ["4"]), ("c", "W2", "todo", ["b", "o"]),
                ("d", "W2", "wait-me", []), ("o", "ONE", "todo", []), ("x", "G", "todo", ["a"]), ("l1", "G", "todo", []), ("l2", None, "done", [])]
        graph["items"] = [dict(_item(i, [{"id": d} for d in deps]), group=g, status=s, stage=1 if s == "done" else -1)
                          for i, g, s, deps in rows]
        graph["conflicts"] = [{"a": "4", "b": "b", "why": "one file"}]
        return graph

    FRAMES = """(() => {
      const at = n => n.getBoundingClientRect(), all = q => Array.from(document.querySelectorAll(q));
      const over = (p, q) => p.left < q.right - 1 && q.left < p.right - 1 && p.top < q.bottom - 1 && q.top < p.bottom - 1;
      const inside = (p, q) => p.left >= q.left - 1 && p.right <= q.right + 1 && p.top >= q.top - 1 && p.bottom <= q.bottom + 1;
      const byId = {}, bad = []; TASKGRAPH.items.forEach(it => { byId[it.id] = it; });
      const frames = all(".frame"), nodes = all(".node").map(n => [n.dataset.id, at(n.querySelector(".box"))]);
      nodes.forEach(([a, p], i) => nodes.slice(i + 1).forEach(([b, q]) => { if (over(p, q)) bad.push(a + " over " + b); }));
      frames.forEach((f, i) => { const box = at(f.querySelector(".fbase"));
        frames.slice(i + 1).forEach(g => { if (over(box, at(g.querySelector(".fbase")))) bad.push("frame over frame"); });
        nodes.forEach(([id, p]) => {
          const mine = byId[id].group === f.dataset.frame && !f.matches(".folded");
          if (mine ? !inside(p, box) : over(p, box)) bad.push(id + " and frame " + f.dataset.frame);
        });
        const head = all(".frameHead").find(h => h.dataset.frame === f.dataset.frame);
        const texts = Array.from(head.querySelectorAll("text"), at);
        if (texts.some(t => !inside(t, box)) || over(texts[0], texts[1])) bad.push("title of " + f.dataset.frame);
      });
      return {frames: frames.map(f => f.dataset.frame + " " + f.getAttribute("class")), bad: bad, nodes: nodes.map(n => n[0]).sort().join(" "),
        waves: all(".edge.wave").map(e => e.dataset.fa + ">" + e.dataset.fb), gates: all(".gate").length,
        edges: all(".edge:not(.wave)").map(e => (e.dataset.a || "") + ">" + (e.dataset.b || "") + " " + e.getAttribute("class")).sort(),
        progress: all(".fprog").map(p => p.getAttribute("stroke-dasharray")),
        heads: all(".frameHead").map(h => Array.from(h.querySelectorAll("text"), t => t.textContent).join(" | ")),
        err: document.getElementById("err").textContent};
    })()"""

    def test_page_draws_frames(self):
        for query, window in (("?dir=lr", ""), ("?dir=tb", ""), ("?dir=lr", "420,900"), ("?dir=tb", "420,900")):
            got = self._eval(self.FRAMES, self._waves(), query, window)
            self.assertEqual((got["err"], got["bad"]), ("", []), query)
            self.assertEqual(got["frames"], ["4 frame f-doing", "W2 frame f-blocked"])
            self.assertEqual(got["nodes"], "4 a b c d l1 o x", "the finished unlinked one is folded")
            self.assertEqual((got["waves"], got["gates"], got["progress"]), (["4>W2"], 1, ["50 100"]))
            self.assertEqual(got["edges"], ["4>b edge unmet extra", "a>x edge met", "b>c edge unmet inner", "o>c edge unmet"])
        self.assertEqual(got["heads"][0], "Wave <1> | 1 / 2")
        self.assertRegex(got["heads"][1], r"^Wave 2 \| (waits for: Wave <1>  \u00b7  |waits for 1 more  \u00b7  |)0 / 3$")

    def test_page_draws_a_closed_wave(self):
        graph = self._waves()
        graph["items"][1]["status"] = "done"
        got = self._eval(self.FRAMES, graph)
        self.assertEqual((got["frames"], got["gates"]), (["4 frame f-done", "W2 frame f-wait-me"], 0))
        self.assertEqual(self._eval("TASKGRAPH.items.map(i => i.id + ' ' + i.state)", graph)[2:4], ["b ready", "c blocked"])

    def test_page_draws_any_frame(self):
        """An item outside between two of a frame, a cycle, many items, a frame without items."""
        graph = make_graph()
        graph["groups"] = [{"id": g, "title": "A long name of the frame " + g, "frame": 1, "after": a}
                           for g, a in (("P", []), ("Q", ["P", "NONE", "Q"]), ("NONE", ["P"]), ("BIG", ["Q"]), ("LOOP", []))]
        rows = [("p1", "P", []), ("out", None, ["p1"]), ("p2", "P", ["out"]), ("p3", "P", ["p1"]), ("p4", "P", ["p1", "p3"]),
                ("q1", "Q", ["in"]), ("q2", "Q", ["in", "p1"]), ("q3", "Q", []), ("in", None, []), ("end", None, ["q1", "q2", "q3", "b3"]),
                ("l1", "LOOP", ["l2"]), ("l2", "LOOP", ["l1"]), ("l3", "LOOP", ["l2", "end"])]
        rows += [("b%d" % n, "BIG", ["in"] if n in (5, 6) else []) for n in range(17)]
        graph["items"] = [dict(_item(i, [{"id": d} for d in deps]), group=g) for i, g, deps in rows]
        for query in ("?dir=lr", "?dir=tb"):
            got = self._eval(self.FRAMES, graph, query)
            self.assertEqual((got["err"], got["bad"]), ("", []), query)
            self.assertEqual(sorted(f.split()[0] for f in got["frames"]), ["BIG", "LOOP", "P", "Q"])
            self.assertEqual(sorted(got["waves"]), ["P>Q", "Q>BIG"])
            self.assertEqual(len(got["edges"]), 2 + 3 + 3 + 4 + 4 + 2)

    def test_page_frame_states(self):
        """The rule of the frames is the one of model.py: the same cases, all in one graph."""
        cases = json.loads((ROOT / "docs" / "hub" / "fixtures" / "frame-states.json").read_text(encoding="utf-8"))
        graph, states, closed = make_graph(), {}, set()
        graph.update(stages=["plan", "done"], groups=[], sessions=[], items=[], conflicts=[])
        for n, case in enumerate(cases):
            name = ("%d:%%s" % n).__mod__
            for g in case["groups"]:
                graph["groups"].append(dict(g, id=name(g["id"]), **({"after": [name(a) for a in g["after"]]} if "after" in g else {})))
            for it in case["items"]:
                graph["items"].append(dict(_item(name(it["id"]), []), **dict(
                    it, id=name(it["id"]), group=name(it["group"]) if it.get("group") else None,
                    deps=[dict(d, id=name(d["id"])) for d in it.get("deps", [])])))
            states.update({name(k): v for k, v in case["states"].items()})
            closed |= {name(g) for g in case["closed"]}
        got = self._eval("[TASKGRAPH.items.map(i => [i.id, i.state]), Array.from(fmGraph.frames(TASKGRAPH).values()).filter(f => f.closed).map(f => f.id)]", graph)
        self.assertEqual(dict(got[0]), states)
        self.assertEqual(set(got[1]), closed)
        own = next(c for c in cases if "own properties" in c["name"])  # as they are: a prefix would hide it
        graph.update(groups=own["groups"], items=[dict(_item(it["id"], []), **it) for it in own["items"]])
        got = self._eval("TASKGRAPH.items.map(i => [i.id, i.state])", graph)
        self.assertEqual(dict(got), own["states"])

    def test_page_waves_that_name_all_earlier_ones(self):
        """Forty waves in a strict order: one arrow to the next one each, and no wait for the picture."""
        graph = make_graph()
        graph.update(conflicts=[], groups=[{"id": "w%d" % n, "title": "Wave %d" % n, "frame": 1, "after": ["w%d" % k for k in range(n)]}
                                           for n in range(40)],
                     items=[dict(_item("%d-%d" % (n, k), []), group="w%d" % n) for n in range(40) for k in range(2)])
        waves = "Array.from(document.querySelectorAll('.edge.wave'), e => e.dataset.fa + '>' + e.dataset.fb)"
        self.assertEqual(sorted(self._eval(waves, graph)), sorted("w%d>w%d" % (n, n + 1) for n in range(39)))
        # wave 1 is closed before wave 0 is: only wave 0 holds wave 2, and its arrow says so
        for it in graph["items"]:
            if it["group"] == "w1":
                it.update(status="done", stage=5)
        self.assertIn("w0>w2", self._eval(waves, graph))

    def test_page_draws_a_dense_graph(self):
        """Every item waits for all the earlier ones: the search for fewer crossings must end in time."""
        graph = make_graph()
        graph.update(conflicts=[], groups=[], items=[_item("n%d" % n, [{"id": "n%d" % k} for k in range(n)]) for n in range(30)])
        self.assertEqual(self._eval("document.querySelectorAll('.edge').length", graph), 30 * 29 // 2)

    def test_page_extract_plan(self):
        """What the page shows before a group moves out is what fm works out: the same cases."""
        cases = json.loads((ROOT / "docs" / "hub" / "fixtures" / "extract-cases.json").read_text(encoding="utf-8"))
        graphs = [{"groups": c["groups"], "items": c["items"], "conflicts": c.get("conflicts_in", [])} for c in cases]
        got = self._eval("""%s.map(g => { const p = fmGraph.extractPlan(g, "W2"), ids = a => a.map(i => i.id);
          const title = id => g.groups.find(x => x.id === id).title;
          return {moved: ids(p.moved), inside: p.inside, waves: p.waves.map(title), doing: ids(p.doing),
            shared: p.shared.map(l => [l.a, l.b, l.stage]), stricter: p.stricter.map(l => [l.a, l.b, l.stage]),
            conflicts: p.conflicts.map(c => [c.a, c.b]), cycle: p.cycle && p.cycle.map(n => (n.frame ? "group " : "") + n.id)}; })"""
                         % json.dumps(graphs))
        for case, page in zip(cases, got):
            with self.subTest(case["name"]):
                self.assertEqual(page["cycle"], case.get("cycle"))
                if "cycle" not in case:
                    self.assertEqual({k: v for k, v in page.items() if k != "cycle"}, {k: case[k] for k in page if k != "cycle"})

    def test_page_shows_what_moves_to_a_subgraph(self):
        run = """(() => { const at = id => document.querySelector('.frameMove[data-move="' + id + '"]'), card = document.getElementById("detail");
          const text = q => Array.from(card.querySelectorAll(q), n => n.textContent), out = [];
          at("4").dispatchEvent(new MouseEvent("click", {bubbles: true}));
          out.push(text("h3"), text("h4"), text("li"), text("pre"));
          document.querySelector('.node[data-id="b"]').dispatchEvent(new MouseEvent("click", {bubbles: true})); out.push(text("h3"));
          at("W2").dispatchEvent(new KeyboardEvent("keydown", {key: "Enter", bubbles: true})); out.push(text("h3"), text("dd")[0]);
          document.dispatchEvent(new KeyboardEvent("keydown", {key: "Escape", bubbles: true})); out.push(card.hidden);
          return out.concat([Array.from(document.querySelectorAll(".frameMove"), n => n.dataset.move)]); })()"""
        got = self._eval(run, self._waves(), "?lang=en")
        self.assertEqual(got[0], ["Wave <1>"])
        self.assertEqual(got[1], ["! Become stricter", "! Conflicts", "! In progress now"])
        self.assertEqual(got[2], ["b waits for 4", "x waits for a", "4 / b", "4"])
        self.assertRegex(got[3][0], r"First show me what changes:\n  fm \S+ extract 4 --dry-run\nWhen I agree, move it:\n  fm \S+ extract 4\n")
        self.assertEqual(got[4:], [["b \u00b7 Item b"], ["Wave 2"], "b, c, d", True, ["4", "W2"]])

    def test_page_says_why_a_group_cannot_move(self):
        graph = self._waves()
        graph["items"].append(dict(_item("back", [{"id": "b"}])))
        next(it for it in graph["items"] if it["id"] == "d")["deps"] = [{"id": "back"}]
        got = self._eval("""(() => { document.querySelector('.frameMove[data-move="W2"]').dispatchEvent(new MouseEvent("click", {bubbles: true}));
          const card = document.getElementById("detail"); return [Array.from(card.querySelectorAll("h4, li"), n => n.textContent), card.querySelectorAll(".agent").length]; })()""", graph, "?lang=en")
        self.assertEqual(got, [["\u2717 It cannot move", "d waits for back", "back waits for b"], 0])

    def test_page_folds_frames(self):
        graph, ids = self._waves(), "Array.from(document.querySelectorAll('.node:not(.lone)'), n => n.dataset.id).join(' ')"
        fold = """(() => { const b = id => document.querySelector('.frameFold[data-fold="' + id + '"]'); const out = [];
          const note = () => out.push(%s, document.activeElement.dataset.fold || "", localStorage.getItem("fm-folded:" + location.pathname));
          b("4").dispatchEvent(new MouseEvent("click", {bubbles: true})); note();
          b("W2").dispatchEvent(new KeyboardEvent("keydown", {key: "Enter", bubbles: true})); note();
          out.push((%s));
          document.querySelector('.frameHead.folded[data-frame="4"] text').dispatchEvent(new MouseEvent("click", {bubbles: true})); note();
          return out; })()""" % (ids, self.FRAMES)
        got = self._eval(fold, graph)
        self.assertEqual(got[:6], ["b c d o x", "4", '["4"]', "o x", "W2", '["4","W2"]'])
        both = got[6]
        self.assertEqual((both["bad"], both["frames"]), ([], ["4 frame f-doing folded", "W2 frame f-blocked folded"]))
        self.assertEqual((both["waves"], both["edges"]), (["4>W2"], [">x edge met", "o> edge unmet"]), "arrows hold on to the line")
        self.assertEqual(got[7:], ["a 4 o x", "4", '["W2"]'])
        # the browser remembers it, and choosing an item inside opens the frame
        seed = 'localStorage.setItem("fm-folded:" + location.pathname, \'["W2"]\');'
        for hash_, want in (("", "a 4 o x"), ("#c", "a 4 b c d o x")):
            dom = self._open(model.dump(graph) + seed + """
            window.addEventListener("load", () => { document.body.dataset.value = JSON.stringify(%s); });""" % ids, hash_)
            self.assertEqual(json.loads(dom.first("body")["data-value"]), want, hash_)
        dom = self._open(model.dump(graph) + seed.replace('["W2"]', "{broken") + """
            window.addEventListener("load", () => { document.body.dataset.value = JSON.stringify(%s); });""" % ids)
        self.assertEqual(json.loads(dom.first("body")["data-value"]), "a 4 b c d o x")

    def test_page_shows_a_needless_arrow_only_for_its_items(self):
        shown = """Array.from(document.querySelectorAll(".edge")).filter(e => getComputedStyle(e).display !== "none" && e.matches(".hl"))
            .map(e => (e.dataset.a || e.dataset.fa) + ">" + (e.dataset.b || e.dataset.fb)).sort()"""
        self.assertEqual(self._eval("getComputedStyle(document.querySelector('.edge.extra')).display", self._waves()), "none")
        self.assertEqual(self._eval(shown, self._waves(), "#4"), ["4>b"])
        self.assertEqual(self._eval(shown, self._waves(), "#c"), ["4>W2", "b>c", "o>c"], "and what its wave waits for")

    def test_page_tells_what_a_wave_waits_for(self):
        graph = self._waves()
        self.assertIn("Wave 2 \u00b7 waits for: Wave <1>", self._eval(self.FACTS, graph, "#b"))
        self.assertIn("Its group waits for: Wave <1>", self._eval("document.querySelector('#detail .agent pre').textContent", graph, "#b"))
        self.assertNotIn("Its group", self._eval("document.querySelector('#detail .agent pre').textContent", graph, "#4"))
        self.assertIn("Wave 2 \u2190 Wave <1>", self._eval("document.getElementById('hints').textContent", graph))
        got = self._eval("Array.from(document.querySelectorAll('#list h2, #list .item > summary'), e => e.textContent)", graph, "?tab=list")
        self.assertEqual(got, [
            "Wave <1> \u00b7 1 / 2", "4 \u00b7 Item 4 In progress", "a \u00b7 Item a Done",
            "Wave 2 \u00b7 0 / 3 waits for: Wave <1>", "d \u00b7 Item d Waiting on you", "b \u00b7 Item b Waiting on others \u2014 waits for: 4 (done)",
            "c \u00b7 Item c Waiting on others \u2014 waits for: b (done), o (done)",
            "Alone \u00b7 0 / 1", "o \u00b7 Item o Ready to start \u2014 no session",
            "Ready to start \u00b7 2", "x \u00b7 Item x \u2014 no session", "l1 \u00b7 Item l1 \u2014 no session", "Done \u00b7 1", "l2 \u00b7 Item l2"])

    def test_page_renders_items(self):
        g = make_graph()
        g["task"]["rev"] = 7
        g["task"]["updated"] = "2026-01-02T03:04"
        dom = self._open_graph(g)
        self.assertEqual(sorted(dom.nodes()), ["1", "2", "3", "4"])
        self.assertEqual(dom.err_text(), "")
        self.assertEqual(dom.first("body").get("data-rev"), "7")
        self.assertIn("updated 2026-01-02 03:04", dom.text)

    def test_page_language_belongs_to_preferences(self):
        script = """
        window.addEventListener("load", () => {
          const prefs = document.getElementById("preferences");
          document.getElementById("settings").click();
          if (!prefs.open || document.querySelector("#info [data-lang]")) return;
          prefs.querySelector('[data-lang="ru"]').click();
          document.getElementById("closePrefs").click();
          document.body.dataset.language = document.documentElement.lang + ":" +
              localStorage.getItem("fm-lang") + ":" + String(prefs.open);
        });
        """
        dom = self._open(model.dump(make_graph()) + script, "?lang=en")
        self.assertEqual(dom.first("body").get("data-language"), "ru:ru:false")

    def test_graph_panels_leave_zoom_and_layout_unchanged(self):
        graph = make_graph()
        graph["conflicts"] = [
            {"a": "2", "b": "3", "why": "shared file"},
            {"a": "2", "b": "4", "why": "shared view"},
        ]
        script = """
        window.addEventListener("load", () => {
          const get = id => document.getElementById(id);
          const box = get("graph"), node = box.querySelector('.node[data-id="2"]');
          document.querySelector('[data-zoom="in"]').click();
          const position = () => JSON.stringify([box.clientWidth, box.clientHeight,
              box.querySelector("svg").getAttribute("viewBox"), node.getBoundingClientRect()]);
          const before = position();
          const steps = [];
          function check(id) {
            if (before === position() && !get(id).hidden) steps.push(id);
          }
          get("summary").click();
          check("info");
          get("attention").click();
          check("detail");
          get("conflicts").click();
          check("info");
          const line = box.querySelector('.cfl[data-b="4"]');
          line.dispatchEvent(new MouseEvent("click", {bubbles: true}));
          box.dispatchEvent(new MouseEvent("mouseleave"));
          const pair = Array.from(box.querySelectorAll(".node.alarm"), n => n.dataset.id).sort();
          const reason = get("hints").querySelector(".warning.current");
          if (pair.join() === "2,4" && line.classList.contains("on") &&
              reason.textContent.includes("shared view")) check("info");
          get("dismiss").click();
          if (before === position() && get("info").hidden && get("detail").hidden) steps.push("closed");
          get("theme").click();
          const result = steps.join(",") + ":" + get("completed").textContent;
          document.body.dataset.panels = result;
        });
        """
        dom = self._open(model.dump(graph) + script, "?lang=en&tab=graph")
        self.assertEqual(dom.err_text(), "")
        self.assertEqual(dom.first("body").get("data-panels"), "info,detail,info,info,closed:1 / 4")

    def test_page_brand_mark_and_tab_title(self):
        dom = self._open_graph(make_graph(), "?lang=en")
        icon = dom.first("link", rel="icon")
        self.assertIsNotNone(icon)
        self.assertTrue(icon["href"].startswith("data:image/svg+xml,"))
        self.assertIsNotNone(dom.first("svg", **{"class": "mark"}))
        self.assertIn("Task map K-1 · Flagman", dom.text)
        self.assertEqual(dom.err_text(), "")

    def test_page_conflict_between_columns_stays_between_items(self):
        # 2 and 3 are in different layers: the line joins the two boxes directly instead of
        # looping back past both, and its ends stay off the middle of the sides (arrow ports)
        g = make_graph()
        g["conflicts"] = [{"a": "3", "b": "2", "why": "both edit one file"}]
        for layout, w, h in (("lr", 212, 78), ("tb", 194, 78)):
            dom = self._open_graph(g, "?lang=en&dir=" + layout)
            self.assertEqual(dom.err_text(), "")
            at = {}
            for t, a in dom.tags:
                if t == "g" and "node" in _classes(a) and a.get("data-id") in ("2", "3"):
                    x, y = a["transform"].split("(")[1].rstrip(")").split(",")
                    at[a["data-id"]] = (float(x), float(y))
            xs, ys = [p[0] for p in at.values()], [p[1] for p in at.values()]
            path = dom.first("path", **{"class": "cf"})
            nums = [float(n) for n in path["d"].replace("M", " ").replace("C", " ")
                    .replace("L", " ").replace(",", " ").split()]
            for x, y in zip(nums[0::2], nums[1::2]):
                self.assertTrue(min(xs) - 1 <= x <= max(xs) + w + 1, (layout, x, path["d"]))
                self.assertTrue(min(ys) - 1 <= y <= max(ys) + h + 1, (layout, y, path["d"]))
                # not the middle of a box side, where dependency arrows enter and leave
                for bx, by in at.values():
                    if layout == "lr" and x in (bx, bx + w):
                        self.assertGreater(abs(y - (by + h / 2)), h * 0.35, (layout, y, path["d"]))
                    if layout == "tb" and y in (by, by + h):
                        self.assertGreater(abs(x - (bx + w / 2)), w * 0.35, (layout, x, path["d"]))
            label = dom.first("text", **{"class": "cflabel"})
            self.assertTrue(min(xs) <= float(label["x"]) <= max(xs) + w, (layout, label["x"]))

    def _fan_in_graph(self) -> dict:
        # Ten sources, three middle items and one wide sink that needs every source, as on a real
        # release graph. The data order is scrambled on purpose: the page has to find a good order.
        g = model.new_graph("K", "T", lang="en")
        src = ["S%d" % i for i in range(10)]
        g["items"] = [_item(s, []) for s in src]
        g["items"] += [_item("M1", [{"id": "S9", "note": ""}, {"id": "S0", "note": ""}]),
                       _item("M2", [{"id": "S1", "note": ""}, {"id": "S8", "note": ""}]),
                       _item("M3", [{"id": "S2", "note": ""}, {"id": "S7", "note": ""}]),
                       _item("SINK", [{"id": s, "note": ""} for s in src])]
        return g

    def _segments(self, dom: _Dom) -> list:
        """(edge index, horizontal?, fixed coordinate, low, high) for every straight piece of every arrow."""
        out = []
        paths = [a for t, a in dom.tags if t == "path" and "edge" in _classes(a)]
        for k, a in enumerate(paths):
            pts = []
            for cmd in a["d"].replace("M", "|M").replace("L", "|L").replace("Q", "|Q").split("|")[1:]:
                nums = [float(n) for n in cmd[1:].replace(",", " ").split()]
                pts.append((cmd[0], nums[-2], nums[-1]))
            for (c0, x0, y0), (c1, x1, y1) in zip(pts, pts[1:]):
                if c1 != "L" or (x0, y0) == (x1, y1):
                    continue
                if y0 == y1:
                    out.append((k, True, y0, min(x0, x1), max(x0, x1)))
                elif x0 == x1:
                    out.append((k, False, x0, min(y0, y1), max(y0, y1)))
        return out

    def test_page_wide_sink_arrows_keep_apart(self):
        # Every arrow gets its own port and its own track: no two arrows share a piece of line, and the
        # ten arrowheads on the sink stay at least 12 px apart.
        for layout in ("lr", "tb"):
            dom = self._open_graph(self._fan_in_graph(), "?dir=" + layout)
            self.assertEqual(dom.err_text(), "")
            segs = self._segments(dom)
            for i, s in enumerate(segs):
                for t in segs[i + 1:]:
                    if s[0] != t[0] and s[1] == t[1] and abs(s[2] - t[2]) < 0.5:
                        self.assertLessEqual(min(s[4], t[4]) - max(s[3], t[3]), 0.5, (layout, s, t))
            ends = []
            for t, a in dom.tags:
                if t == "path" and "edge" in _classes(a) and a.get("data-b") == "SINK":
                    x, y = a["d"].split("L")[-1].split(",")
                    ends.append(float(y) if layout == "lr" else float(x))
            self.assertEqual(len(ends), 10)
            ends.sort()
            self.assertGreaterEqual(min(b - a for a, b in zip(ends, ends[1:])), 12, (layout, ends))

    def test_page_orders_layers_to_avoid_crossings(self):
        # Two layers of a real release graph: a smoke test (N2) needs all ten items of the first layer, and
        # three more items need overlapping sets of them. Some crossings cannot be avoided (the best order
        # has 20); sorting by neighbours alone stops at 40, the search must get close to the minimum.
        needs = {"I12": ["I1", "N4"], "I3": ["I10", "I8", "I4"], "N1": ["I8", "I10"],
                 "I2": ["I6", "I8", "I10", "I4", "N6"],
                 "N2": ["I1", "I4", "I5", "I6", "I8", "I10", "N3", "N4", "N5", "N6"]}
        g = model.new_graph("K", "T", lang="en")
        g["items"] = [_item(s, []) for s in ("I1", "I4", "I10", "I5", "I8", "I6", "N3", "N4", "N5", "N6")]
        g["items"] += [_item(b, [{"id": a, "note": ""} for a in deps]) for b, deps in needs.items()]
        for layout in ("lr", "tb"):
            dom = self._open_graph(g, "?dir=" + layout)
            self.assertEqual(dom.err_text(), "")
            crossings = int(dom.first("div", id="graph").get("data-crossings"))
            self.assertLessEqual(crossings, 22, layout)

    def test_page_live_conflict_and_selection(self):
        # Active pairs have a permanent line, with extra emphasis on selection.
        g = make_graph()
        g["conflicts"] = [{"a": "3", "b": "2", "why": "both edit one file"}]
        plain = self._open_graph(g, "?lang=en")
        group = plain.first("g", **{"class": "cfl"})
        self.assertEqual(group["data-live"], "yes")
        marks = [a for t, a in plain.tags if t == "tspan" and "cfmark" in _classes(a)]
        self.assertEqual(len(marks), 2)
        selected = self._open_graph(g, "?lang=en#3")
        self.assertIsNotNone(selected.first("g", **{"class": "cfl on"}))
        other = self._open_graph(g, "?lang=en#1")
        self.assertIsNone(other.first("g", **{"class": "cfl on"}))

    def test_page_conflict_hint_only_while_both_items_are_open(self):
        g = make_graph()
        g["conflicts"] = [{"a": "3", "b": "2", "why": "both edit one file"}]
        self.assertIn("both edit one file", self._open_graph(g, "?lang=en").text)
        g["items"][2]["status"] = "done"  # one side done: nothing left to coordinate
        dom = self._open_graph(g, "?lang=en")
        self.assertEqual(dom.err_text(), "")
        self.assertNotIn("data-live", dom.first("g", **{"class": "cfl"}))
        self.assertIsNone(dom.first("tspan", **{"class": "cfmark"}))
        self.assertNotIn("should not run without an agreement", dom.text)
        g["items"][1]["status"] = "done"  # both done
        self.assertNotIn("should not run without an agreement", self._open_graph(g, "?lang=en").text)

    def test_page_states(self):
        nodes = self._open_graph(make_graph()).nodes()
        self.assertIn("st-ready", nodes["3"])
        self.assertIn("st-blocked", nodes["4"])
        self.assertIn("st-wait-me", nodes["2"])
        self.assertIn("st-done", nodes["1"])

    def test_page_recent_changes(self):
        # Newest first, the item id after the command word is a chip, an old graph has no block.
        g = make_graph()
        g["history"] = [{"rev": k, "at": "2026-01-02T03:%02d:00" % k, "msg": "set 3 summary=step %d" % k}
                        for k in range(1, 21)]
        g["history"].append({"rev": 21, "at": "2026-01-02T04:00:00", "msg": "created group G"})
        dom = self._open_graph(g, "?lang=en")
        self.assertEqual(dom.err_text(), "")
        self.assertIsNone(dom.first("details", id="changes").get("hidden"))
        self.assertIn("Recent changes", dom.text)
        self.assertIn("01-02 04:00created group G rev 21", dom.text)
        self.assertLess(dom.text.index("rev 21"), dom.text.index("rev 20"))
        self.assertIn("summary=step 7", dom.text)
        self.assertNotIn("summary=step 6", dom.text)  # 15 shown
        self.assertIsNotNone(dom.first("span", **{"class": "chip", "data-go": "3"}))
        old = self._open_graph(make_graph(), "?lang=ru")
        self.assertIsNotNone(old.first("details", id="changes").get("hidden"))
        self.assertEqual(old.err_text(), "")

    def test_page_review_status(self):
        g = make_graph()
        g["items"][2]["status"] = "review"
        dom = self._open_graph(g, "?lang=ru")
        self.assertIn("st-review", dom.nodes()["3"])
        self.assertIn("На ревью", dom.text)
        self.assertIn("ждут ревью или мерджа", dom.text)
        self.assertEqual(dom.err_text(), "")
        en = self._open_graph(g, "?lang=en")
        self.assertIn("In review", en.text)
        self.assertIn("waiting for review or merge", en.text)
        self.assertEqual(en.err_text(), "")

    def _session_badges(self, dom: _Dom) -> list[str]:
        start = next(i for i, (t, a) in enumerate(dom.tags) if a.get("id") == "sessions")
        badges = [c for t, a in dom.tags[start + 1:] if t == "span" and "badge" in _classes(a)
                  for c in _classes(a) if c.startswith("b-")]
        return badges[:2]  # the two sessions of make_graph() come first

    def test_page_session_state_follows_items(self):
        g = make_graph()
        g["sessions"][0]["state"] = "done"  # stale hand-set value is ignored
        self.assertEqual(self._session_badges(self._open_graph(g)), ["b-todo", "b-wait-me"])
        g["items"][2]["status"] = "doing"
        g["items"][1]["status"] = "done"
        self.assertEqual(self._session_badges(self._open_graph(g)), ["b-doing", "b-todo"])
        g["items"][2]["status"] = "done"
        g["items"][3]["status"] = "review"
        self.assertEqual(self._session_badges(self._open_graph(g)), ["b-done", "b-review"])

    def test_page_stage_pipe_marks_reached_stages(self):
        # `stage` is the last stage reached: item 2 is at stage 1, so stages 0-1 are done
        # and stage 2 is the one in progress, the same as the dots on the graph node.
        dom = self._open_graph(make_graph(), "#2")
        start = next(i for i, (t, a) in enumerate(dom.tags)
                     if t == "div" and "pipe" in _classes(a))
        spans = [a.get("class", "") for t, a in dom.tags[start + 1:] if t == "span"][:6]
        self.assertEqual(spans, ["done", "done", "cur", "", "", ""])

    def test_page_lang_en(self):
        en = self._open_graph(make_graph("ru"), "?lang=en")
        self.assertEqual(en.first("html").get("lang"), "en")
        self.assertIn("Waiting on you", en.text)
        self.assertNotIn("Ждёт тебя", en.text)
        self.assertEqual(en.err_text(), "")

        ru = self._open_graph(make_graph("ru"))
        self.assertEqual(ru.first("html").get("lang"), "ru")
        self.assertIn("Ждёт тебя", ru.text)
        self.assertNotIn("Waiting on you", ru.text)

        # No query and nothing stored: the graph's own lang decides.
        data_en = self._open_graph(make_graph("en"))
        self.assertEqual(data_en.first("html").get("lang"), "en")
        self.assertIn("Waiting on you", data_en.text)

    def test_page_reload_on_rev(self):
        first = make_graph()
        first["task"]["rev"] = 1
        later = make_graph()
        later["task"]["rev"] = 2
        later["items"].append(_item("5", [{"id": "3", "note": ""}]))
        data_js = _fixture_reload(first, json.dumps(later, ensure_ascii=False))
        dom = self._open(data_js, "?poll=500&dir=tb#3", budget_ms=4000)
        self.assertEqual(dom.err_text(), "")
        self.assertEqual(dom.first("body").get("data-rev"), "2")
        nodes = dom.nodes()
        self.assertEqual(sorted(nodes), ["1", "2", "3", "4", "5"])
        self.assertIn("sel", nodes["3"])
        self.assertIn("on", _classes(dom.first("button", data_dir="tb")))
        self.assertNotIn("on", _classes(dom.first("button", data_dir="lr")))

    def test_page_reload_keeps_zoom(self):
        # The second run of the data script zooms the graph with the wheel (as the user would) and
        # records the viewBox, then hands over rev 2: the redraw keeps that viewBox, no fit().
        first = make_graph()
        first["task"]["rev"] = 1
        later = make_graph()
        later["task"]["rev"] = 2
        later["items"].append(_item("5", [{"id": "3", "note": ""}]))
        zoom = ('if (window.__tgLoads === 2) {\n'
                ' var box = document.getElementById("graph"), r = box.getBoundingClientRect();\n'
                ' box.dispatchEvent(new WheelEvent("wheel", {deltaY: -400, clientX: r.left + 40,\n'
                '   clientY: r.top + 40, bubbles: true, cancelable: true}));\n'
                ' document.body.setAttribute("data-vb",\n'
                '   box.querySelector("svg").getAttribute("viewBox"));\n'
                '}\n')
        data_js = _fixture_reload(first, json.dumps(later, ensure_ascii=False))
        data_js = data_js.replace("\nwindow.TASKGRAPH", "\n" + zoom + "window.TASKGRAPH", 1)
        dom = self._open(data_js, "?poll=500", budget_ms=3000)
        self.assertEqual(dom.err_text(), "")
        body = dom.first("body")
        self.assertEqual(body.get("data-rev"), "2")
        self.assertEqual(len(dom.nodes()), 5)
        self.assertTrue(body.get("data-vb"))
        graph_svg = dom.first("svg", **{"class": "diagram"})
        self.assertEqual(graph_svg.get("viewbox"), body.get("data-vb"))

    def test_page_keeps_data_when_reload_fails(self):
        # Later runs of the data script throw, as a half-written file would:
        # the old data stays and no error is shown.
        first = make_graph()
        first["task"]["rev"] = 1
        data_js = _fixture_reload(first, '(function () { throw new Error("half-written"); })()')
        dom = self._open(data_js, "?poll=500", budget_ms=3000)
        self.assertEqual(dom.err_text(), "")
        self.assertEqual(dom.first("body").get("data-rev"), "1")
        self.assertEqual(sorted(dom.nodes()), ["1", "2", "3", "4"])

    def test_page_unsafe_links_and_hostile_title(self):
        g = make_graph()
        g["task"]["links"] = [{"label": "bad-task-link", "href": "javascript:alert(1)"},
                              {"label": "good-task-link", "href": "https://example.com/t"}]
        g["task"]["title"] = '<img src=x onerror=alert(2)>'
        item = g["items"][2]
        item["title"] = '<img src=x onerror=alert(3)>'
        item["links"] = [{"label": "bad-item-link", "href": " JaVa\tScript:alert(4)"},
                         {"label": "data-link", "href": "data:text/html,x"},
                         {"label": "mail-link", "href": "mailto:a@b.c"}]
        item["files"] = ["vbscript:msgbox(5)", "notes/readme.md"]
        dom = self._open_graph(g, "#3")
        self.assertEqual(dom.err_text(), "")
        self.assertIsNone(dom.first("img"))
        self.assertIn("<img src=x onerror=alert(3)>", dom.text)
        hrefs = [a.get("href", "") for t, a in dom.tags if t == "a"]
        self.assertFalse([h for h in hrefs if "script" in h.lower() or h.startswith("data:")],
                         hrefs)
        self.assertIn("https://example.com/t", hrefs)
        self.assertIn("mailto:a@b.c", hrefs)
        self.assertIn("notes/readme.md", hrefs)
        for label in ("bad-task-link", "bad-item-link", "data-link", "vbscript:msgbox(5)"):
            self.assertIn(label, dom.text)

    def test_page_subgraph_link_goes_to_the_hub(self):
        g = make_graph()
        g["items"][2]["sub"] = {"hub": "abc123"}
        folder = Path(tempfile.mkdtemp(prefix="fm-page-"))
        self.addCleanup(shutil.rmtree, folder, True)
        page = PAGE.read_text(encoding="utf-8").replace(
            '<meta name="flagman-hub" content="">',
            '<meta name="flagman-hub" content="https://hub.example.com/">', 1)
        (folder / "taskgraph.html").write_bytes(page.encode("utf-8"))
        (folder / "taskgraph.js").write_bytes(model.dump(g).encode("utf-8"))
        dom = _Dom(dump_dom(folder / "taskgraph.html", "?lang=en#3", 2000))
        self.assertEqual(dom.err_text(), "")
        hrefs = [a.get("href", "") for t, a in dom.tags if t == "a"]
        self.assertIn("https://hub.example.com/g/abc123", hrefs)
        self.assertIn("Subgraph", dom.text)

    def test_page_link_from_graph_written_by_fm(self):
        # the whole way: hub configured, `fm sub` writes the data, `fm open` writes the page copy;
        # the graph file never holds the hub address, the page links to the hub all the same
        import io
        from unittest import mock
        from taskgraph import cli, hubhome
        home = Path(tempfile.mkdtemp(prefix="fm-home-"))
        self.addCleanup(shutil.rmtree, home, True)
        env = dict(os.environ, HOME=str(home), USERPROFILE=str(home))
        folder = home / ".tasks" / "T"
        folder.mkdir(parents=True)
        (folder / "taskgraph.js").write_bytes(model.dump(make_graph()).encode("utf-8"))
        with mock.patch.dict(os.environ, env, clear=True):
            hubhome.save_config({"hub": "https://hub.example.com/"})
            for args in (["sub", "3", "abc123"], ["open", "--no-browser"], ["start", "1"]):
                code = cli.main([str(folder)] + args, out=io.StringIO(), err=io.StringIO())
                self.assertEqual(code, 0, args)
        data = (folder / "taskgraph.js").read_text(encoding="utf-8")
        self.assertNotIn("hub.example.com", data)
        self.assertNotIn('"hub": "http', data)
        dom = _Dom(dump_dom(folder / "taskgraph.html", "?lang=en#3", 2000))
        self.assertEqual(dom.err_text(), "")
        hrefs = [a.get("href", "") for t, a in dom.tags if t == "a"]
        self.assertIn("https://hub.example.com/g/abc123", hrefs)

    def test_page_subgraph_without_hub_shows_the_folder_name(self):
        g = make_graph()
        g["items"][2]["sub"] = {"task": "child-task"}
        dom = self._open_graph(g, "?lang=ru#3")
        self.assertEqual(dom.err_text(), "")
        self.assertIn("Подграф", dom.text)
        self.assertIn("child-task", dom.text)
        self.assertFalse([a for t, a in dom.tags if t == "a" and "child-task" in a.get("href", "")])

    def test_page_subgraph_hub_id_without_a_hub_address_is_plain_text(self):
        g = make_graph()
        g["items"][2]["sub"] = {"hub": "abc123"}
        dom = self._open_graph(g, "?lang=en#3")
        self.assertIn("abc123", dom.text)
        self.assertFalse([a for t, a in dom.tags if t == "a" and "abc123" in a.get("href", "")])

    def _wait_hint(self, graph: dict, lang: str) -> str:
        """The "Waiting on you" sentence of the hints, up to its full stop."""
        dom = self._open_graph(graph, "?lang=" + lang)
        self.assertEqual(dom.err_text(), "")
        # the status bar also has "Waiting on you: 1", glued to the next label without a space
        found = re.search(r"(Ждут тебя|Waiting on you): \d+ [^.]*\.", dom.text)
        self.assertIsNotNone(found, dom.text)
        return found.group(0)

    def test_page_wait_hint_one_item_one_session(self):
        # make_graph: item 2 of session 02 waits on the user
        g = make_graph()
        self.assertEqual(self._wait_hint(g, "ru"), "Ждут тебя: 1 в 1 сессии: 02 (2).")
        self.assertEqual(self._wait_hint(g, "en"), "Waiting on you: 1 in 1 session: 02 (2).")

    def test_page_wait_hint_several_sessions(self):
        g = make_graph()
        g["items"][2]["status"] = "wait-me"  # item 3, session 01
        g["items"][3]["status"] = "wait-me"  # item 4, session 02
        self.assertEqual(self._wait_hint(g, "ru"),
                         "Ждут тебя: 3 в 2 сессиях, каждое действие снимает с паузы свою: 02 (24), 01 (3).")
        self.assertEqual(self._wait_hint(g, "en"),
                         "Waiting on you: 3 in 2 sessions, each action unblocks its own: 02 (24), 01 (3).")

    def test_page_wait_hint_items_without_a_session(self):
        g = make_graph()
        g["items"][2]["status"] = "wait-me"
        g["items"][2]["session"] = None
        self.assertEqual(self._wait_hint(g, "ru"), "Ждут тебя: 2 в 1 сессии: 02 (2); без сессии: 3.")
        self.assertEqual(self._wait_hint(g, "en"), "Waiting on you: 2 in 1 session: 02 (2); no session: 3.")
        g["items"][1]["session"] = None  # nobody waiting has a session
        self.assertEqual(self._wait_hint(g, "ru"), "Ждут тебя: 2 без сессии: 23.")
        self.assertEqual(self._wait_hint(g, "en"), "Waiting on you: 2 no session: 23.")

    def test_page_wait_count_in_tab_title_and_favicon(self):
        # make_graph has one item waiting on the user (2).
        dom = self._open_graph(make_graph(), "?lang=en")
        self.assertIn("(1) Task map K-1 · Flagman", dom.text)
        self.assertIn("%3Ccircle", dom.first("link", rel="icon")["href"])
        self.assertEqual(dom.err_text(), "")

        g = make_graph()
        g["items"][2]["status"] = "wait-me"
        self.assertIn("(2) Task map K-1 · Flagman", self._open_graph(g, "?lang=en").text)

        g["items"][1]["status"] = "doing"
        g["items"][2]["status"] = "doing"
        quiet = self._open_graph(g, "?lang=en")
        self.assertNotIn("(", quiet.text.split("Flagman")[0])
        self.assertIn("Task map K-1 · Flagman", quiet.text)
        self.assertNotIn("%3Ccircle", quiet.first("link", rel="icon")["href"])

    def test_page_wait_count_follows_reload(self):
        first = make_graph()
        first["task"]["rev"] = 1
        later = make_graph()
        later["task"]["rev"] = 2
        later["items"][2]["status"] = "wait-me"
        dom = self._open(_fixture_reload(first, json.dumps(later, ensure_ascii=False)),
                         "?poll=500&lang=en", budget_ms=4000)
        self.assertEqual(dom.first("body").get("data-rev"), "2")
        self.assertIn("(2) Task map K-1 · Flagman", dom.text)

    # A stand-in for the browser's Notification that records the last one in body[data-note],
    # and a page that is not focused, as in a background tab.
    FAKE_NOTIFY = ("window.Notification = function (t, o) {"
                   " document.body.setAttribute('data-note', t + '|' + o.body); };\n"
                   "window.Notification.permission = 'granted';\n"
                   "window.Notification.requestPermission = function () {"
                   " return Promise.resolve('granted'); };\n"
                   "document.hasFocus = function () { return false; };\n")

    def _open_notify(self, enabled: bool) -> _Dom:
        first = make_graph()
        first["task"]["rev"] = 1
        later = make_graph()
        later["task"]["rev"] = 2
        later["items"][2]["status"] = "wait-me"
        later["items"][2]["wait"] = "pick a name"
        pref = "localStorage.setItem('fm-notify', '%s');\n" % ("1" if enabled else "0")
        data_js = (self.FAKE_NOTIFY + pref
                   + _fixture_reload(first, json.dumps(later, ensure_ascii=False)))
        return self._open(data_js, "?poll=500&lang=en", budget_ms=4000)

    def test_page_notifies_when_an_item_newly_waits(self):
        dom = self._open_notify(True)
        self.assertEqual(dom.err_text(), "")
        self.assertEqual(dom.first("body").get("data-rev"), "2")
        # Only item 3 is new: item 2 already waited at the first render, which never notifies.
        self.assertEqual(dom.first("body").get("data-note"),
                         "Waiting on you · K-1 · Flagman|3 · Item 3 — pick a name")
        self.assertIn("on", _classes(dom.first("button", id="notify")))

    def test_page_notifications_off_by_default(self):
        dom = self._open_notify(False)
        self.assertEqual(dom.first("body").get("data-rev"), "2")
        self.assertIsNone(dom.first("body").get("data-note"))
        button = dom.first("button", id="notify")
        self.assertNotIn("on", _classes(button))
        self.assertNotIn("hidden", button)

    def test_page_empty_graph(self):
        dom = self._open_graph(model.new_graph("K", "T", "ru"))
        self.assertEqual(dom.nodes(), {})
        self.assertEqual(dom.err_text(), "")
        self.assertEqual(dom.first("body").get("data-rev"), "0")
        self.assertIn("Пунктов пока нет", dom.text)


if __name__ == "__main__":
    unittest.main()
