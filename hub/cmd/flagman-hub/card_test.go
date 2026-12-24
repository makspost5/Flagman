package main

import (
	"encoding/json"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// cardFront is the stand-in for oauth2-proxy of a card test: the person `login` on every
// request, and /drive.js, a script of the page's own origin, which acts in the page.
type cardFront struct {
	mu           sync.Mutex
	login, drive string
}

func (f *cardFront) as(login, drive string) {
	f.mu.Lock()
	f.login, f.drive = login, drive
	f.mu.Unlock()
}

func (f *cardFront) serve(th *testHub) {
	target, _ := url.Parse(th.hub)
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.ErrorLog = log.New(io.Discard, "", 0)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		login, drive := f.login, f.drive
		f.mu.Unlock()
		switch {
		case r.URL.Path == "/drive.js":
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			io.WriteString(w, drive)
			return
		case strings.HasSuffix(r.URL.Path, "/stream"):
			w.WriteHeader(http.StatusNoContent) // the browser prints the page once no request is open
			return
		}
		r.Header.Set("X-Forwarded-User", login)
		r.Header.Set("X-Forwarded-Preferred-Username", login)
		if strings.HasPrefix(r.URL.Path, "/g/") {
			code, page, err := th.send(login, "GET", r.URL.Path, nil)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(code)
			io.WriteString(w, strings.Replace(string(page), "</head>", `<script src="/drive.js" defer></script></head>`, 1))
			return
		}
		rp.ServeHTTP(w, r)
	})}
	go srv.Serve(th.front)
	th.t.Cleanup(func() { srv.Close() })
}

// inPage waits until `ready` holds in the page, runs body there and returns what it hands to
// done(value).
func inPage(t *testing.T, browser string, f *cardFront, login, page, ready, body string, into any) {
	t.Helper()
	f.as(login, `(function () {
  "use strict";
  var done = function (v) { document.body.dataset.value = JSON.stringify(v); };
  var tries = 0;
  (function wait() {
    if (!(`+ready+`)) { if (++tries < 160) setTimeout(wait, 50); return; }
    `+body+`
  })();
})();`)
	dom, stderr := headless(t, browser, page, "--window-size=1500,900", "--dump-dom")
	m := regexp.MustCompile(`data-value="([^"]*)"`).FindStringSubmatch(dom)
	if m == nil {
		t.Fatalf("%s as %s: the page did not get ready\n%s\n%s", page, login, stderr,
			regexp.MustCompile(`(?s)<aside class="detail".*?</aside>`).FindString(dom))
	}
	if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), into); err != nil {
		t.Fatal(err)
	}
}

// cardGraph publishes, as ivan, a graph whose item A2 has everything a card can show, with a
// comment by maria, and four items nothing is linked to.
func cardGraph(t *testing.T, th *testHub) string {
	t.Helper()
	item := func(id, status string, more map[string]any) map[string]any {
		stage := map[string]int{"done": 2, "doing": 0, "wait-me": 0}
		it := map[string]any{"id": id, "title": "Item " + id + " with a title long enough to take the second line", "status": status, "stage": -1}
		if n, ok := stage[status]; ok {
			it["stage"] = n
		}
		for k, v := range more {
			it[k] = v
		}
		return it
	}
	snap := map[string]any{
		"version": 1, "lang": "en",
		"task":     map[string]any{"key": "SHOP-1", "title": "Checkout"},
		"stages":   []any{"plan", "code", "PR"},
		"groups":   []any{map[string]any{"id": "PAY", "title": "Payments " + xss("group")}},
		"sessions": []any{map[string]any{"id": "S1", "name": "01-pay", "note": "", "queue": []any{"A2"}}},
		"items": []any{
			item("A1", "done", nil),
			item("A2", "wait-me", map[string]any{"group": "PAY", "session": "S1", "wait": "Which provider?",
				"summary": "half way", "details": []any{"Why: two providers. " + xss("details")},
				"deps": []any{map[string]any{"id": "A1"}},
				"links": []any{map[string]any{"label": "Provider " + xss("link"), "href": "https://tracker.example.com/browse/SHOP-7"},
					map[string]any{"label": "", "href": "https://git.example.com/o/r/pull/12"},
					map[string]any{"label": "Mockup", "href": "https://docs.example.com/m"}}}),
			item("A3", "todo", map[string]any{"deps": []any{map[string]any{"id": "A2"}}}),
			item("L1", "todo", nil), item("L2", "done", nil), item("L3", "done", nil), item("L4", "doing", nil),
		},
		"conflicts": []any{map[string]any{"a": "A2", "b": "A3", "why": "the same table"}},
		"history":   []any{map[string]any{"rev": 1, "at": "2026-12-01T10:00:00", "msg": "ask A2 status=wait-me"}},
	}
	code, out := th.as("ivan", "POST", "/api/v1/graphs", map[string]any{"snapshot": snap})
	if code != http.StatusCreated {
		t.Fatalf("publish: %d %s", code, out)
	}
	var g struct{ ID string }
	if err := json.Unmarshal(out, &g); err != nil {
		t.Fatal(err)
	}
	if code, out := th.as("maria", "POST", "/api/v1/graphs/"+g.ID+"/entries",
		map[string]any{"kind": "comment", "item": "A2", "body": "a comment by maria"}); code != http.StatusCreated {
		t.Fatalf("comment: %d %s", code, out)
	}
	// a second revision, so that A2 has a history on the hub
	snap["items"].([]any)[1].(map[string]any)["stage"] = 1
	if code, out := th.as("ivan", "PUT", "/api/v1/graphs/"+g.ID+"/snapshot",
		map[string]any{"base_rev": 1, "snapshot": snap}); code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, out)
	}
	return g.ID
}

