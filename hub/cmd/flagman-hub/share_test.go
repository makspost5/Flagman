package main

import (
	"encoding/json"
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

var (
	cssLink    = regexp.MustCompile(`<link rel="stylesheet" href="/([a-z]+\.css)">`)
	scriptTagG = regexp.MustCompile(`<script src="/([a-z]+\.js)" defer></script>\n?`)
	iconLink   = regexp.MustCompile(`<link rel="icon" href="/favicon.svg" type="image/svg\+xml">`)
)

// snapshotFile writes a snapshot page of export and returns its path. It assembles the page
// in Go, the way the page's own builder does: styles inline, the data block, snapshot.js,
// then the page's scripts at the end of the body.
func snapshotFile(t *testing.T, export map[string]any, subgraphs []any, lang string, taken time.Time) string {
	t.Helper()
	page := staticText(t, "graph.html")
	page = cssLink.ReplaceAllStringFunc(page, func(m string) string {
		return "<style>" + staticText(t, cssLink.FindStringSubmatch(m)[1]) + "</style>"
	})
	page = iconLink.ReplaceAllString(page, "")
	var scripts []string
	page = scriptTagG.ReplaceAllStringFunc(page, func(m string) string {
		scripts = append(scripts, scriptTagG.FindStringSubmatch(m)[1])
		return ""
	})
	data, err := json.Marshal(map[string]any{"format": "flagman-share", "version": 1,
		"taken": taken.UTC().Format(time.RFC3339), "lang": lang, "export": export, "subgraphs": subgraphs})
	if err != nil {
		t.Fatal(err)
	}
	tail := `<script type="application/json" id="fm-snapshot-data">` + string(data) + "</script>\n" +
		"<script>" + staticText(t, "snapshot.js") + "</script>\n"
	for _, s := range scripts {
		if s == "share.js" {
			continue
		}
		tail += "<script>" + strings.ReplaceAll(staticText(t, s), "</script", `<\/script`) + "</script>\n"
	}
	page = strings.Replace(page, "</body>", tail+"</body>", 1)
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
	html, stderr := headless(t, browser, fileURL(snapshotFile(t, doc, subs, "en", taken)), "--dump-dom")
	html = pageOnly(html)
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
	if regexp.MustCompile(`href="/(g/|\?scope)`).MatchString(html) {
		t.Error("a link leads to the hub's pages")
	}
	if !says(html, "подграф: 1 из 4", "subgraph: 1 of 4") {
		t.Error("the subgraph's progress is not shown")
	}

}
