package main

import (
	"encoding/json"
	"fmt"
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/web"
)

// fileURL is the file:// address of a local path.
func fileURL(path string) string {
	abs, _ := filepath.Abs(path)
	abs = filepath.ToSlash(abs)
	if !strings.HasPrefix(abs, "/") {
		abs = "/" + abs
	}
	return "file://" + abs
}

func staticText(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(web.Static(), name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// shareFixture is an export of a graph with four items: A1 done, A2 waiting for an answer
// that came from the web, A3 linked to the subgraph sub1, A4 doing. taken is when the
// snapshot was made; A4 became doing 90 minutes before that.
func shareFixture(taken time.Time) (map[string]any, []any) {
	owner := map[string]any{"id": "u_owner", "login": "olga", "name": "Olga"}
	maria := map[string]any{"id": "u_maria", "login": "maria", "name": "Maria"}
	at := func(d time.Duration) string { return taken.Add(-d).UTC().Format(time.RFC3339) }
	local := func(d time.Duration) string { return taken.Add(-d).Local().Format("2006-01-02T15:04:05") }
	snap := map[string]any{
		"version": 1, "lang": "en",
		"task":   map[string]any{"key": "SHOP-1", "title": "Checkout rewrite", "rev": 7},
		"stages": []any{"Plan", "Code", "PR"},
		"items": []any{
			map[string]any{"id": "A1", "title": "Pick the payment provider", "status": "done", "stage": 2},
			map[string]any{"id": "A2", "title": "Agree on the retry policy", "status": "wait-me", "stage": 0,
				"wait": "Which retry policy?", "deps": []any{map[string]any{"id": "A1"}}},
			map[string]any{"id": "A3", "title": "Port the cart service", "status": "doing", "stage": 1, "sub": "sub1"},
			map[string]any{"id": "A4", "title": "Write the migration", "status": "doing", "stage": 1},
		},
		"history": []any{
			map[string]any{"rev": 5, "at": local(3 * time.Hour), "msg": "ask A2 status=wait-me"},
			map[string]any{"rev": 6, "at": local(90 * time.Minute), "msg": "start A4 status=doing"},
		},
	}
	doc := map[string]any{
		"format": "flagman-hub-export", "version": 1,
		"graph": map[string]any{"id": "g1abc", "url": "http://127.0.0.1:8780/g/g1abc", "owner": owner,
			"created_at": at(48 * time.Hour), "rev": 7, "updated_at": at(10 * time.Minute),
			"owner_synced_at": at(5 * time.Minute), "last_seq": 2},
		"snapshot": map[string]any{"rev": 7, "updated_at": at(10 * time.Minute),
			"wait_since": map[string]any{"A2": 1}, "moves": map[string]any{}, "snapshot": snap},
		"entries": []any{
			map[string]any{"seq": 1, "item": "A2", "kind": "question", "body": "Which retry policy?", "reply_to": nil,
				"author": owner, "via": "agent", "created_at": at(3 * time.Hour), "hidden": false, "move": nil},
			map[string]any{"seq": 2, "item": "A2", "kind": "answer", "body": "Use the existing one.", "reply_to": 1,
				"author": maria, "via": "web", "created_at": at(time.Hour), "hidden": false, "move": nil},
		},
		"item_changes": []any{
			map[string]any{"item": "A3", "rev": 6, "at": at(90 * time.Minute), "by": owner,
				"from": map[string]any{"status": "todo", "stage": 0}, "to": map[string]any{"status": "doing", "stage": 1}},
		},
	}
	subs := []any{map[string]any{"item": "A3", "graph": "sub1", "available": true, "cycle": false,
		"title": "Cart service", "key": "CART-2", "owner": maria, "url": "http://127.0.0.1:8780/g/sub1", "rev": 3,
		"updated_at": at(time.Hour), "items": map[string]any{"total": 4, "done": 1, "waiting": 0}, "status": "doing"}}
	return doc, subs
}

// shareBuild builds a snapshot page of export with share.js, in the browser, the way the
// Share dialog does (filterExport, then buildPage), and returns the page.
func shareBuild(t *testing.T, browser string, export map[string]any, subgraphs []any, taken time.Time, opts map[string]bool) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "share.js"), []byte(staticText(t, "share.js")), 0o600); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, name := range []string{"graph.css", "profile.css", "profile.js", "share.js", "graph.js"} {
		if _, err := fs.Stat(web.Static(), name); err == nil {
			files["/"+name] = staticText(t, name)
		}
	}
	in, err := json.Marshal(map[string]any{
		"src": map[string]any{"html": staticText(t, "graph.html"), "files": files,
			"icon": "data:image/svg+xml,%3Csvg%20xmlns='http://www.w3.org/2000/svg'/%3E", "runtime": staticText(t, "snapshot.js")},
		"export": export, "subgraphs": subgraphs, "taken": taken.UTC().Format(time.RFC3339), "opts": opts})
	if err != nil {
		t.Fatal(err)
	}
	harness := `<!DOCTYPE html><meta charset="utf-8"><body><pre id="out"></pre>
<script type="application/json" id="in">` + string(in) + `</script>
<script src="share.js"></script>
<script>
var I = JSON.parse(document.getElementById("in").textContent);
var d = fmShare.filterExport(I.export, I.opts);
document.getElementById("out").textContent = fmShare.buildPage(I.src,
  {format: "flagman-share", version: 1, taken: I.taken, lang: "en", export: d, subgraphs: fmShare.filterSubgraphs(I.subgraphs)});
</script>`
	path := filepath.Join(dir, "harness.html")
	if err := os.WriteFile(path, []byte(harness), 0o600); err != nil {
		t.Fatal(err)
	}
	dump, stderr := headless(t, browser, fileURL(path), "--dump-dom")
	m := regexp.MustCompile(`(?s)<pre id="out">(.*?)</pre>`).FindStringSubmatch(dump)
	if m == nil || m[1] == "" {
		t.Fatalf("share.js built nothing\n%s", stderr)
	}
	// The browser's output on Windows ends lines with CRLF; the page has LF.
	return strings.ReplaceAll(html.UnescapeString(m[1]), "\r\n", "\n")
}