// TestItemCardInBrowser: the card shows the task, the pull request and the description, and
// loses nothing it had: the question, the status, the answer box, the notes, the history and
// the links between items. Only the owner gets the text for an agent.
func TestItemCardInBrowser(t *testing.T) {
	browser := needBrowser(t)
	th := startTestHub(t)
	id := cardGraph(t, th)
	f := &cardFront{}
	f.serve(th)

	const ready = `document.querySelector("#detail .facts") && /1/.test((document.querySelector("#detail .itemNotes b") || {}).textContent) &&
      document.querySelector("#detail details.recent")`
	const parts = `var card = document.getElementById("detail");
    var parts = [".ask", "[data-move=status]", ".write textarea", ".facts", ".itemNotes", "details.recent"].map(function (q) { return card.querySelector(q); });
    var order = parts.every(function (e, i) { return e && (!i || !!(parts[i - 1].compareDocumentPosition(e) & 4)); });`
	type card struct {
		Order bool
		Facts []string
		Links []string
		Text  string
		Copy  int
	}
	for _, login := range []string{"ivan", "maria"} {
		var got card
		wait := ready
		if login == "ivan" {
			wait += ` && document.querySelector("#detail [data-copy]")`
		}
		inPage(t, browser, f, login, th.base+"/g/"+id+"#A2", wait, parts+`
    setTimeout(function () { done({order: order, text: card.textContent, copy: card.querySelectorAll("[data-copy]").length,
      facts: Array.from(card.querySelectorAll(".facts > *"), function (e) { return e.textContent; }),
      links: Array.from(card.querySelectorAll(".facts a"), function (a) { return a.href; })}); }, 300);`, &got)
		if !got.Order {
			t.Errorf("%s: the card lacks a part, or its parts are out of order", login)
		}
		if len(got.Facts) != 10 || got.Facts[1] != "SHOP-7" || got.Facts[2] != "PR" || got.Facts[3] != "#12" ||
			got.Facts[5] != "Mockup" || got.Facts[7] != "Payments "+xss("group") || got.Facts[9] != "01-pay" {
			t.Errorf("%s: facts %q", login, got.Facts)
		}
		if want := []string{"https://tracker.example.com/browse/SHOP-7", "https://git.example.com/o/r/pull/12",
			"https://docs.example.com/m"}; !slices.Equal(got.Links, want) {
			t.Errorf("%s: links %q", login, got.Links)
		}
		for _, want := range []string{"Which provider?", "Why: two providers. " + xss("details"), "half way",
			"the same table"} {
			if !strings.Contains(got.Text, want) {
				t.Errorf("%s: the card lacks %q", login, want)
			}
		}
		if want := map[string]int{"ivan": 1, "maria": 0}[login]; got.Copy != want {
			t.Errorf("%s: %d copy buttons, want %d", login, got.Copy, want)
		}
	}

	// The text is copied; without the clipboard it opens selected. It stays open when the card
	// is painted again.
	const owner = `document.querySelector("#detail [data-copy]")`
	for _, answer := range []string{"Promise.resolve()", `Promise.reject(new Error("no"))`} {
		var got struct {
			Said, Selected, After string
			Open, Still           bool
		}
		inPage(t, browser, f, "ivan", th.base+"/g/"+id+"#A2", owner, `
    var said = "";
    Object.defineProperty(navigator, "clipboard", {configurable: true, value: {writeText: function (v) { said = v; return `+answer+`; }}});
    document.execCommand = function () { return false; };
    var b = document.querySelector("#detail [data-copy]"), open = function () { return document.querySelector("#detail .agent details").open; };
    b.click();
    setTimeout(function () {
      var got = {said: said, selected: String(getSelection()), after: b.textContent, open: open()};
      document.querySelector('.node[data-id="A2"]').dispatchEvent(new MouseEvent("click", {bubbles: true}));
      got.still = open();
      done(got);
    }, 200);`, &got)
		first, _, _ := strings.Cut(got.Said, "\n")
		if !strings.HasPrefix(first, "Take item A2 of the graph SHOP-1: ") && !strings.HasPrefix(first, "Возьми пункт A2 графа SHOP-1: ") {
			t.Errorf("copied %q", got.Said)
		}
		if strings.Contains(got.Said, "a comment by maria") {
			t.Error("a note of another person went into the text for an agent")
		}
		failed := strings.HasPrefix(answer, "Promise.reject")
		if got.Open != failed || got.Still != failed || failed != (got.Selected != "") ||
			failed == says(got.After, "Скопировано", "Copied") {
			t.Errorf("%s: %+v", answer, got)
		}
	}

	// Once somebody has answered on the hub, the text says so: the agent does not wait again.
	if code, out := th.as("maria", "POST", "/api/v1/graphs/"+id+"/entries",
		map[string]any{"kind": "answer", "item": "A2", "body": "the second one"}); code != http.StatusCreated {
		t.Fatalf("answer: %d %s", code, out)
	}
	var text string
	inPage(t, browser, f, "ivan", th.base+"/g/"+id+"#A2", owner+` && document.querySelector("#detail .ask.answered")`, `
    done(document.querySelector("#detail .agent pre").textContent);`, &text)
	if !says(text, "Which provider? (ответ уже есть в хабе)", "Which provider? (answered on the hub)") ||
		strings.Contains(text, "the second one") {
		t.Errorf("the text after an answer: %q", text)
	}

	// A finished item misses nothing and nobody takes it.
	var rows []string
	inPage(t, browser, f, "ivan", th.base+"/g/"+id+"#A1", `document.querySelector("#detail [data-move=status]")`, `
    setTimeout(function () { done(Array.from(document.querySelectorAll("#detail .facts > *, #detail [data-copy]"), function (e) { return e.textContent; })); }, 500);`, &rows)
	if len(rows) != 0 {
		t.Errorf("the finished item shows %q", rows)
	}
}

