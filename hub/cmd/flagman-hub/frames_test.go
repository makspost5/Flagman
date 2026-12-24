package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// frameGraph publishes, as ivan, two waves, a frame of one item and a loose group. Group "4" has
// the id of an item.
func frameGraph(t *testing.T, th *testHub) string {
	t.Helper()
	item := func(id, group, status string, deps ...string) map[string]any {
		it := map[string]any{"id": id, "title": "Item " + id + " with a title long enough to take the second line", "status": status, "stage": -1}
		if group != "" {
			it["group"] = group
		}
		links := []any{}
		for _, d := range deps {
			links = append(links, map[string]any{"id": d})
		}
		it["deps"] = links
		switch status {
		case "done":
			it["stage"] = 1
		case "wait-me":
			it["wait"] = "Which one?"
		}
		return it
	}
	snap := map[string]any{
		"version": 1, "lang": "en",
		"task":   map[string]any{"key": "SHOP-2", "title": "Waves"},
		"stages": []any{"plan", "done"},
		"groups": []any{
			map[string]any{"id": "4", "title": "Wave 1 " + xss("frame"), "frame": 1},
			map[string]any{"id": "W2", "title": "Wave 2", "frame": 1, "after": []any{"4"}},
			map[string]any{"id": "ONE", "title": "Alone", "frame": 1},
			map[string]any{"id": "G", "title": "Group"}},
		"items": []any{
			item("a", "4", "done"), item("4", "4", "doing"),
			item("b", "W2", "todo", "4"), item("c", "W2", "todo", "b", "o"), item("d", "W2", "wait-me"),
			item("o", "ONE", "todo"), item("x", "G", "todo", "a"), item("l1", "G", "todo"), item("l2", "", "done")},
		"conflicts": []any{map[string]any{"a": "4", "b": "b", "why": "one file"}},
	}
	code, out := th.as("ivan", "POST", "/api/v1/graphs", map[string]any{"snapshot": snap})
	if code != http.StatusCreated {
		t.Fatalf("publish: %d %s", code, out)
	}
	var g struct{ ID string }
	if err := json.Unmarshal(out, &g); err != nil {
		t.Fatal(err)
	}
	return g.ID
}