var allParts = map[string]bool{"notes": true, "history": true, "details": true}

// snapshotFile writes a snapshot page of export, built by share.js with every part, and
// returns its path.
func snapshotFile(t *testing.T, browser string, export map[string]any, subgraphs []any, taken time.Time) string {
	t.Helper()
	return writePage(t, shareBuild(t, browser, export, subgraphs, taken, allParts))
}

func writePage(t *testing.T, page string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "snapshot.html")
	if err := os.WriteFile(path, []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

var styleOrScript = regexp.MustCompile(`(?s)<style>.*?</style>|<script[^>]*>.*?</script>`)

// pageOnly is a dumped page without its inline styles and scripts, whose text names classes
// and strings that are not on the page.
func pageOnly(html string) string { return styleOrScript.ReplaceAllString(html, "") }

// says reports whether html has the Russian or the English text: pages follow the browser's
// language.
func says(html, ru, en string) bool { return strings.Contains(html, ru) || strings.Contains(html, en) }

// TestSnapshotPageInBrowser opens a snapshot page from disk: the graph renders from the data
// in the file, read-only, with the banner about the team hub and times as of the snapshot.
func TestSnapshotPageInBrowser(t *testing.T) {
	browser := needBrowser(t)
	taken := time.Now().Add(-72 * time.Hour) // the wall clock would say A3 is doing for 3 days
	doc, subs := shareFixture(taken)
	page, stderr := headless(t, browser, fileURL(snapshotFile(t, browser, doc, subs, taken)), "--dump-dom")
	html := pageOnly(page)
	for _, want := range []string{`data-id="A1"`, `data-id="A2"`, `data-id="A3"`, "Checkout rewrite"} {
		if !strings.Contains(html, want) {
			t.Errorf("the page lacks %q\n%s", want, stderr)
		}
	}
	banner := regexp.MustCompile(`(?s)<p class="banner snapshot" id="snapshot">(.*?)</p>`).FindStringSubmatch(html)
	if banner == nil {
		t.Fatalf("no visible snapshot banner\n%s", html)
	}
	// The page speaks the viewer's language, as on the hub.
	for _, want := range [][2]string{{"Снимок графа", "Snapshot of"}, {"Checkout rewrite", "Checkout rewrite"},
		{"Как развернуть хаб", "How to set up a hub"}, {"Что такое Flagman", "What is Flagman"}} {
		if !says(banner[1], want[0], want[1]) {
			t.Errorf("the banner lacks %q: %s", want[1], banner[1])
		}
	}
	for _, bad := range []string{"<textarea", "statusTrigger", `id="share"`} {
		if strings.Contains(html, bad) {
			t.Errorf("a write control is on the page: %s", bad)
		}
	}
	if !regexp.MustCompile(`<g class="node st-wait-me[^"]*\banswered\b[^"]*" data-id="A2"`).MatchString(html) {
		t.Error("A2 is not marked answered")
	}
	if !says(html, "· 1 ч", "· 1 h") || says(html, "· 3 д", "· 3 d") {
		t.Error("the status age is not as of the snapshot")
	}
	// Nobody answers from a snapshot: the waiting count is not addressed to the viewer.
	if strings.Contains(html, "Ждут вас") {
		t.Error("the snapshot says the items wait for the viewer")
	}
	if regexp.MustCompile(`href="/(g/|\?scope)`).MatchString(html) {
		t.Error("a link leads to the hub's pages")
	}
	if !says(html, "подграф: 1 из 4", "subgraph: 1 of 4") {
		t.Error("the subgraph's progress is not shown")
	}

}

const evil = `</script><!--<img src=x onerror=alert(1)>`

// riskyFixture is shareFixture with what must not leak or break the file: a hidden entry and
// its hide record, an e-mail address, markup in a title and in an entry, item details.
func riskyFixture(taken time.Time) (map[string]any, []any) {
	doc, subs := shareFixture(taken)
	items := doc["snapshot"].(map[string]any)["snapshot"].(map[string]any)["items"].([]any)
	items[0].(map[string]any)["details"] = []any{"Secret detail text"}
	items[0].(map[string]any)["links"] = []any{map[string]any{"label": "Spec", "href": "https://example.com/spec"}}
	items[3].(map[string]any)["title"] = "Write the migration " + evil
	entries := doc["entries"].([]any)
	entries[1].(map[string]any)["author"].(map[string]any)["email"] = "maria@example.com"
	entries = append(entries,
		map[string]any{"seq": 3, "item": "A4", "kind": "comment", "body": nil, "reply_to": nil,
			"author": map[string]any{"id": "u_ivan", "login": "ivan", "name": "Ivan"}, "via": "web",
			"created_at": taken.Add(-time.Minute).UTC().Format(time.RFC3339), "hidden": true, "move": nil},
		map[string]any{"seq": 4, "item": nil, "kind": "hide", "body": nil, "reply_to": 3,
			"author": map[string]any{"id": "u_owner", "login": "olga", "name": "Olga"}, "via": "web",
			"created_at": taken.UTC().Format(time.RFC3339), "hidden": false, "move": nil},
		map[string]any{"seq": 5, "item": "A4", "kind": "comment", "body": "Note with " + evil, "reply_to": nil,
			"author": map[string]any{"id": "u_ivan", "login": "ivan", "name": "Ivan"}, "via": "web",
			"created_at": taken.UTC().Format(time.RFC3339), "hidden": false, "move": nil})
	doc["entries"] = entries
	return doc, subs
}

// dataBlock is the JSON of the data block of a built page.
func dataBlock(t *testing.T, page string) map[string]any {
	t.Helper()
	m := regexp.MustCompile(`(?s)<script type="application/json" id="fm-snapshot-data">(.*?)</script>`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no data block in the page")
	}
	var d map[string]any
	if err := json.Unmarshal([]byte(m[1]), &d); err != nil {
		t.Fatalf("the data block is not JSON: %v", err)
	}
	return d
}

// TestShareBuildsSnapshot builds snapshot pages with share.js: the file carries only what the
// person chose, never hidden entries or e-mail addresses, text stays text, nothing is loaded
// from elsewhere, and the page renders from disk.
func TestShareBuildsSnapshot(t *testing.T) {
	browser := needBrowser(t)
	taken := time.Now().Add(-time.Hour)
	doc, subs := riskyFixture(taken)

	all := shareBuild(t, browser, doc, subs, taken, allParts)
	head := regexp.MustCompile(`(?s)<head>\s*(<[^>]+>)`).FindStringSubmatch(all)
	if head == nil || !strings.Contains(head[1], `http-equiv="Content-Security-Policy"`) ||
		!strings.Contains(head[1], "default-src 'none'") {
		t.Errorf("the CSP is not the first thing in <head>: %v", head)
	}
	for _, bad := range []string{"maria@example.com", `"kind":"hide"`, `<link rel="stylesheet"`, "<script src", `<link rel="icon" href="/`, `src="/`, `href="/`, "http://127.0.0.1:8780/g/sub1"} {
		if strings.Contains(all, bad) {
			t.Errorf("the page carries %q", bad)
		}
	}
	rest := strings.ReplaceAll(strings.ReplaceAll(all, "https://github.com/makspost5/Flagman#readme", ""),
		"https://github.com/makspost5/Flagman/blob/main/docs/hub/install.md", "")
	rest = strings.ReplaceAll(rest, "http://www.w3.org/", "")
	rest = strings.ReplaceAll(rest, "https://example.com/spec", "")      // the item's own link, chosen
	rest = strings.ReplaceAll(rest, "http://127.0.0.1:8780/g/g1abc", "") // the graph's own link
	if u := regexp.MustCompile(`https?://[^\s"'<>)]+`).FindString(rest); u != "" {
		t.Errorf("the page names another address: %s", u)
	}
	if strings.Contains(all, evil) {
		t.Error("markup from the graph is in the page as markup")
	}
	for _, css := range []string{"graph.css", "profile.css"} {
		if !strings.Contains(all, "<style>"+staticText(t, css)) {
			t.Errorf("%s is not inlined", css)
		}
	}
	d := dataBlock(t, all)
	export := d["export"].(map[string]any)
	var seqs []float64
	for _, e := range export["entries"].([]any) {
		seqs = append(seqs, e.(map[string]any)["seq"].(float64))
	}
	if fmt.Sprint(seqs) != "[1 2 5]" {
		t.Errorf("entries in the file: %v, want [1 2 5]", seqs)
	}
	if !strings.Contains(all, "Secret detail text") || len(export["item_changes"].([]any)) != 1 {
		t.Error("a part that was chosen is missing")
	}

	noNotes := shareBuild(t, browser, doc, subs, taken, map[string]bool{"notes": false, "history": true, "details": true})
	if strings.Contains(noNotes, "Use the existing one.") || strings.Contains(noNotes, "Note with") {
		t.Error("the notes' text is in a page built without notes")
	}
	kept := dataBlock(t, noNotes)["export"].(map[string]any)["entries"].([]any)
	if len(kept) != 1 || kept[0].(map[string]any)["kind"] != "answer" || kept[0].(map[string]any)["body"] != nil {
		t.Errorf("without notes, the file should keep only the web answer, without text: %v", kept)
	}
	noHistory := dataBlock(t, shareBuild(t, browser, doc, subs, taken, map[string]bool{"notes": true, "history": false, "details": true}))
	ex := noHistory["export"].(map[string]any)
	if len(ex["item_changes"].([]any)) != 0 || len(ex["snapshot"].(map[string]any)["snapshot"].(map[string]any)["history"].([]any)) != 0 {
		t.Error("history is in a page built without it")
	}
	noDetails := shareBuild(t, browser, doc, subs, taken, map[string]bool{"notes": true, "history": true, "details": false})
	if strings.Contains(noDetails, "Secret detail text") || strings.Contains(noDetails, "example.com/spec") {
		t.Error("item details are in a page built without them")
	}

	// The built pages open from disk.
	page, stderr := headless(t, browser, fileURL(writePage(t, all)), "--dump-dom")
	shown := pageOnly(page)
	if !strings.Contains(shown, `data-id="A4"`) || strings.Contains(shown, "<img src=\"x\"") || strings.Contains(shown, "onerror=") && !strings.Contains(shown, "onerror=alert(1)&gt;") {
		t.Errorf("the built page did not render, or ran markup from the graph\n%s", stderr)
	}
	if !regexp.MustCompile(`id="noteCount">3<`).MatchString(shown) {
		t.Errorf("the notes count is not 3: %s", regexp.MustCompile(`id="noteCount">[^<]*<`).FindString(shown))
	}
	page, _ = headless(t, browser, fileURL(writePage(t, noNotes)), "--dump-dom")
	if !regexp.MustCompile(`<g class="node st-wait-me[^"]*\banswered\b[^"]*" data-id="A2"`).MatchString(pageOnly(page)) {
		t.Error("without notes, A2 no longer shows as answered")
	}
}

// bigFixture is shareFixture with n more items in a chain, for the picture's size limit.
func bigFixture(taken time.Time, n int) (map[string]any, []any) {
	doc, subs := shareFixture(taken)
	inner := doc["snapshot"].(map[string]any)["snapshot"].(map[string]any)
	items := inner["items"].([]any)
	prev := "A1"
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("B%d", i)
		items = append(items, map[string]any{"id": id, "title": "Generated item number " + id, "status": "todo",
			"deps": []any{map[string]any{"id": prev}}})
		if i%3 == 2 {
			prev = id
		}
	}
	inner["items"] = items
	return doc, subs
}