// TestUnlinkedItemsInBrowser: items nothing is linked to are not in the first layer but in a
// block below the graph, at every size of the cards; the finished ones are folded.
func TestUnlinkedItemsInBrowser(t *testing.T) {
	browser := needBrowser(t)
	th := startTestHub(t)
	id := cardGraph(t, th)
	f := &cardFront{}
	f.serve(th)
	const ready = `document.querySelector(".fold")`
	const lone = `var ids = function () { return Array.from(document.querySelectorAll(".node.lone"), function (n) { return n.dataset.id; }).join(" "); };`

	var bad []string
	inPage(t, browser, f, "maria", th.base+"/g/"+id, ready, lone+`
    var bad = [], root = document.documentElement, at = function (e) { return e.getBoundingClientRect(); };
    if (ids() !== "L4 L1") bad.push("shown: " + ids());
    if (!/: 2$/.test(document.querySelector(".fold").textContent)) bad.push(document.querySelector(".fold").textContent);
    ["lr", "tb"].forEach(function (dir) {
      document.querySelector('[data-dir="' + dir + '"]').click();
      ["s", "m", "l"].forEach(function (size) { ["brief", "normal", "full"].forEach(function (much) {
        var where = dir + " " + size + " " + much + ": ";
        root.dataset.cards = size; root.dataset.fill = much;
        window.dispatchEvent(new Event("fm-view"));
        var nodes = Array.from(document.querySelectorAll(".node"));
        if (nodes.length !== 5) bad.push(where + nodes.length + " nodes");
        nodes.forEach(function (a, i) {
          nodes.slice(i + 1).forEach(function (b) {
            var p = at(a.querySelector(".box")), q = at(b.querySelector(".box"));
            if (p.left < q.right - 1 && q.left < p.right - 1 && p.top < q.bottom - 1 && q.top < p.bottom - 1) bad.push(where + a.dataset.id + " over " + b.dataset.id);
            if (a.matches(".lone") !== b.matches(".lone") && !(at(b).top > at(a).bottom)) bad.push(where + b.dataset.id + " is not below " + a.dataset.id);
          });
          if (!a.matches(".lone")) return;
          var box = at(a.querySelector(".box"));
          if (a.querySelectorAll(".ntitle").length !== 2) bad.push(where + "one line of the title");
          a.querySelectorAll("text").forEach(function (x) {
            var r = at(x);
            if (r.width && (r.left < box.left || r.right > box.right + 1 || r.bottom > box.bottom + 1)) bad.push(where + x.textContent + " sticks out");
          });
        });
      }); });
    });
    done(bad);`, &bad)
	if len(bad) > 0 {
		t.Errorf("the block is wrong:\n%s", strings.Join(bad, "\n"))
	}

	var ids []string
	inPage(t, browser, f, "maria", th.base+"/g/"+id, ready, lone+`
    var got = [], fold = function () { return document.querySelector(".fold"); };
    fold().dispatchEvent(new MouseEvent("click", {bubbles: true})); got.push(ids());
    fold().dispatchEvent(new KeyboardEvent("keydown", {key: "Enter", bubbles: true})); got.push(ids());
    document.querySelector('.list [data-go="L3"]').click(); got.push(ids(), document.querySelector(".node.sel").dataset.id);
    fold().dispatchEvent(new MouseEvent("click", {bubbles: true})); got.push(ids(), String(document.getElementById("detail").hidden));
    done(got);`, &ids)
	if want := []string{"L4 L1 L2 L3", "L4 L1", "L4 L1 L2 L3", "L3", "L4 L1", "true"}; !slices.Equal(ids, want) {
		t.Errorf("the fold: %q, want %q", ids, want)
	}
	inPage(t, browser, f, "maria", th.base+"/g/"+id+"#L2", ready, lone+`done([ids()]);`, &ids)
	if !slices.Equal(ids, []string{"L4 L1 L2 L3"}) {
		t.Errorf("a link to a folded item shows %q", ids)
	}

	// A graph with no links at all has no layers.
	items := []any{}
	for _, n := range strings.Split("abcdefghijklmno", "") {
		items = append(items, map[string]any{"id": n, "title": "Item", "status": "todo", "stage": -1})
	}
	code, out := th.as("ivan", "POST", "/api/v1/graphs", map[string]any{"snapshot": map[string]any{"version": 1, "lang": "en",
		"task": map[string]any{"title": "Loose"}, "stages": []any{"plan", "done"}, "items": items}})
	var g struct{ ID string }
	if json.Unmarshal(out, &g); code != http.StatusCreated {
		t.Fatalf("publish: %d %s", code, out)
	}
	var loose struct {
		Lone, Rest, Scale int
		Err               string
	}
	inPage(t, browser, f, "maria", th.base+"/g/"+g.ID, `document.querySelector(".node")`, `
    done({lone: document.querySelectorAll(".node.lone").length, rest: document.querySelectorAll(".node:not(.lone)").length,
      scale: parseInt(document.getElementById("scale").textContent, 10), err: document.getElementById("err").textContent});`, &loose)
	if loose.Lone != 15 || loose.Rest != 0 || loose.Scale <= 60 || loose.Err != "" {
		t.Errorf("a graph without links: %+v", loose)
	}
}

