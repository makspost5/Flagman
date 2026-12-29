"""The live demo of the hub (tools/demo_hub.py, tools/demo_hub.js): sample data a hub would
serve, the hub's real pages under a folder, and the API stand-in in the browser."""
from __future__ import annotations

import functools
import http.server
import importlib.util
import re
import tempfile
import threading
import time
import unittest
from pathlib import Path

from tests import helpers  # puts plugin/scripts on sys.path
from tests.browser import find_browser, run_headless
from tests.test_hub_protocol import snapshot_problems
from taskgraph import hubhome, hubstate

ROOT = Path(__file__).resolve().parent.parent
STATIC = ROOT / "hub" / "web" / "static"


def _load(name: str):
    spec = importlib.util.spec_from_file_location(name, ROOT / "tools" / (name + ".py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


demo_site = _load("demo_site")
demo_hub = _load("demo_hub")


@functools.lru_cache(maxsize=1)
def frames():
    return demo_site.record((ROOT / "examples" / "demo" / "scenario.txt").read_text(encoding="utf-8"))


class ParseTests(unittest.TestCase):
    BASE = 'person me "Me" me\ngraph T-1 id=t1 owner=me ago=5\n> start\nfm T-1 init "Task"\n'

    def test_parse_reads_people_graphs_and_entries(self):
        people, graphs = demo_hub.parse(self.BASE + "entry - comment me web: hello\n")
        self.assertEqual(people, [{"login": "me", "name": "Me", "me": True}])
        self.assertEqual(graphs[0]["revs"][0]["entries"],
                         [{"item": None, "kind": "comment", "author": "me", "via": "web", "body": "hello"}])

    def test_parse_refuses_what_it_cannot_build(self):
        for text in (
            self.BASE + "fm T-2 add A \"x\"\n",                       # another graph's key
            self.BASE + "entry - hide me web: x\n",                  # not a kind a person writes
            self.BASE + "entry - comment nobody web: x\n",           # an unknown author
            'person me "Me" me\ngraph T-1 id=T1 owner=me ago=5\n',   # not a graph id
            'person me "Me"\ngraph T-1 id=t1 owner=me ago=5\n',      # nobody signed in
            self.BASE + "rm -rf /\n",
        ):
            with self.subTest(text=text.splitlines()[-1]), self.assertRaises(ValueError):
                demo_hub.parse(text)


class DataTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.data = demo_hub.build_data(frames())

    def test_snapshots_are_what_the_hub_accepts(self):
        for g in self.data["graphs"]:
            with self.subTest(graph=g["id"]):
                self.assertEqual(snapshot_problems(g["snapshot"]), [])

    def test_entries_follow_who_may_write_what(self):
        for g in self.data["graphs"]:
            for e in g["entries"]:
                with self.subTest(graph=g["id"], seq=e["seq"]):
                    if e["via"] == "agent":
                        self.assertEqual(e["author"], g["owner"])
                        self.assertIn(e["kind"], {"decision", "question", "answer", "handoff", "blocker"})
                    else:
                        self.assertIn(e["kind"], {"answer", "comment"})
            self.assertEqual([e["seq"] for e in g["entries"]], list(range(1, len(g["entries"]) + 1)))

    def test_wait_since_and_history_match_the_snapshot(self):
        for g in self.data["graphs"]:
            items = {it["id"]: it for it in g["snapshot"]["items"]}
            waiting = {i for i, it in items.items() if it["status"] == "wait-me"}
            self.assertEqual(set(g["wait_since"]), waiting, g["id"])
            for iid, changes in g["history"].items():
                self.assertEqual(changes[0]["to"], demo_hub._state(items[iid]), (g["id"], iid))
                self.assertEqual([c["rev"] for c in changes], sorted((c["rev"] for c in changes), reverse=True))

    def test_wait_since_is_the_journal_when_the_question_was_asked(self):
        text = ('person me "Me" me\ngraph T-1 id=t1 owner=me ago=5\n'
                '> start\nfm T-1 init "Task"\nfm T-1 add A "One"\nfm T-1 add B "Two"\n'
                'entry - decision me agent: first\n'
                '> A asks\nfm T-1 ask A "Which way?"\nentry A question me agent: which way\n'
                'entry - decision me agent: third\n'
                '> B asks, A the same\nfm T-1 ask B "Now?"\nentry - decision me agent: fourth\n'
                '> A asks again\nfm T-1 ask A "Which way now?"\n')
        g = demo_hub.build_data(frames(), text)["graphs"][0]
        self.assertEqual(g["wait_since"], {"A": 4, "B": 3})  # A asked anew after entry 4
        text += '> A answered\nfm T-1 start A\nentry - decision me agent: fifth\n> A asks the same\nfm T-1 ask A "Which way now?"\n'
        g = demo_hub.build_data(frames(), text)["graphs"][0]
        self.assertEqual(g["wait_since"], {"A": 5, "B": 3})  # left wait-me and came back

    def test_an_empty_question_is_no_question(self):
        self.assertEqual(demo_hub._wait({"wait": ""}), demo_hub._wait({}))
        self.assertEqual(demo_hub._wait({"wait": None}), demo_hub._wait(None))
        self.assertNotEqual(demo_hub._wait({"wait": "Now?"}), demo_hub._wait({}))

    def test_the_demo_shows_what_the_hub_is_for(self):
        graphs = self.data["graphs"]
        self.assertTrue(any(g["archived"] for g in graphs), "a graph in the archive")
        self.assertTrue(any(g["wait_since"] and g["owner"] == self.data["me"] for g in graphs), "a question for you")
        self.assertTrue(any(it.get("sub") for g in graphs for it in g["snapshot"]["items"]), "a subgraph")
        done = [g for g in graphs if all(it["status"] == "done" for it in g["snapshot"]["items"])]
        self.assertTrue(any(not g["archived"] for g in done), "a completed graph to hide")


class BuildTests(unittest.TestCase):
    def test_building_the_demo_publishes_nothing(self):
        """fm publishes a new graph by itself; the demo's graphs are not the builder's work."""
        with tempfile.TemporaryDirectory() as home:
            helpers.clean_env(self, Path(home))
            hubhome.save_config({"hub": "http://127.0.0.1:9"})
            hubhome.save_credentials("http://127.0.0.1:9", {"id": "u_1", "login": "ivan", "name": None}, "a", "r", time.time() + 3000)
            demo_hub.build_data(demo_site.record((ROOT / "examples" / "demo" / "scenario.txt").read_text(encoding="utf-8")))
            self.assertEqual(hubstate.load_registry(), [])

    def test_build_writes_the_pages_under_a_folder(self):
        with tempfile.TemporaryDirectory() as tmp:
            data = demo_hub.build(Path(tmp) / "hub", frames())
            pages = [Path(tmp) / "hub" / "index.html"] + [Path(tmp) / "hub" / "g" / g["id"] / "index.html"
                                                          for g in data["graphs"]]
            for page in pages:
                html = page.read_text(encoding="utf-8")
                with self.subTest(page=page.parent.name):
                    self.assertNotRegex(html, r'(href|src)="/')
                    self.assertLess(html.index("demo_hub.js"), html.index("profile.js"))
                    for ref in re.findall(r'(?:href|src)="([^"?#]+)"', html):
                        # sign-in: nobody signs in to the demo (demo_hub.js stops the link)
                        if not ref.startswith(("http", "mailto")) and ref != "signin":
                            self.assertTrue((page.parent / ref).exists(), ref)
            hub_data = (Path(tmp) / "hub" / "hub-data.js").read_text(encoding="utf-8")
        self.assertNotIn("</script", hub_data)

    def test_hub_pages_ask_for_every_path_under_their_root(self):
        """A path the pages build without ROOT works on the hub but breaks the demo."""
        for name in ("graph.js", "index.js", "profile.js"):
            code = (STATIC / name).read_text(encoding="utf-8")
            with self.subTest(script=name):
                self.assertIn('const ROOT = document.documentElement.dataset.root || "";', code)
                bare = [m.group(0) for m in re.finditer(r'[^\w.]("/(api|g/|signin|tokens|device|auth|\?))', code)
                        if not code[:m.start() + 1].rstrip().endswith("ROOT +")]
                self.assertEqual(bare, [])


class _Quiet(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *args):
        pass


@unittest.skipUnless(find_browser(), "no Chromium-based browser found")
class BrowserTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        site = Path(cls.tmp.name) / "Flagman"  # served under a folder, as on GitHub Pages
        demo_site.build(site)
        (site / "hub" / "check.html").write_text(CHECK, encoding="utf-8")
        (site / "hub" / "share.html").write_text(SHARE, encoding="utf-8")
        (site / "hub" / "share-list.html").write_text(SHARE_LIST, encoding="utf-8")
        (site / "hub" / "rows.html").write_text(ROWS, encoding="utf-8")
        handler = functools.partial(_Quiet, directory=cls.tmp.name)
        cls.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()
        cls.base = "http://127.0.0.1:%d/Flagman/hub/" % cls.server.server_address[1]

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()
        cls.tmp.cleanup()

    def dom(self, path: str, budget_ms: int = 3000) -> str:
        res = run_headless(["--virtual-time-budget=%d" % budget_ms, "--lang=en-US", "--dump-dom", self.base + path])
        return res.stdout.decode("utf-8", errors="replace")

    def test_overview_lists_the_graphs(self):
        dom = self.dom("")
        for title in ("Web shop release", "Refunds", "Move CI to the new runners"):
            self.assertIn(title, dom)
        self.assertNotIn("Q3 data cleanup", dom)  # archived
        self.assertIn('id="fm-hub-demo"', dom)

    def test_graph_page_shows_the_graph(self):
        dom = self.dom("g/shop1/")
        self.assertIn("Checkout flow", dom)
        self.assertRegex(dom, r'id="err"[^>]*hidden')

    def test_graph_page_offers_to_share(self):
        dom = self.dom("g/shop1/")
        self.assertRegex(dom, r'<button id="share"(?![^>]*hidden)[^>]*>')

    def test_the_progress_bar_has_a_row_of_its_own(self):
        dom = self.dom("rows.html", budget_ms=8000)
        out = re.search(r'<pre id="out">(.*?)</pre>', dom, re.S)
        self.assertIsNotNone(out, dom[-2000:])
        self.assertEqual(out.group(1).splitlines(), ["1200x800: statuses above, wide bar",
                                                     "800x800: statuses above, wide bar",
                                                     "600x800: no statuses, wide bar",
                                                     "1200x480: no statuses, wide bar"])

    def test_share_builds_a_snapshot_page(self):
        # The demo answers /export, and share.js collects the demo's page without its scripts.
        dom = self.dom("share.html", budget_ms=8000)
        out = re.search(r'<pre id="out">(.*?)</pre>', dom, re.S)
        self.assertIsNotNone(out, dom[-2000:])
        lines = dict(line.split(": ", 1) for line in out.group(1).strip().splitlines())
        self.assertEqual(lines.get("export"), "flagman-hub-export shop1", lines)
        self.assertEqual(lines.get("data block"), "yes")
        self.assertEqual(lines.get("demo scripts"), "no")
        self.assertEqual(lines.get("stylesheet links"), "no")

    def test_share_from_the_list_tab_draws_the_graph(self):
        dom = self.dom("share-list.html", budget_ms=20000)
        out = re.search(r'<pre id="out">(.*?)</pre>', dom, re.S)
        self.assertIsNotNone(out, dom[-2000:])
        size = out.group(1).strip()
        self.assertRegex(size, r"^\d+x\d+$", size)
        w, h = map(int, size.split("x"))
        self.assertGreater(h, 400, "the picture has no graph in it: " + size)

    def test_writes_play_out_as_on_a_hub(self):
        dom = self.dom("check.html", budget_ms=12000)
        out = re.search(r'<pre id="out">(.*?)</pre>', dom, re.S)
        self.assertIsNotNone(out, dom[-2000:])
        lines = dict(line.split(": ", 1) for line in out.group(1).strip().splitlines())
        self.assertEqual(lines["waiting"], "shop1,docs4")
        self.assertEqual(lines["answer"], "201")
        self.assertEqual(lines["move"], "201")
        self.assertEqual(lines["move of a linked item"], "409 subgraph_status")
        self.assertEqual(lines["archive another's graph"], "403")
        self.assertEqual(lines["restore my graph"], "204")
        self.assertEqual(lines["second move"], "201 6")
        self.assertEqual(lines["after the owner's fm"], "O2 doing, C1 done, rev 10")
        self.assertEqual(lines["moved, then answered"], "done, rev 3")
        self.assertEqual(lines["history of C1"], "2 changes, newest by alex, move 6")
        self.assertIn("ops9", lines["active"])
        self.assertEqual(lines["stream"], "graph,snapshot,entry")


# A page next to the demo's: the hub's API calls, as the pages make them, and what they get.
CHECK = r"""<!DOCTYPE html><html><head><script src="hub-data.js"></script><script src="demo_hub.js"></script></head>
<body><pre id="out"></pre><script>
var R = document.documentElement.dataset.root, log = [], seen = [];
function say(k, v) { log.push(k + ": " + v); }
function j(m, p, b) {
  return fetch(R + "/api/v1/" + p, { method: m, headers: { "Content-Type": "application/json" },
    body: b ? JSON.stringify(b) : undefined }).then(function (r) {
    return r.status === 204 ? { s: 204 } : r.json().then(function (d) { return { s: r.status, d: d }; });
  });
}
sessionStorage.clear();
var es = new EventSource(R + "/api/v1/graphs/shop1/stream?since=0");
["graph", "snapshot", "entry"].forEach(function (n) {
  es.addEventListener(n, function () { if (seen.indexOf(n) < 0) seen.push(n); });
});
j("GET", "graphs?preview=1&scope=waiting").then(function (r) {
  say("waiting", r.d.graphs.map(function (g) { return g.id; }));
  return j("POST", "graphs/shop1/entries", { kind: "answer", item: "O2", body: "staging" });
}).then(function (r) {
  say("answer", r.s);
  return j("POST", "graphs/shop1/entries", { kind: "move", item: "C1", status: "review", base_rev: 8 });
}).then(function (r) {
  say("move", r.s);
  // a second move of the same item before the owner's fm syncs: only this one is taken
  return j("POST", "graphs/shop1/entries", { kind: "move", item: "C1", status: "done", base_rev: 8 });
}).then(function (r) {
  say("second move", r.s + " " + r.d.seq);
  return j("POST", "graphs/shop1/entries", { kind: "move", item: "P3", status: "done", base_rev: 8 });
}).then(function (r) {
  say("move of a linked item", r.s + " " + r.d.error.code);
  return j("PUT", "graphs/ci12/archive", { archived: true });
}).then(function (r) {
  say("archive another's graph", r.s);
  return j("PUT", "graphs/ops9/archive", { archived: false });
}).then(function (r) {
  say("restore my graph", r.s);
  // a move out of wait-me, then an answer to the old question: the answer changes nothing
  // (both wait the same delay and run in order, as fm reads the journal in order)
  return j("POST", "graphs/docs4/entries", { kind: "move", item: "D3", status: "done", base_rev: 2 });
}).then(function (r) {
  return j("POST", "graphs/docs4/entries", { kind: "answer", item: "D3", body: "link to it" });
}).then(function (r) {
  setTimeout(function () {
    j("GET", "graphs/shop1/snapshot").then(function (r) {
      var st = {};
      r.d.snapshot.items.forEach(function (i) { st[i.id] = i.status; });
      say("after the owner's fm", "O2 " + st.O2 + ", C1 " + st.C1 + ", rev " + r.d.rev);
      return j("GET", "graphs/docs4/snapshot");
    }).then(function (r) {
      say("moved, then answered", r.d.snapshot.items.filter(function (i) { return i.id === "D3"; })[0].status + ", rev " + r.d.rev);
      return j("GET", "graphs/shop1/items/C1/history");
    }).then(function (r) {
      say("history of C1", r.d.changes.length + " changes, newest by " + r.d.changes[0].by.login + ", move " + r.d.changes[0].move_seq);
      return j("GET", "graphs?preview=1");
    }).then(function (r) {
      say("active", r.d.graphs.map(function (g) { return g.id; }));
      say("stream", seen.join(","));
      document.getElementById("out").textContent = log.join("\n");
    });
  }, 6000);
});
</script></body></html>
"""


if __name__ == "__main__":
    unittest.main()


SHARE = r"""<!DOCTYPE html><html><head><script src="hub-data.js"></script><script src="demo_hub.js"></script>
<script src="share.js"></script></head>
<body><pre id="out"></pre><script>
var R = document.documentElement.dataset.root, log = [];
function say(k, v) { log.push(k + ": " + v); }
sessionStorage.clear();
Promise.all([
  fetch(R + "/api/v1/graphs/shop1/export").then(function (r) { return r.json(); }),
  fmShare.collect(new URL("g/shop1/", location.href).href)
]).then(function (got) {
  say("export", got[0].format + " " + got[0].graph.id);
  var page = fmShare.buildPage(got[1], {format: "flagman-share", version: 1, taken: new Date().toISOString(),
    lang: "en", export: fmShare.filterExport(got[0], {notes: true, history: true, details: true}), subgraphs: []});
  say("data block", page.indexOf('id="fm-snapshot-data"') > 0 ? "yes" : "no");
  say("demo scripts", /demo_hub|hub-data|FM_HUB_DEMO/.test(page) ? "yes" : "no");
  say("stylesheet links", /<link rel="stylesheet"/.test(page) ? "yes" : "no");
}, function (e) { say("error", String(e)); }).then(function () {
  document.getElementById("out").textContent = log.join("\n");
});
</script></body></html>
"""


# The graph page in a frame of several sizes: where the statuses and the progress bar are.
ROWS = r"""<!DOCTYPE html><html><body><pre id="out"></pre>
<script>
var f = document.createElement("iframe"), log = [];
f.src = "g/shop1/";
document.body.appendChild(f);
function measure(size) {
  var width = size[0];
  f.style.width = width + "px"; f.style.height = size[1] + "px";
  var at = function (id) { return f.contentDocument.getElementById(id).getBoundingClientRect(); };
  var legend = at("legend"), summary = at("summary"), bar = at("bar");
  log.push(size.join("x") + ": " + (!legend.height ? "no statuses" : legend.bottom <= summary.top ? "statuses above" : "statuses beside") +
    ", " + (bar.width > width * 0.4 ? "wide" : "narrow") + " bar");
}
(function wait(n) {
  var d = f.contentDocument;
  if (!d || !d.querySelector("#legend > span")) {
    if (n < 100) setTimeout(function () { wait(n + 1); }, 50); else document.getElementById("out").textContent = "no page";
    return;
  }
  [[1200, 800], [800, 800], [600, 800], [1200, 480]].forEach(measure);
  document.getElementById("out").textContent = log.join("\n");
})(0);
</script></body></html>
"""


# The graph page in a frame, opened on the List tab: Share still draws the graph.
SHARE_LIST = r"""<!DOCTYPE html><html><body><pre id="out"></pre>
<script>
localStorage.setItem("fm-tab", "list");
var f = document.createElement("iframe");
f.style.width = "1200px"; f.style.height = "800px";
f.src = "g/shop1/";
document.body.appendChild(f);
function done(v) { document.getElementById("out").textContent = v; }
(function wait(n) {
  var d = f.contentDocument, b = d && d.getElementById("share");
  if (!b || b.hidden || !d.querySelector("#list .row, #list li, #list tr, #list > *")) {
    if (n < 150) setTimeout(function () { wait(n + 1); }, 50); else done("no page"); return;
  }
  var start = "start=" + localStorage.getItem("fm-tab") + (d.getElementById("list").hidden ? " list-hidden" : "");
  if (start !== "start=list") { done(start); return; }
  b.click();
  var fired = 0;
  (function shot(m) {
    var c = d.querySelector(".sharePreview canvas"), st = d.querySelector(".shareStatus");
    if (c) {
      var dlg = d.querySelector(".shareDialog");
      dlg.addEventListener("close", function () { fired++; });
      var during = localStorage.getItem("fm-tab");
      d.querySelector(".shareClose").click();
      (function back(k) { // the dialog's close event comes some time after the click
        var ok = !d.getElementById("list").hidden && localStorage.getItem("fm-tab") === "list";
        if (ok || k >= 60) {
          done(c.width + "x" + c.height + (ok ? "" : " tab not restored: during=" + during + " open=" + dlg.open +
            " closed-events=" + fired + " now=" + localStorage.getItem("fm-tab")));
          return;
        }
        setTimeout(function () { back(k + 1); }, 50);
      })(0);
      return;
    }
    if (st && st.classList.contains("error")) { done("error " + st.textContent); return; }
    if (m < 150) setTimeout(function () { shot(m + 1); }, 50); else done("no picture");
  })(0);
})(0);
</script></body></html>
"""