// TestFramesInBrowser: a frame stands around its items and nothing else at every size of the
// cards, says what it waits for and how much is done, folds into a line and remembers it.
func TestFramesInBrowser(t *testing.T) {
	browser := needBrowser(t)
	th := startTestHub(t)
	id := frameGraph(t, th)
	f := &cardFront{}
	f.serve(th)
	const ready = `document.querySelector(".frame")`
	const lib = `var all = function (q) { return Array.from(document.querySelectorAll(q)); }, at = function (e) { return e.getBoundingClientRect(); };
    var ids = function () { return all(".node:not(.lone)").map(function (n) { return n.dataset.id; }).join(" "); };
    var fold = function (id) { return all(".frameFold").find(function (b) { return b.dataset.fold === id; }); };
    var press = function (id, key) { fold(id).dispatchEvent(key ? new KeyboardEvent("keydown", {key: key, bubbles: true}) : new MouseEvent("click", {bubbles: true})); };
`

	var bad []string
	inPage(t, browser, f, "maria", th.base+"/g/"+id, ready, lib+`
    var bad = [], root = document.documentElement;
    var over = function (p, q) { return p.left < q.right - 1 && q.left < p.right - 1 && p.top < q.bottom - 1 && q.top < p.bottom - 1; };
    var inside = function (p, q) { return p.left >= q.left - 1 && p.right <= q.right + 1 && p.top >= q.top - 1 && p.bottom <= q.bottom + 1; };
    var mine = {"4": "4 a", W2: "b c d"};
    var check = function (where) {
      var nodes = all(".node"), frames = all(".frame");
      if (nodes.length !== 8 || frames.length !== 2) bad.push(where + nodes.length + " items, " + frames.length + " frames");
      nodes.forEach(function (a, i) {
        nodes.slice(i + 1).forEach(function (b) { if (over(at(a.querySelector(".box")), at(b.querySelector(".box")))) bad.push(where + a.dataset.id + " over " + b.dataset.id); });
        var box = at(a.querySelector(".box"));
        a.querySelectorAll("text").forEach(function (x) { if (at(x).width && !inside(at(x), box)) bad.push(where + x.textContent + " sticks out"); });
      });
      if (over(at(frames[0].firstChild), at(frames[1].firstChild))) bad.push(where + "frame over frame");
      frames.forEach(function (g, i) {
        var box = at(g.firstChild), words = Array.from(all(".frameHead")[i].querySelectorAll("text"), at);
        nodes.forEach(function (n) {
          var p = at(n.querySelector(".box")), own = mine[g.dataset.frame].split(" ").indexOf(n.dataset.id) >= 0;
          if (own ? !inside(p, box) || over(p, words[0]) : over(p, box)) bad.push(where + n.dataset.id + " and frame " + g.dataset.frame);
        });
        if (!inside(words[0], box) || !inside(words[1], box) || over(words[0], words[1])) bad.push(where + "the title of " + g.dataset.frame);
      });
    };
    ["lr", "tb"].forEach(function (dir) {
      document.querySelector('[data-dir="' + dir + '"]').click();
      ["s", "m", "l"].forEach(function (size) { ["brief", "normal", "full"].forEach(function (much) {
        root.dataset.cards = size; root.dataset.fill = much; root.dataset.gfont = size;
        window.dispatchEvent(new Event("fm-view"));
        check(dir + " " + size + " " + much + ": ");
      }); });
    });
    done(bad);`, &bad)
	if len(bad) > 0 {
		t.Errorf("the frames are wrong:\n%s", strings.Join(bad, "\n"))
	}

	var got struct {
		Frames, Heads, Waves, Edges, List, States []string
		Gates                                     int
		Dash, Hints, Group, Agent, Err            string
		Markup                                    int
	}
	inPage(t, browser, f, "ivan", th.base+"/g/"+id+"#b", ready+` && document.querySelector(".detail [data-copy]")`, lib+`
    document.querySelector('dialog [lang="en"]').click();
    var text = function (n) { return n.textContent; }, facts = document.querySelector("#detail .facts");
    done({frames: all(".frame").map(function (n) { return n.dataset.frame + " " + n.getAttribute("class"); }),
      heads: all(".frameHead").map(function (n) { return Array.from(n.querySelectorAll("text"), text).join(" | "); }),
      waves: all(".edge.wave").map(function (e) { return e.dataset.fa + ">" + e.dataset.fb + (e.matches(".hl") ? " hl" : ""); }),
      edges: all(".edge:not(.wave)").map(function (e) { return e.dataset.a + ">" + e.dataset.b + " " + getComputedStyle(e).display; }).sort(),
      list: all("#list h2").map(text), states: all('#list [data-go]').map(function (r) { return r.dataset.go + ":" + (r.querySelector(".rowState") || {textContent: ""}).textContent.trim(); }),
      gates: all(".gate").length, dash: document.querySelector(".fprog").getAttribute("stroke-dasharray"),
      hints: document.getElementById("hints").textContent, group: facts.textContent, agent: document.querySelector("#detail .agent").textContent,
      err: document.getElementById("err").textContent, markup: all('[src*="xss-hit"]').length});`, &got)
	wave1 := "Wave 1 " + xss("frame")
	for _, c := range []struct {
		name      string
		got, want []string
	}{
		{"frames", got.Frames, []string{"4 frame f-doing", "W2 frame f-blocked"}},
		{"arrows of waves", got.Waves, []string{"4>W2 hl"}},
		{"arrows", got.Edges, []string{"4>b inline", "a>x inline", "b>c inline", "o>c inline"}},
		{"list", got.List, []string{wave1 + " · 1 / 2", "Wave 2 · 0 / 3 waits for: " + wave1, "Alone · 0 / 1", "Ready to start · 2", "Done · 1"}},
		{"states in the list", got.States, []string{"4:In progress", "a:Done", "d:Waiting for an answer", "b:Waiting on others", "c:Waiting on others", "o:Ready to start", "x:", "l1:", "l2:"}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, c.got, c.want)
		}
	}
	if len(got.Heads) != 2 || !strings.HasSuffix(got.Heads[0], "1 / 2") || !strings.HasSuffix(got.Heads[1], "0 / 3") || got.Gates != 1 || got.Dash != "50 100" {
		t.Errorf("titles %q, %d gates, progress %q", got.Heads, got.Gates, got.Dash)
	}
	if !strings.Contains(got.Hints, "Wave 2 ← "+wave1) || !strings.Contains(got.Group, "Wave 2 · waits for: "+wave1) || !strings.Contains(got.Agent, "Its group waits for: ") {
		t.Errorf("what the wave waits for is not told: hints %q, card %q, agent %q", got.Hints, got.Group, got.Agent)
	}
	if got.Err != "" || got.Markup > 0 {
		t.Errorf("error %q, %d elements made from the title of a group", got.Err, got.Markup)
	}

	var steps []string
	inPage(t, browser, f, "maria", th.base+"/g/"+id, ready, lib+`
    var got = [], note = function () { got.push(ids(), document.activeElement.dataset.fold || "", localStorage.getItem("fm-folded:`+id+`")); };
    press("4"); note();
    press("W2", "Enter"); note();
    got.push(all(".edge").map(function (e) { return (e.dataset.fa || e.dataset.a || "") + ">" + (e.dataset.fb || e.dataset.b || ""); }).sort().join(" "));
    document.querySelector('.list [data-go="c"]').click(); got.push(ids(), document.querySelector(".node.sel").dataset.id);
    press("W2"); got.push(ids(), String(document.getElementById("detail").hidden));
    all(".frameHead.folded text")[0].dispatchEvent(new MouseEvent("click", {bubbles: true})); note();
    done(got);`, &steps)
	if want := []string{"b c d o x", "4", `["4"]`, "o x", "W2", `["4","W2"]`, "4>W2 >x o>", "b c d o x", "c", "o x", "true", "a 4 o x", "4", `["W2"]`}; !slices.Equal(steps, want) {
		t.Errorf("folding: %q, want %q", steps, want)
	}

	// A link to an item in a folded frame opens the frame: here W2 is folded, then the page is loaded again.
	var linked []string
	inPage(t, browser, f, "maria", th.base+"/g/"+id+"#c", ready, lib+`
    var again = function () { done([ids(), document.querySelector(".node.sel").dataset.id, localStorage.getItem("fm-folded:`+id+`")]); };
    if (sessionStorage.getItem("folded")) { again(); return; }
    sessionStorage.setItem("folded", "1"); localStorage.setItem("fm-folded:`+id+`", '["4","W2"]'); location.reload();`, &linked)
	if want := []string{"b c d o x", "c", `["4"]`}; !slices.Equal(linked, want) {
		t.Errorf("a link into a folded frame: %q, want %q", linked, want)
	}

	// Only the owner moves a frame to a subgraph: the text is a command for their own fm.
	const move = `var button = function (id) { return all(".frameMove").find(function (b) { return b.dataset.move === id; }); };
    var card = document.getElementById("detail"), text = function (q) { return Array.from(card.querySelectorAll(q)).filter(function (n) { return n.offsetParent; }).map(function (n) { return n.textContent; }).join(" / "); };`
	var none int
	inPage(t, browser, f, "maria", th.base+"/g/"+id, ready, lib+`setTimeout(function () { done(all(".frameMove").length); }, 300);`, &none)
	if none != 0 {
		t.Errorf("%d buttons to move a frame for someone who does not own the graph", none)
	}
	var moving []string
	inPage(t, browser, f, "ivan", th.base+"/g/"+id, `document.querySelector(".frameMove")`, lib+move+`
    document.querySelector('dialog [lang="en"]').click();
    button("4").dispatchEvent(new MouseEvent("click", {bubbles: true}));
    var got = [text("h3"), text("h4"), text("li"), String(card.querySelectorAll(".moveCard pre")[0].textContent.indexOf("fm SHOP-2 extract 4 --dry-run") > 0)];
    document.querySelector('.node[data-id="b"]').dispatchEvent(new MouseEvent("click", {bubbles: true})); got.push(text("h3"));
    button("W2").dispatchEvent(new KeyboardEvent("keydown", {key: "Enter", bubbles: true})); got.push(text("h3"), text("dd"));
    document.dispatchEvent(new KeyboardEvent("keydown", {key: "Escape", bubbles: true})); got.push(String(card.hidden));
    done(got);`, &moving)
	if want := []string{"Wave 1 " + xss("frame"), "! Become stricter / ! Conflicts / ! In progress now",
		"b waits for 4 / x waits for a / 4 / b / 4", "true", "b · Item b with a title long enough to take the second line", "Wave 2",
		"b, c, d / a new graph next to this one / one item, its status follows the subgraph", "true"}; !slices.Equal(moving, want) {
		t.Errorf("moving to a subgraph: %q, want %q", moving, want)
	}
}