// pictureSize opens a built snapshot page with a script that draws the picture once the graph
// is on the page, and returns the canvas size and the drawing's natural width.
func pictureSize(t *testing.T, browser, page string) (w, h, natural int) {
	t.Helper()
	probe := `<script>
(function wait(n) {
  var svg = document.querySelector("#graph svg.diagram");
  if (!svg || !svg.querySelector(".node")) { if (n < 200) setTimeout(function () { wait(n + 1); }, 50); return; }
  var vb = svg.viewBox.baseVal;
  fmShare.picture(svg, {title: "T", key: "K", done: 1, total: 4, taken: Date.now(), lang: "en"}).then(function (c) {
    document.body.dataset.w = c.width; document.body.dataset.h = c.height;
    document.body.dataset.natural = Math.round(svg.getBBox().width);
  }, function (e) { document.body.dataset.err = String(e); });
})(0);
</script>`
	probe = "<script>" + strings.ReplaceAll(staticText(t, "share.js"), "</script", `<\/script`) + "</script>\n" + probe
	page = strings.Replace(page, "</body>", probe+"</body>", 1)
	dump, stderr := headless(t, browser, fileURL(writePage(t, page)), "--dump-dom")
	m := regexp.MustCompile(`<body[^>]*data-w="(\d+)"[^>]*data-h="(\d+)"[^>]*data-natural="(\d+)"`).FindStringSubmatch(dump)
	if m == nil {
		t.Fatalf("no picture: %s\n%s", regexp.MustCompile(`<body[^>]*>`).FindString(dump), stderr)
	}
	fmt.Sscan(m[1], &w)
	fmt.Sscan(m[2], &h)
	fmt.Sscan(m[3], &natural)
	return w, h, natural
}

// TestSharePicture draws the picture of a small and of a large graph: sharp (twice the size)
// when it fits, and never past 8192 px on a side.
func TestSharePicture(t *testing.T) {
	browser := needBrowser(t)
	taken := time.Now()
	doc, subs := shareFixture(taken)
	w, h, natural := pictureSize(t, browser, shareBuild(t, browser, doc, subs, taken, allParts))
	if w <= 0 || h <= 0 || w < 2*natural {
		t.Errorf("small graph: picture %dx%d for a drawing %d wide", w, h, natural)
	}
	doc, subs = bigFixture(taken, 300)
	w, h, _ = pictureSize(t, browser, shareBuild(t, browser, doc, subs, taken, allParts))
	if w <= 0 || h <= 0 || w > 8192 || h > 8192 {
		t.Errorf("large graph: picture %dx%d", w, h)
	}
}