// The snapshot page of "Share" has the same card without what needs the hub or the owner.
func TestSnapshotCardInBrowser(t *testing.T) {
	browser := needBrowser(t)
	taken := time.Now()
	doc, subs := shareFixture(taken)
	snap := doc["snapshot"].(map[string]any)["snapshot"].(map[string]any)
	a4 := snap["items"].([]any)[3].(map[string]any)
	a4["links"] = []any{map[string]any{"label": "", "href": "https://git.example.com/o/r/pull/12"}}
	a4["details"] = []any{"Two tables."}
	snap["groups"] = []any{map[string]any{"id": "W", "title": "Wave 1", "frame": 1}}
	for _, it := range snap["items"].([]any)[:2] {
		it.(map[string]any)["group"] = "W"
	}
	page, stderr := headless(t, browser, fileURL(snapshotFile(t, browser, doc, subs, taken))+"#A4", "--dump-dom")
	page = pageOnly(page)
	if !regexp.MustCompile(`<dl class="facts"><dt>PR</dt><dd>.*?#12</a>`).MatchString(page) || !strings.Contains(page, "Two tables.") {
		t.Errorf("the card lacks the pull request or the description, or shows an empty task\n%s", stderr)
	}
	if strings.Contains(page, "data-copy") {
		t.Error("a snapshot offers the text for an agent")
	}
	if !strings.Contains(page, `<g class="frame f-wait-me" data-frame="W">`) {
		t.Error("the wave has no frame")
	}
	if !strings.Contains(page, `class="loneblock"`) {
		t.Error("the unlinked items are not together")
	}
}
