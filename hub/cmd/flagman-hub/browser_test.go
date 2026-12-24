package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/config"
)

// The browser for TestGraphPageInBrowser: FLAGMAN_HUB_TEST_BROWSER, then Edge or Chrome where
// they are usually installed, then the PATH. "" when there is none.
func findBrowser() string {
	if b := os.Getenv("FLAGMAN_HUB_TEST_BROWSER"); b != "" {
		return b
	}
	var paths []string
	switch runtime.GOOS {
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)")} {
			if root != "" {
				paths = append(paths, filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"),
					filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"))
			}
		}
	case "darwin":
		paths = append(paths, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge")
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser", "chrome", "msedge"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// xss is text that runs script or loads something if a page ever parses it as HTML: each
// variant asks /xss-hit with its own tag, and the test's proxy counts those requests.
func xss(tag string) string {
	return `<img src=/xss-hit?` + tag + ` onerror=fetch('/xss-hit?` + tag + `-js')>` +
		`<script>fetch('/xss-hit?` + tag + `-script')</script>"'>`
}

// TestGraphPageInBrowser opens /g/{id} in a real headless browser, as a teammate does: the
// page shows the graph and the notes, the answer to a question, a note that comes while the
// page is open, and runs none of the script that people put into the graph (issue #62).
// Then the teammate moves an item from its card (#102): the page sends the move, marks the
// item as waiting for the owner's fm, and shows the item's history.
// It is skipped when no Chromium-based browser is found, unless
// FLAGMAN_HUB_TEST_BROWSER_REQUIRED is set (CI on Linux).
func TestGraphPageInBrowser(t *testing.T) {
	browser := findBrowser()
	if browser == "" {
		if os.Getenv("FLAGMAN_HUB_TEST_BROWSER_REQUIRED") != "" {
			t.Fatal("no browser found; set FLAGMAN_HUB_TEST_BROWSER")
		}
		t.Skip("no Chromium-based browser; set FLAGMAN_HUB_TEST_BROWSER")
	}

	// The browser talks to a stand-in for oauth2-proxy, which signs every request in as maria.
	front, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + front.Addr().String()
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), LogLevel: slog.LevelInfo, BaseURL: base,
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, slog.New(slog.DiscardHandler), func(a string) { addrc <- a }) }()
	var hubAddr string
	select {
	case hubAddr = <-addrc:
	case err := <-done:
		cancel()
		t.Fatalf("serve: %v", err)
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("hub did not start")
	}
	t.Cleanup(func() {
		cancel()
		<-done
	})
	hub := "http://" + hubAddr

	// as(login) sends a request to the hub as that person, from the hub's own pages.
	send := func(login, method, path string, body any) (int, []byte, error) {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, hub+path, rd)
		req.Header.Set("X-Forwarded-User", login)
		req.Header.Set("X-Forwarded-Preferred-Username", login)
		req.Header.Set("Origin", base)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out, nil
	}
	// sendRaw is a GET as that person, with the answer's headers.
	sendRaw := func(login, method, path string) (int, []byte, http.Header, error) {
		req, _ := http.NewRequest(method, hub+path, nil)
		req.Header.Set("X-Forwarded-User", login)
		req.Header.Set("X-Forwarded-Preferred-Username", login)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, nil, nil, err
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out, resp.Header, nil
	}
	as := func(login, method, path string, body any) (int, []byte) {
		t.Helper()
		code, out, err := send(login, method, path, body)
		if err != nil {
			t.Fatal(err)
		}
		return code, out
	}

	// Ivan publishes a graph with markup in every text a person writes, ids included.
	long := "LONG-IDENTIFIER-123456"
	odd := `B"><img src=/xss-hit?id>` // an item id, which ends up in attributes
	snapshot := map[string]any{
		"version": 1, "lang": "en",
		"task":     map[string]any{"key": "T-1", "title": "Task " + xss("task"), "links": []any{map[string]any{"label": xss("tasklink"), "href": "https://tracker.example.com/T-1"}}},
		"stages":   []any{"plan", "code <img src=/xss-hit?stage onerror=fetch('/xss-hit?stage-js')>", "review", "done"},
		"groups":   []any{map[string]any{"id": "G", "title": xss("group")}, map[string]any{"id": "payments-team", "title": "Payments"}},
		"sessions": []any{map[string]any{"id": "S1", "name": "one " + xss("session"), "note": xss("note"), "queue": []any{"A1"}}, map[string]any{"id": "session-long-01", "name": "two", "note": "", "queue": []any{}}},
		"items": []any{
			map[string]any{"id": "A1", "title": "First " + xss("title"), "group": "G", "session": "S1", "stage": 0, "status": "wait-me",
				"wait": "Which way? " + xss("wait"), "summary": xss("summary"), "details": []any{xss("details")},
				// with this, every item is in a cycle: no item has the depth 0 the layout starts from
				"deps":  []any{map[string]any{"id": odd, "kind": "part"}},
				"links": []any{map[string]any{"label": xss("link"), "href": "https://git.example.com/pr/1"}}},
			map[string]any{"id": odd, "title": "Second", "stage": -1, "status": "todo",
				"deps": []any{map[string]any{"id": "A1", "note": xss("dep")}}},
			// another cycle, which the hub accepts too, and ids that are names of Object's own properties
			map[string]any{"id": "constructor", "title": "Cycle one", "summary": "Check imports", "stage": -1, "status": "todo",
				"deps": []any{map[string]any{"id": "__proto__"}}},
			map[string]any{"id": "__proto__", "title": "Cycle two", "stage": -1, "status": "todo",
				"deps": []any{map[string]any{"id": "constructor"}}},
			map[string]any{"id": long, "title": "Asks", "group": "payments-team", "session": "session-long-01", "stage": 1, "status": "wait-me", "wait": "Now?",
				"deps": []any{map[string]any{"id": "constructor"}}},
		},
		"conflicts": []any{map[string]any{"a": "A1", "b": odd, "why": xss("why")}},
		"history": []any{
			map[string]any{"rev": 1, "at": "2000-01-01T10:00:00", "msg": "added A1 'First'"},
			map[string]any{"rev": 2, "at": time.Now().Add(-125 * time.Minute).Format("2006-01-02T15:04:05"), "msg": "set A1 stage=plan status=wait-me"},
			map[string]any{"rev": 3, "at": "2026-12-08T10:00:00", "msg": "add " + xss("history")},
			map[string]any{"rev": 4, "at": "broken", "msg": "start constructor status=doing"},
			map[string]any{"rev": 5, "at": "2999-12-31T12:00:00", "msg": "added __proto__ 'Cycle two'"},
			map[string]any{"rev": 6, "at": time.Now().Add(-9 * time.Hour).Format("2006-01-02T15:04:05"), "msg": "ask " + long + " status=wait-me wait=Before?"},
			map[string]any{"rev": 6, "at": time.Now().Add(-4 * time.Hour).Format("2006-01-02T15:04:05"), "msg": long + " doing: answered on the hub by @maria"},
			map[string]any{"rev": 6, "at": time.Now().Add(-125 * time.Minute).Format("2006-01-02T15:04:05"), "msg": "ask " + long + " status=wait-me wait=Now?"},
			// a stage step within the same status does not restart its clock
			map[string]any{"rev": 7, "at": time.Now().Add(-5 * time.Minute).Format("2006-01-02T15:04:05"), "msg": "set " + long + " stage=in review status=wait-me"},
			// "ready" and "blocked" are derived from other items: their age is unknown
			map[string]any{"rev": 8, "at": time.Now().Add(-125 * time.Minute).Format("2006-01-02T15:04:05"), "msg": "added constructor 'Cycle one'"},
		},
	}
	code, out := as("ivan", "POST", "/api/v1/graphs", map[string]any{"snapshot": snapshot})
	if code != http.StatusCreated {
		t.Fatalf("publish: %d %s", code, out)
	}
	var g struct{ ID string }
	if err := json.Unmarshal(out, &g); err != nil {
		t.Fatal(err)
	}
	entries := "/api/v1/graphs/" + g.ID + "/entries"
	var hideLater int // the seq of the last entry above
	for _, e := range []struct{ login, kind, body string }{
		{"ivan", "comment", "Ivan's note " + xss("comment")},
		{"maria", "comment", "hidden-text-marker"},
		{"maria", "answer", "Take the first way. " + xss("answer")},
		{"maria", "comment", "hidden-live-marker"}, // hidden while the page is open
	} {
		code, out := as(e.login, "POST", entries, map[string]any{"kind": e.kind, "item": "A1", "body": e.body})
		if code != http.StatusCreated {
			t.Fatalf("%s: %d %s", e.kind, code, out)
		}
		var got struct{ Seq int }
		json.Unmarshal(out, &got)
		hideLater = got.Seq
	}
	if code, out := as("maria", "POST", entries+"/2/hide", map[string]any{}); code != http.StatusOK {
		t.Fatalf("hide: %d %s", code, out)
	}

	// The proxy: user headers on every request, /xss-hit counted, and once the page has
	// opened its stream, a note that the page must show without a reload.
	target, _ := url.Parse(hub)
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.FlushInterval = -1
	rp.ErrorLog = log.New(io.Discard, "", 0) // the first stream is cut on purpose
	var mu sync.Mutex
	var hits []string
	var changes sync.WaitGroup // the changes made while the page is open
	streamOpen := true         // the next stream may stay open (once per run of the browser)
	live := true               // the note that comes while the page is open: on the first run only
	drive := false             // the page gets drive.js, which acts as the person in the card
	var movesSent []string     // the bodies of the moves the page sent
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/xss-hit" {
			mu.Lock()
			hits = append(hits, r.URL.RawQuery)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mu.Lock()
		driving := drive
		mu.Unlock()
		if r.URL.Path == "/drive.js" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			io.WriteString(w, profileJS)
			io.WriteString(w, viewJS)
			io.WriteString(w, catalogJS)
			io.WriteString(w, draftsJS)
			if driving {
				io.WriteString(w, driveJS)
			}
			return
		}
		if r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, "/g/") {
			// the page as the hub serves it, with its headers (the CSP too), plus drive.js:
			// a script of the same origin, which the CSP allows
			code, page, hdr, err := sendRaw("maria", "GET", r.URL.Path)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			for k, v := range hdr {
				if k != "Content-Length" {
					w.Header()[k] = v
				}
			}
			w.WriteHeader(code)
			w.Write(bytes.Replace(page, []byte("</head>"), []byte(`<script src="/drive.js" defer></script></head>`), 1))
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/entries") {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			if bytes.Contains(b, []byte(`"kind":"move"`)) {
				mu.Lock()
				movesSent = append(movesSent, string(b))
				mu.Unlock()
			}
		}
		if strings.HasSuffix(r.URL.Path, "/stream") {
			// The browser dumps the page only once no request is open, so the first stream
			// ends after two seconds, and later ones get 204, which tells EventSource to stop.
			mu.Lock()
			first, post := streamOpen, live
			streamOpen, live = false, false
			mu.Unlock()
			if !first {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if post {
				changes.Add(1)
				go func() {
					defer changes.Done()
					time.Sleep(500 * time.Millisecond)
					// not as(): t.Fatal must not be called from this goroutine
					if code, out, err := send("ivan", "POST", entries, map[string]any{"kind": "comment", "item": "A1", "body": "live-update-marker"}); err != nil || code != http.StatusCreated {
						t.Errorf("live note: %d %s %v", code, out, err)
					}
					// a hide record for an entry the page already shows
					if code, out, err := send("maria", "POST", fmt.Sprintf("%s/%d/hide", entries, hideLater), map[string]any{}); err != nil || code != http.StatusOK {
						t.Errorf("live hide: %d %s %v", code, out, err)
					}
				}()
			}
			sctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			r = r.WithContext(sctx)
		}
		login := "maria"
		if strings.Contains(r.Referer(), "draft=other") {
			login = "ivan"
		}
		r.Header.Set("X-Forwarded-User", login)
		r.Header.Set("X-Forwarded-Preferred-Username", login)
		rp.ServeHTTP(w, r)
	})}
	go srv.Serve(front)
	t.Cleanup(func() { srv.Close() })

	// The card of A1 is open (#A1): its question, notes and answer are on the page.
	page := base + "/g/" + g.ID + "#A1"
	runBrowser := func(args ...string) (stdout, stderr string) {
		t.Helper()
		mu.Lock()
		streamOpen = true
		mu.Unlock()
		cmdCtx, stop := context.WithTimeout(context.Background(), 90*time.Second)
		defer stop()
		args = append([]string{"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
			"--user-data-dir=" + t.TempDir(), "--virtual-time-budget=10000"}, append(args, page)...)
		cmd := exec.CommandContext(cmdCtx, browser, args...)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := cmd.Run(); err != nil && out.Len() == 0 && !strings.HasPrefix(args[len(args)-2], "--screenshot") {
			t.Fatalf("browser: %v\n%s", err, errb.String())
		}
		return out.String(), errb.String()
	}
	html, stderr := runBrowser("--dump-dom")
	changes.Wait()
	// A short landscape viewport must leave room to read notes and send one.
	landscape, _ := runBrowser("--window-size=640,360", "--dump-dom")
	if !strings.Contains(landscape, `data-notebook="fits"`) {
		t.Error("the journal or its composer is clipped on a short screen")
	}
	// FLAGMAN_HUB_TEST_SCREENSHOT=file.png: a picture of the page too, to look at the design.
	if shot := os.Getenv("FLAGMAN_HUB_TEST_SCREENSHOT"); shot != "" {
		abs, _ := filepath.Abs(shot)
		runBrowser("--window-size=1440,900", "--screenshot="+abs)
	}

	mu.Lock()
	got := append([]string(nil), hits...)
	mu.Unlock()
	if len(got) > 0 {
		t.Errorf("markup from the graph ran in the page: /xss-hit?%s", strings.Join(got, ", /xss-hit?"))
	}
	if regexp.MustCompile(`<(?:img|script)[^>]*xss-hit`).MatchString(html) {
		t.Error("markup from the graph became elements")
	}
	for _, want := range []string{
		`data-rev="1"`,
		`data-language="profile"`,
		`id="completed">0 / 5`, `id="remaining">Remaining 5`, `id="percentage">0%`,
		`class="diagram"`, `id="infoBar"`,
		"Answered, waiting for the agent",
		"Which way? &lt;img src=/xss-hit?wait",     // the question, as text
		"Ivan's note &lt;img src=/xss-hit?comment", // a note
		"Take the first way. &lt;img src=/xss-hit?answer",
		"First &lt;img src=/xss-hit?title",
		"live-update-marker", // came over the stream after the page loaded
		"@ivan",
		"This entry was hidden.",
		"Cycle one",
		`class="bottomTools"`, `id="notesBtn"`, `data-t="notes">Notes</span>`,
		`class="brandLink" href="/?scope=all"`,
		"<textarea",                // A1 waits for an answer: its box is open at once
		"data-task-notes=\"open\"", // A1 opens its own notebook
		`data-move="status"`,       // the box that moves A1
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if !regexp.MustCompile(`<g class="node st-wait-me[^"]*\banswered\b[^"]*" data-id="A1"`).MatchString(html) {
		t.Error("node A1 is not marked answered")
	}
	// Anyone signed in may share a graph, not only its owner.
	if !regexp.MustCompile(`<button[^>]* id="share"[^>]*>`).MatchString(html) ||
		regexp.MustCompile(`<button[^>]* id="share"[^>]* hidden`).MatchString(html) {
		t.Error("the Share button is missing or hidden")
	}
	if strings.Contains(html, "<dialog") && regexp.MustCompile(`<dialog[^>]*class="shareDialog"[^>]* open`).MatchString(html) {
		t.Error("the Share dialog is open by itself")
	}
	for _, hidden := range []string{"hidden-text-marker", "hidden-live-marker"} {
		if strings.Contains(html, hidden) {
			t.Errorf("the page shows the text of a hidden entry: %s", hidden)
		}
	}
	// the status control follows the item's state, before its details
	if m, d := strings.Index(html, `data-move="status"`), strings.Index(html, "<h4>Description</h4>"); m < 0 || d < 0 || m > d {
		t.Error("the status control of A1 is not above its details")
	}
	if !regexp.MustCompile(`class="itemNotes"[^>]*>.*?<b>\d+</b>`).MatchString(html) {
		t.Error("the notes of A1 have no heading with their count")
	}
	if regexp.MustCompile(`<aside class="detail" id="detail" hidden`).MatchString(html) {
		t.Error("the card is hidden while an item is picked")
	}
	// A cyclic graph must also work in the catalog. Switching layout reuses
	// the same cards, without fetching a snapshot, journal or another page.
	page = base + "/?scope=all"
	catalog, _ := runBrowser("--dump-dom")
	if !strings.Contains(catalog, `data-layouts="ready"`) || !strings.Contains(catalog, `class="openGraph" href="/g/`+g.ID+`"`) ||
		!strings.Contains(catalog, `href="/g/`+g.ID+`?notes=1"`) || !strings.Contains(catalog, "Task &lt;img src=/xss-hit?task") {
		t.Error("catalog layouts, title, progress or links are missing")
	}
	if !strings.Contains(catalog, `data-retry="first"`) {
		t.Error("retry after failed search used the offset of another query")
	}
	if strings.Contains(catalog, `class="moveGraph"`) {
		t.Error("visitor can see another owner's archive button")
	}
	finished := map[string]any{"version": 1, "lang": "en", "task": map[string]string{"title": "Finished project"},
		"stages": []string{"plan", "done"}, "items": []map[string]any{{"id": "X", "title": "Task", "stage": 1, "status": "done"}}}
	if code, out := as("maria", "POST", "/api/v1/graphs", map[string]any{"snapshot": finished}); code != 201 {
		t.Fatal(string(out))
	}
	page = base + "/?checkArchive=1"
	activePage, _ := runBrowser("--window-size=375,750", "--dump-dom")
	if !strings.Contains(activePage, `data-archive="ready"`) {
		t.Fatalf("archive action failed: %s", regexp.MustCompile(`data-archive="[^"]*"`).FindString(activePage))
	}
	page = base + "/?archived=1"
	archivePage, _ := runBrowser("--window-size=375,750", "--dump-dom")
	if !strings.Contains(archivePage, `data-archive="restored"`) {
		t.Errorf("archive round trip failed: %s", regexp.MustCompile(`data-archive="[^"]*"`).FindString(archivePage))
	}
	page = base + "/g/" + g.ID + "?notes=1&draft=write"
	notes, _ := runBrowser("--dump-dom")
	if !strings.Contains(notes, `class="detail writing"`) || !strings.Contains(notes, `class="destTrigger"`) {
		t.Error("catalog notes link did not open the notebook")
	}
	if !strings.Contains(notes, `data-drafts="isolated"`) {
		t.Errorf("a draft must survive reload for the same person only: %s", regexp.MustCompile(`data-drafts="[^"]*"`).FindString(notes))
	}
	// The same page with nothing picked: the card is hidden and the graph has the whole width.
	page = base + "/g/" + g.ID
	closed, _ := runBrowser("--dump-dom")
	for _, want := range []string{`<div class="main nodetail">`, `<aside class="detail" id="detail" hidden`} {
		if !strings.Contains(closed, want) {
			t.Errorf("with nothing picked the page lacks %q", want)
		}
	}
	page += "?checkView=1"
	for _, width := range []string{"1100", "375"} {
		graph, _ := runBrowser("--window-size="+width+",760", "--dump-dom")
		if !strings.Contains(graph, `data-view="ok"`) {
			t.Fatalf("graph view at %s: %s", width, regexp.MustCompile(`data-view="[^"]*"`).FindString(graph))
		}
	}
	// An item that waits for nothing: its comment box is a button until asked for.
	page = base + "/g/" + g.ID + "#constructor"
	quiet, _ := runBrowser("--dump-dom")
	if !strings.Contains(quiet, `class="itemNotes"`) || strings.Contains(quiet, `data-move="stage"`) || strings.Contains(quiet, `class="recent"`) || strings.Contains(quiet, `<div class="write"><textarea`) {
		t.Error("expected compact task notes without a stage selector, empty history or open editor")
	}
	if n := strings.Count(html, `<g class="node `); n != 5 {
		t.Errorf("%d nodes in the graph, want 5", n)
	}
	if t.Failed() {
		t.Logf("page:\n%s\nbrowser:\n%s", html, stderr)
		return
	}

	// Maria asks to start "__proto__"; Ivan's fm applies it, with "constructor" started in his
	// graph (rev 2), and later Ivan puts "__proto__" back (rev 3): that move is over, not waiting.
	// Then Maria opens the card of "constructor" and moves it to done, with a note full of markup.
	if code, out := as("maria", "POST", entries, map[string]any{"kind": "move", "item": "__proto__", "status": "doing", "base_rev": 1}); code != http.StatusCreated {
		t.Fatalf("move: %d %s", code, out)
	}
	items := snapshot["items"].([]any)
	items[2].(map[string]any)["status"], items[2].(map[string]any)["stage"] = "doing", 0
	items[3].(map[string]any)["status"] = "doing"
	if code, out := as("ivan", "PUT", "/api/v1/graphs/"+g.ID+"/snapshot", map[string]any{"base_rev": 1, "snapshot": snapshot}); code != http.StatusOK {
		t.Fatalf("put: %d %s", code, out)
	}
	items[3].(map[string]any)["status"] = "todo"
	if code, out := as("ivan", "PUT", "/api/v1/graphs/"+g.ID+"/snapshot", map[string]any{"base_rev": 2, "snapshot": snapshot}); code != http.StatusOK {
		t.Fatalf("put: %d %s", code, out)
	}
	mu.Lock()
	drive = true
	mu.Unlock()
	page = base + "/g/" + g.ID + "#constructor"
	html, stderr = runBrowser("--dump-dom")
	mu.Lock()
	got, sent := append([]string(nil), hits...), append([]string(nil), movesSent...)
	mu.Unlock()
	if len(got) > 0 {
		t.Errorf("markup from the move's note ran in the page: /xss-hit?%s", strings.Join(got, ", /xss-hit?"))
	}
	if len(sent) != 2 {
		t.Fatalf("want two moves, got %q", sent)
	}
	for _, body := range sent {
		var move struct {
			Item   string
			Status string
			Stage  int
			Base   int `json:"base_rev"`
		}
		if err := json.Unmarshal([]byte(body), &move); err != nil {
			t.Fatal(err)
		}
		review := move.Item == "A1" && move.Status == "review" && move.Stage == 1
		done := move.Item == "constructor" && move.Status == "done" && move.Stage == 3
		if move.Base != 3 || !(review || done) {
			t.Errorf("wrong status or stage in %s", body)
		}
	}
	if !strings.Contains(strings.Join(sent, ""), `"status":"review"`) {
		t.Errorf("the moves the page sent: %q", sent)
	}
	_, out = as("maria", "GET", entries+"?since=5", nil)
	if !regexp.MustCompile(`\{[^{}]*"item":"constructor"[^{}]*"body":"Draft before attaching"`).Match(out) {
		t.Errorf("missing note sent through the picker: %s", out)
	}
	if !strings.Contains(string(out), `"move":{"from":{"status":"doing","stage":0},"to":{"status":"done","stage":3},"rev":3}`) {
		t.Errorf("the hub has no move from the card: %s", out)
	}
	for _, want := range []string{
		`data-rev="3"`,
		`data-panels="stable"`,
		`data-stages="automatic"`, `data-question="required"`, `data-picker="attached"`,
		`class="text">Draft before attaching</div>`,
		"Waiting for the owner's fm: → done, stage done",              // the move on top of the history
		"not started, stage none yet → in progress, stage plan",       // Ivan's change, in the history
		"@ivan (ivan), the owner, in their graph",                     // ... by the owner
		"in progress, stage plan → done, stage done",                  // the move in the journal
		"Merged it myself. &lt;img src=/xss-hit?move",                 // its note, as text
		`<span class="pending" title="Waiting for the owner's fm: → `, // the mark in the list
	} {
		if !strings.Contains(html, want) {
			t.Errorf("after the move the page lacks %q", want)
		}
	}
	if !regexp.MustCompile(`<g class="node st-doing[^"]*\bpending\b[^"]*" data-id="constructor"`).MatchString(html) {
		t.Error("node constructor is not marked as waiting for the owner's fm")
	}
	// the move of "__proto__" was taken, though the item is back where it was
	if n := strings.Count(html, `<span class="pending"`); n != 2 {
		t.Errorf("%d items marked as waiting in the list, want 2", n)
	}
	if regexp.MustCompile(`<g class="node [^"]*\bpending\b[^"]*" data-id="__proto__"`).MatchString(html) {
		t.Error("node __proto__ is marked as waiting, though its move was taken")
	}
	if regexp.MustCompile(`<(?:img|script)[^>]*xss-hit`).MatchString(html) {
		t.Error("markup from the move's note became elements")
	}
	if t.Failed() {
		t.Logf("page:\n%s\nbrowser:\n%s", html, stderr)
	}
}

var catalogJS = `(function () {
  if (location.pathname !== "/") return;
  const query = new URLSearchParams(location.search);
  if (query.has("checkArchive") || query.has("archived")) {
    const $ = sel => document.querySelector(sel);
    async function wait(stage, condition) {
      document.body.dataset.archive = stage;
      while ($("#listing[aria-busy]") || $(".moving") || !condition()) {
        await new Promise(resolve => setTimeout(resolve, 50));
      }
    }
    const done = $("#showCompleted");
    const action = () => $(".moveGraph");
    async function exercise() {
      if (query.has("archived")) {
        await wait("archive", action);
        $('#layouts [value="table"]').click();
        action().click();
        await wait("restore", () => $(".empty"));
        if ($("#notice button") && document.documentElement.scrollWidth <= innerWidth) {
          document.body.dataset.archive = "restored";
        }
        return;
      }
      await wait("owner", () => done.checked && action());
      done.click();
      await wait("filter", () => !action() && $(".project"));
      const key = Object.keys(localStorage).find(k => k.startsWith("fm-catalog-completed:"));
      if (!key || localStorage.getItem(key) !== "0") return;
      done.click();
      await wait("show", action);
      const pages = () => performance.getEntriesByType("resource").filter(e => e.name.includes("/graphs?")).length;
      const before = pages();
      action().click();
      await wait("move", () => !action() && $("#notice button"));
      $("#notice button").click();
      await wait("undo", action);
      if (pages() !== before) return;

      // Start hiding completed graphs, then archive the still-visible finished
      // project. Deliver the archive response after the filtered page replaces it.
      const realFetch = window.fetch;
      window.fetch = async function (path, options) {
        const response = await realFetch(path, options);
        if (path.endsWith("/archive")) {
          while ($("#listing[aria-busy]")) await new Promise(resolve => setTimeout(resolve, 50));
        }
        return response;
      };
      done.click();
      action().click();
      await wait("moved", () => !action() && $("#notice button"));
      window.fetch = realFetch;
      if ($(".project") && $('#filters [value="all"] small').textContent === "1" &&
          $("#archiveLink").search === "?archived=1") {
        document.body.dataset.archive = "ready";
      }
    }
    exercise();
    return;
  }
  function check() {
    var card = document.querySelector("#listing.maps .project");
    if (!card) { setTimeout(check, 50); return; }
    var sample = card.querySelectorAll(".mini g").length === 5 && card.querySelector(".miniEdge") &&
      card.querySelector(".numbers").textContent === "0 / 5";
    document.querySelector('#layouts [value="table"]').click();
    var table = document.querySelector("#listing.table .project");
    var lists = performance.getEntriesByType("resource").filter(function (e) {
      return new URL(e.name).pathname.startsWith("/api/v1/graphs");
    });
    if (sample && table && !table.querySelector(".mini") && lists.length === 1 &&
        new URL(lists[0].name).searchParams.get("preview") === "1") document.body.dataset.layouts = "ready";
    // Simulate a transient failure after changing the query on a paged list.
    const realFetch = window.fetch;
    let failed = false;
    window.fetch = function (path, options) {
      const params = new URL(path, location.href).searchParams;
      if (params.get("q") === "Task") {
        if (!failed) {
          failed = true;
          return Promise.resolve(new Response(null, {status: 503}));
        }
        if (params.get("offset") === "0") document.body.dataset.retry = "first";
      }
      return realFetch(path, options);
    };
    const search = document.getElementById("search");
    search.value = "Task";
    search.dispatchEvent(new Event("input"));
    function retry() {
      if (document.getElementById("err").hidden) { setTimeout(retry, 50); return; }
      document.getElementById("more").click();
    }
    retry();
  }
  check();
})();
`

// Two accounts open the same notebook in the same tab, without an explicit sign-out.
var draftsJS = `(function () {
  const phase = new URLSearchParams(location.search).get("draft");
  if (!phase) return;
  function check() {
    const input = document.querySelector(".composer textarea");
    if (!input) { setTimeout(check, 50); return; }
    if (phase === "write") {
      input.value = "private draft";
      input.dispatchEvent(new Event("input"));
      location.replace("?notes=1&draft=reload");
    } else if (phase === "reload" && input.value === "private draft") {
      location.replace("?notes=1&draft=other");
    } else if (phase === "other" && !input.value && document.getElementById("profile").textContent === "I") {
      document.body.dataset.drafts = "isolated";
    } else document.body.dataset.drafts = phase;
  }
  check();
})();
`

// Use the account menu so the test is independent of the browser's locale.
var viewJS = `(function () {
  "use strict";
  if (!location.search.includes("checkView")) return;
  function check() {
    if (!document.body.dataset.language || !document.querySelector(".node")) { setTimeout(check, 50); return; }
    const root = document.documentElement.dataset, result = document.body.dataset;
    const key = Object.keys(localStorage).find(k => k.startsWith("fm-lang:")).replace("fm-lang:", "fm-view:");
    const bad = ["[1,2]", '{"font":"xxl"}'];
    const phase = Number(sessionStorage.getItem("phase"));
    result.view = "defaults " + phase;
    const defaults = () => root.gfont === "m" && root.fill === "normal" && root.contrast === "normal" &&
      root.cards === "m" && root.arrows === "normal" && root.palette === "standard";
    if (!defaults()) return;
    if (phase < bad.length) {
      localStorage.setItem(key, bad[phase]);
      sessionStorage.setItem("phase", phase + 1);
      location.reload();
      return;
    }
    const dialog = document.getElementById("preferences");
    document.getElementById("profile").click();
    result.view = "appearance";
    const open = () => dialog.querySelector(".openAppearance").click();
    const back = () => dialog.querySelector(".backProfile").click();
    const visible = selector => dialog.querySelector(selector).getBoundingClientRect().width > 0;
    if (visible(".graphView") || !visible(".openAppearance")) return;
    open();
    if (visible(".profileName") || !visible(".viewSample") || !visible(".graphView")) return;
    back();
    if (visible(".graphView") || !visible(".profileName")) return;
    open();
    const choose = (group, value) => dialog.querySelector('[data-view-key="' + group + '"] [value="' + value + '"]').click();
    const reset = () => dialog.querySelector(".resetView").click();
    result.view = "choices";
    let last;
    window.addEventListener("fm-view", e => { last = e.detail; });
    choose("font", "l");
    choose("fill", "full");
    const saved = JSON.parse(localStorage.getItem(key));
    if (root.gfont !== "l" || root.fill !== "full" || saved.font !== "l" || saved.fill !== "full" ||
        last.font !== "l" || window.fmView().fill !== "full" || dialog.querySelectorAll("[data-view-key] [aria-pressed=true]").length !== 6) return;
    result.view = "reset";
    reset();
    if (!defaults() || localStorage.getItem(key) !== null) return;
    result.view = "styles";
    const style = selector => getComputedStyle(document.querySelector(selector));
    const color = key => style("html").getPropertyValue("--" + key);
    const done = color("done"), blocked = color("blocked");
    choose("arrows", "thick");
    choose("font", "l");
    choose("contrast", "high");
    choose("palette", "cvd");
    const size = matchMedia("(max-width: 740px)").matches ? 18 : 13.5;
    if (style(".edge").strokeWidth !== "2.4px" || Number(style(".edge").opacity) < 0.7 ||
        Math.abs(parseFloat(style(".ntitle").fontSize) - size * 1.15) > 0.01 ||
        color("done") === done || color("blocked") === blocked) return;
    reset();
    result.view = "preview";
    const sample = () => dialog.querySelector(".viewSample .box");
    if (!sample() || dialog.scrollWidth > dialog.clientWidth) return;
    const options = dialog.querySelector(".appearanceOptions");
    const top = sample().getBoundingClientRect().top;
    options.scrollTop = options.scrollHeight;
    if (sample().getBoundingClientRect().top !== top || options.scrollWidth > options.clientWidth) return;
    choose("arrows", "thick");
    choose("font", "l");
    if (style(".viewSample .edge").strokeWidth !== style("#graph .edge").strokeWidth ||
        style(".viewSample .ntitle").fontSize !== style("#graph .ntitle").fontSize) return;
    const thickness = () => Number.parseFloat(style("#graph .box").strokeWidth);
    choose("contrast", "soft");
    const soft = thickness();
    choose("contrast", "high");
    if (thickness() < 2 * soft || Number(style("#graph .edge").opacity) < 0.8) return;
    reset();
    result.view = "cards";
    const click = selector => document.querySelector(selector).click();
    const card = () => document.querySelector('.node[data-id="A1"]');
    const attr = name => Number(card().querySelector(".box").getAttribute(name));
    const vb = () => document.querySelector(".diagram").getAttribute("viewBox");
    click('[data-dir="lr"]');
    result.view = "visible card sizes";
    choose("cards", "s");
    const small = card().querySelector(".box").getBoundingClientRect().width;
    const preview = sample().getBoundingClientRect().width;
    choose("cards", "m");
    const medium = card().querySelector(".box").getBoundingClientRect().width;
    const titleSize = () => parseFloat(style("#graph .ntitle").fontSize);
    const labelSize = () => parseFloat(style("#graph .nstate").fontSize);
    const titleText = () => Array.from(card().querySelectorAll(".ntitle"), t => t.textContent).join(" ");
    const mediumTitle = titleSize(), mediumLabel = labelSize(), mediumText = titleText();
    choose("cards", "l");
    const large = card().querySelector(".box").getBoundingClientRect().width;
    if (medium < small * 1.12 || large < medium * 1.12 || sample().getBoundingClientRect().width < preview * 1.3) return;
    result.view = "large card text";
    const note = () => document.querySelector('#graph [data-id="constructor"] .nsummary');
    if (titleSize() < mediumTitle * 1.1 || labelSize() <= mediumLabel ||
        titleText().length <= mediumText.length || card().querySelectorAll(".ntitle").length !== 2 ||
        !note() || note().textContent !== "Check imports" ||
        style(".viewSample .ntitle").fontSize !== style("#graph .ntitle").fontSize ||
        dialog.querySelectorAll(".viewSample .ntitle, .viewSample .nsummary").length !== 2) return;
    const twoLines = titleText();
    choose("fill", "brief");
    if (note() || titleText() !== twoLines) return;
    choose("fill", "full");
    if (card().querySelectorAll(".ntitle").length !== 3 || titleText().length <= twoLines.length) return;
    const largerTitle = titleSize();
    choose("font", "l");
    if (titleSize() <= largerTitle || !note()) return;
    for (const dir of ["tb", "lr"]) {
      click('[data-dir="' + dir + '"]');
      const box = card().querySelector(".box").getBBox();
      for (const t of card().querySelectorAll("text")) {
        const b = t.getBBox();
        if (b.y < 0 || b.y + b.height > box.height || b.x < 0 || b.x + b.width > box.width) return;
      }
    }
    reset();
    const ink = t => { const b = t.getBBox(); return [b.x, b.y + b.height * .22, b.x + b.width, b.y + b.height * .84]; };
    for (const dir of ["tb", "lr"]) {
      click('[data-dir="' + dir + '"]');
      for (const size of ["s", "m", "l"]) for (const fill of ["brief", "normal", "full"]) for (const font of ["s", "m", "l"]) {
        choose("cards", size); choose("fill", fill); choose("font", font);
        result.view = ["overlap", dir, size, fill, font].join(" ");
        if (document.querySelector("#graph .ntitle[textLength], #graph .nsummary[textLength], .viewSample .ntitle[textLength]")) return;
        for (const node of document.querySelectorAll("#graph .node")) {
        const marks = Array.from(node.querySelectorAll("text, .sd"), ink);
        for (let i = 0; i < marks.length; i++) for (let j = 0; j < i; j++) {
          const a = marks[i], b = marks[j];
          if (a[0] < b[2] && b[0] < a[2] && a[1] < b[3] && b[1] < a[3]) return;
        }
        }
      }
    }
    reset();
    result.view = "cards";
    click('[data-zoom="in"]');
    const graph = document.getElementById("graph");
    graph.dispatchEvent(new PointerEvent("pointerdown", { clientX: 30, clientY: 40 }));
    dispatchEvent(new PointerEvent("pointermove", { clientX: 80, clientY: 100 }));
    dispatchEvent(new PointerEvent("pointerup"));
    const moved = vb();
    choose("font", "l");
    if (vb() !== moved) return;
    choose("font", "m");
    const phone = matchMedia("(max-width: 740px)").matches;
    choose("cards", "l");
    const fitted = vb();
    click('[data-zoom="fit"]');
    if (attr("width") !== 248 || attr("height") !== (phone ? 102 : 92) || fitted === moved || fitted !== vb()) return;
    result.view = "brief";
    choose("cards", "m");
    choose("fill", "brief");
    if (attr("height") !== 60 || graph.querySelector(".nmeta, .sd, .nstate") ||
        dialog.querySelector(".viewSample .nmeta")) return;
    choose("cards", "s");
    const title = card().querySelector(".ntitle").getBBox();
    if (attr("width") !== 176 || attr("height") !== (phone ? 55 : 46) || title.y + title.height > attr("height")) return;
    click('[data-dir="tb"]');
    if (attr("width") !== 160 || attr("height") !== (phone ? 55 : 46)) return;
    result.view = "full";
    choose("fill", "full");
    const status = () => document.querySelector('#graph [data-id="LONG-IDENTIFIER-123456"] .nstate').textContent;
    const tip = () => document.querySelector('#graph [data-id="LONG-IDENTIFIER-123456"] .ntip').textContent;
    result.view = "bounds";
    for (const text of card().querySelectorAll("text")) {
      const bounds = text.getBBox();
      if (bounds.y < 0 || bounds.y + bounds.height > attr("height")) return;
    }
    result.view = "full " + status();
    if (attr("height") !== (phone ? 95 : 82) || card().querySelectorAll(".ntitle").length !== 2 ||
        !tip().endsWith("Waiting for an answer · 2 h")) return;
    for (const other of graph.querySelectorAll('.node:not([data-id="LONG-IDENTIFIER-123456"]) .nstate')) {
      if (/·|NaN/.test(other.textContent)) return;
    }
    back();
    dialog.querySelector('[lang="ru"]').click();
    open();
    if (!tip().endsWith(" · 2 ч")) return;
    back();
    dialog.querySelector('[lang="en"]').click();
    open();
    // Which label fits depends on the fonts; the widest card has room for the time.
    choose("cards", "l");
    click('[data-dir="lr"]');
    result.view = "label " + status();
    if (!/^Waiting( for an answer)? · 2 h$/.test(status())) return;
    // A size picked while the list is open must not leave a squeezed label.
    choose("cards", "m");
    const shown = status();
    click('[data-tab="list"]');
    choose("cards", "l");
    choose("cards", "m");
    click('[data-tab="graph"]');
    result.view = "tab " + shown + " / " + status();
    if (status() !== shown || document.querySelector('#graph [data-id="LONG-IDENTIFIER-123456"] .nstate[textLength]')) return;
    reset();
    result.view = "storage";
    const sync = (k, value) => {
      localStorage.setItem(k, value);
      dispatchEvent(new StorageEvent("storage", { key: k, newValue: value }));
    };
    sync(key + "other", JSON.stringify(saved));
    if (!defaults()) return;
    sync(key, JSON.stringify(saved));
    if (root.gfont !== "l" || root.fill !== "full") return;
    for (const invalid of ["{", "null", '{"extra":1}', '{"fill":"?"}']) {
      sync(key, invalid);
      if (!defaults()) return;
    }
    // one unknown choice, say from a newer hub, does not drop the others
    sync(key, '{"font":"l","fill":"?","extra":1}');
    if (root.gfont !== "l" || root.fill !== "normal") return;
    reset();
    result.view = "private";
    const descriptor = Object.getOwnPropertyDescriptor(window, "localStorage");
    Object.defineProperty(window, "localStorage", { get() { throw new Error("disabled"); } });
    choose("font", "s");
    if (root.gfont !== "s" || window.fmView().font !== "s") return;
    reset();
    Object.defineProperty(window, "localStorage", descriptor);
    if (!defaults()) return;
    dialog.close();
    result.view = "ok";
  }
  check();
})();
`

var profileJS = `(function () {
  "use strict";
  function choose() {
    var button = document.getElementById("profile");
    if (button.hidden) { setTimeout(choose, 50); return; }
    button.click();
    var dialog = document.getElementById("preferences");
    dialog.querySelector('[lang="ru"]').click();
    var switched = dialog.open && document.documentElement.lang === "ru";
    dialog.querySelector('[lang="en"]').click();
    if (switched && document.documentElement.lang === "en" && !document.querySelector("#info [data-lang]")) {
      document.body.dataset.language = "profile";
    }
    dialog.close();
    if (location.hash === "#A1") {
      function openNotes() {
        var b = document.querySelector(".itemNotes");
        if (!b) { setTimeout(openNotes, 50); return; }
        b.click();
        var feed = document.querySelector(".feed").getBoundingClientRect();
        var send = document.querySelector(".composer .send").getBoundingClientRect();
        var panel = document.querySelector(".detail").getBoundingClientRect();
        if (feed.height >= 80 && send.top >= feed.bottom && send.bottom <= Math.min(innerHeight, panel.bottom) &&
            send.right <= innerWidth) document.body.dataset.notebook = "fits";
        if (document.querySelector(".scope [aria-pressed=true]").textContent === "A1" &&
            document.querySelector(".destLabel").textContent.startsWith("A1 · ")) document.body.dataset.taskNotes = "open";
      }
      openNotes();
    }
  }
  choose();
})();
`

// driveJS acts as the person in the card of the item on screen, once the page shows rev 3:
// picks done, writes a note with markup in it, and presses Move. It is served by the test's
// proxy, so the page's CSP lets it run as a script of the same origin.
var driveJS = `(function () {
  "use strict";
  function step() {
    var status = document.querySelector('[data-move="status"]');
    if (!status || document.body.dataset.rev !== "3") { setTimeout(step, 50); return; }
    var detail = document.getElementById("detail");
    var node = document.querySelector('.node[data-id="constructor"]');
    function position() {
      return JSON.stringify([node.getBoundingClientRect(), node.ownerSVGElement.getAttribute("viewBox")]);
    }
    document.querySelector('[data-zoom="in"]').click();
    var before = position();
    var fits = detail.scrollWidth <= detail.clientWidth;
    document.getElementById("summary").click();
    var stable = fits && detail.hidden && !document.getElementById("info").hidden && before === position();
    document.getElementById("dismiss").click();
    stable = stable && before === position();
    node.dispatchEvent(new MouseEvent("click", {bubbles: true}));
    if (stable && !detail.hidden && before === position()) document.body.dataset.panels = "stable";
    document.querySelector('.node[data-id="A1"]').dispatchEvent(new MouseEvent("click", {bubbles: true}));
    document.querySelector('[data-move="status"]').click();
    document.querySelector('[data-choice="review"]').click();
    node.dispatchEvent(new MouseEvent("click", {bubbles: true}));
    status = document.querySelector('[data-move="status"]');
    status.click();
    document.querySelector('[data-choice="review"]').click();
    var auto = document.querySelectorAll(".stageMeter .passed").length === 2 &&
      document.querySelectorAll(".stageMeter .active").length === 1;
    document.querySelector(".toast:last-child .revert").click();
    if (auto && document.querySelectorAll(".stageMeter .passed").length === 1) document.body.dataset.stages = "automatic";
    document.querySelector('[data-move="status"]').click();
    document.querySelector('[data-choice="wait-me"]').click();
    if (document.querySelector('[data-move="send"]').disabled) document.body.dataset.question = "required";
    document.querySelector(".questionMenu textarea").dispatchEvent(new KeyboardEvent("keydown", {key: "Escape", bubbles: true}));
    document.querySelector('[data-move="status"]').click();
    document.querySelector(".withNote input").click();
    document.querySelector('[data-choice="done"]').click();
    var note = document.querySelector('[data-move="note"]');
    note.value = ` + jsString("Merged it myself. "+xss("move")) + `;
    note.dispatchEvent(new Event("input"));
    document.querySelector('[data-move="send"]').click();
    function attach() {
      if (!document.querySelector(".moveNote.pending")) { setTimeout(attach, 50); return; }
      document.getElementById("notesBtn").click();
      var area = document.querySelector(".composer textarea");
      area.value = "Draft before attaching";
      area.dispatchEvent(new Event("input"));
      document.querySelector(".destTrigger").click();
      var search = document.querySelector(".optionQuery input");
      search.value = "cycle one";
      search.dispatchEvent(new Event("input"));
      var found = document.querySelectorAll(".pickOption").length === 1;
      search.value = "constructor";
      search.dispatchEvent(new Event("input"));
      search.dispatchEvent(new KeyboardEvent("keydown", {key: "Enter", bubbles: true}));
      if (found && document.querySelector(".destLabel").textContent.startsWith("constructor · ") &&
          document.querySelector(".composer textarea").value === "Draft before attaching") document.body.dataset.picker = "attached";
      document.querySelector(".composer .send").click();
    }
    attach();
  }
  step();
})();
`

// jsString is s as a JavaScript string literal.
func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// needBrowser is the browser for a test in a real browser. The test is skipped when no
// Chromium-based browser is found, unless FLAGMAN_HUB_TEST_BROWSER_REQUIRED is set (CI on Linux).
func needBrowser(t *testing.T) string {
	t.Helper()
	browser := findBrowser()
	if browser == "" {
		if os.Getenv("FLAGMAN_HUB_TEST_BROWSER_REQUIRED") != "" {
			t.Fatal("no browser found; set FLAGMAN_HUB_TEST_BROWSER")
		}
		t.Skip("no Chromium-based browser; set FLAGMAN_HUB_TEST_BROWSER")
	}
	return browser
}

// testHub is a hub for a test in a browser, and the listener of the stand-in for
// oauth2-proxy in front of it that the browser talks to: each test serves its own proxy there.
type testHub struct {
	t     *testing.T
	base  string // the front's address: the origin the browser sees
	hub   string // the hub's own address
	front net.Listener
}

func startTestHub(t *testing.T, tune ...func(*config.Config)) *testHub {
	t.Helper()
	front, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + front.Addr().String()
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), LogLevel: slog.LevelInfo, BaseURL: base,
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	for _, f := range tune {
		f(&cfg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, slog.New(slog.DiscardHandler), func(a string) { addrc <- a }) }()
	var hubAddr string
	select {
	case hubAddr = <-addrc:
	case err := <-done:
		cancel()
		t.Fatalf("serve: %v", err)
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("hub did not start")
	}
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return &testHub{t: t, base: base, hub: "http://" + hubAddr, front: front}
}

// send sends a request to the hub as that person, from the hub's own pages. It may be called
// from any goroutine.
func (th *testHub) send(login, method, path string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, th.hub+path, rd)
	req.Header.Set("X-Forwarded-User", login)
	req.Header.Set("X-Forwarded-Preferred-Username", login)
	req.Header.Set("Origin", th.base)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out, nil
}

// as is send from the test's goroutine: a failure to send ends the test.
func (th *testHub) as(login, method, path string, body any) (int, []byte) {
	th.t.Helper()
	code, out, err := th.send(login, method, path, body)
	if err != nil {
		th.t.Fatal(err)
	}
	return code, out
}

// headless opens page in the browser with args (--dump-dom, --screenshot=...) and returns
// what it printed.
func headless(t *testing.T, browser, page string, args ...string) (stdout, stderr string) {
	t.Helper()
	cmdCtx, stop := context.WithTimeout(context.Background(), 90*time.Second)
	defer stop()
	args = append([]string{"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
		"--user-data-dir=" + t.TempDir(), "--virtual-time-budget=10000"}, append(args, page)...)
	cmd := exec.CommandContext(cmdCtx, browser, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil && out.Len() == 0 && !strings.HasPrefix(args[len(args)-2], "--screenshot") {
		t.Fatalf("browser: %v\n%s", err, errb.String())
	}
	return out.String(), errb.String()
}

// TestSubgraphPageInBrowser opens the page of a graph whose item A3 links to the graph B, and
// the page of B: A3 carries B's progress and a link to it, shows the status the hub computes
// from B everywhere (so A4, which depends on A3, follows it), takes B's changes without a
// reload, and B's header leads back to both of its parents. Titles with markup stay text.
func TestSubgraphPageInBrowser(t *testing.T) {
	browser := needBrowser(t)
	th := startTestHub(t)

	publish := func(login string, snap map[string]any) string {
		t.Helper()
		code, out := th.as(login, "POST", "/api/v1/graphs", map[string]any{"snapshot": snap})
		if code != http.StatusCreated {
			t.Fatalf("publish: %d %s", code, out)
		}
		var g struct{ ID string }
		if err := json.Unmarshal(out, &g); err != nil {
			t.Fatal(err)
		}
		return g.ID
	}
	// B: two of three items done, the third one as given.
	subSnap := func(third string) map[string]any {
		stage := -1
		if third == "done" {
			stage = 1
		}
		return map[string]any{
			"version": 1, "lang": "en",
			"task":   map[string]any{"key": "T-2", "title": "Worker " + xss("subtitle")},
			"stages": []any{"plan", "code"},
			"items": []any{
				map[string]any{"id": "B1", "title": "One " + xss("b1"), "stage": 1, "status": "done"},
				map[string]any{"id": "B2", "title": "Two", "stage": 1, "status": "done"},
				map[string]any{"id": "B3", "title": "Three", "stage": stage, "status": third},
			},
		}
	}
	b := publish("ivan", subSnap("todo"))
	a := publish("maria", map[string]any{
		"version": 1, "lang": "ru",
		"task":   map[string]any{"key": "T-1", "title": "Payments " + xss("parent")},
		"stages": []any{"plan", "code"},
		"items": []any{
			// recorded as not started: the hub computes "doing" from B
			map[string]any{"id": "A3", "title": "Retry " + xss("a3"), "stage": -1, "status": "todo", "sub": b},
			map[string]any{"id": "A4", "title": "After", "stage": -1, "status": "todo",
				"deps": []any{map[string]any{"id": "A3"}}},
		},
	})
	c := publish("ivan", map[string]any{
		"version": 1, "lang": "en",
		"task":   map[string]any{"title": "Mobile " + xss("other")},
		"stages": []any{"plan", "code"},
		"items":  []any{map[string]any{"id": "M5", "title": "App " + xss("m5"), "stage": -1, "status": "todo", "sub": b}},
	})

	// The proxy: maria on every request, /xss-hit counted. The first stream of each run stays
	// open for two seconds (the browser dumps the page only once no request is open), later
	// ones get 204. On a live run B is finished while that stream is open, and the proxy
	// notes whether the page read the summaries again before the stream ended, which only
	// the stream's subgraph event can make it do.
	target, _ := url.Parse(th.hub)
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.FlushInterval = -1
	rp.ErrorLog = log.New(io.Discard, "", 0)
	var mu sync.Mutex
	var hits []string
	var changes sync.WaitGroup
	streamOpen, live, changed, byEvent := false, false, false, false
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/xss-hit" {
			mu.Lock()
			hits = append(hits, r.URL.RawQuery)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path == "/api/v1/graphs/"+a+"/subgraphs" {
			mu.Lock()
			if changed {
				byEvent = true
			}
			mu.Unlock()
		}
		if strings.HasSuffix(r.URL.Path, "/stream") {
			mu.Lock()
			first, post := streamOpen, live
			streamOpen, live = false, false
			mu.Unlock()
			if !first {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if post {
				changes.Add(1)
				go func() {
					defer changes.Done()
					time.Sleep(500 * time.Millisecond)
					// B3 now links to B itself: a cycle, which A3's card notes
					finished := subSnap("done")
					finished["items"].([]any)[2].(map[string]any)["sub"] = b
					body := map[string]any{"base_rev": 1, "snapshot": finished}
					if code, out, err := th.send("ivan", "PUT", "/api/v1/graphs/"+b+"/snapshot", body); err != nil || code != http.StatusOK {
						t.Errorf("finish B: %d %s %v", code, out, err)
					}
					mu.Lock()
					changed = true
					mu.Unlock()
				}()
			}
			sctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			r = r.WithContext(sctx)
			defer func() {
				mu.Lock()
				changed = false // what the page reads after the stream ends does not count
				mu.Unlock()
			}()
		}
		r.Header.Set("X-Forwarded-User", "maria")
		r.Header.Set("X-Forwarded-Preferred-Username", "maria")
		rp.ServeHTTP(w, r)
	})}
	go srv.Serve(th.front)
	t.Cleanup(func() { srv.Close() })

	open := func(page string, withChange bool) string {
		t.Helper()
		mu.Lock()
		streamOpen, live = true, withChange
		mu.Unlock()
		html, stderr := headless(t, browser, th.base+page, "--dump-dom")
		changes.Wait()
		t.Cleanup(func() {
			if t.Failed() {
				t.Logf("%s:\n%s\nbrowser:\n%s", page, html, stderr)
			}
		})
		return html
	}
	node := func(html, id string) string {
		mm := regexp.MustCompile(`<g class="node st-([a-z-]+)[^"]*" data-id="` + id + `"`).FindStringSubmatch(html)
		if mm == nil {
			return ""
		}
		return mm[1]
	}

	// The page speaks the language of the browser, which differs between machines.
	// Before the change: B is two of three done, so A3 is in progress and A4 waits for it.
	before := open("/g/"+a+"#A3", false)
	for _, want := range []string{
		`href="/g/` + b + `"`,
		"Worker &lt;img src=/xss-hit?subtitle",
		"Retry &lt;img src=/xss-hit?a3",
	} {
		if !strings.Contains(before, want) {
			t.Errorf("before the change, the page lacks %q", want)
		}
	}
	if !says(before, "подграф: 2 из 3", "subgraph: 2 of 3") {
		t.Error("before the change, the page lacks the progress of B")
	}
	if !says(before, "в графе владельца ещё не начата", "the owner's graph still says not started") {
		t.Error("before the change, the page does not say that the owner's snapshot lags")
	}
	// A3 takes its status from B: its card shows the status without the menu, and a line saying why
	if !strings.Contains(before, `class="linkedStatus state-doing"`) {
		t.Error("the card of A3 lacks the status computed from B")
	}
	if strings.Contains(before, `data-move="status"`) {
		t.Error("the card of A3, linked to a subgraph, has the status menu")
	}
	if !says(before, "Статус и стадию этого пункта задаёт подграф", "status and stage come from its subgraph") {
		t.Error("the card of A3 does not say that its status comes from the subgraph")
	}
	if got := node(before, "A3"); got != "doing" {
		t.Errorf("before the change, A3 is %q, want the computed doing", got)
	}
	if got := node(before, "A4"); got != "blocked" {
		t.Errorf("before the change, A4 is %q, want blocked", got)
	}

	// B is finished while the page is open: A3 is done and A4 can start, without a reload.
	after := open("/g/"+a+"#A3", true)
	if !says(after, "подграф: 3 из 3", "subgraph: 3 of 3") {
		t.Error("after the change, the page lacks the progress of B")
	}
	if !says(after, "Связи подграфов замыкаются в цикл или слишком глубоки", "The subgraph links loop or go too deep") {
		t.Error("after the change, A3's card lacks the note on the cycle below it")
	}
	if says(before, "замыкаются в цикл", "links loop or go too deep") {
		t.Error("before the change, A3's card notes a cycle there is not")
	}
	if got := node(after, "A3"); got != "done" {
		t.Errorf("after the change, A3 is %q, want done", got)
	}
	if got := node(after, "A4"); got != "ready" {
		t.Errorf("after the change, A4 is %q, want ready", got)
	}
	mu.Lock()
	if !byEvent {
		t.Error("the page did not read the summaries again on the stream's subgraph event")
	}
	mu.Unlock()

	// The owner records A3 done, then B is reopened: A3 follows B back to in progress, and A4,
	// whose dependency A3's recorded last stage would still meet, waits for it again.
	reopen := []struct {
		login, id string
		rev       int
		snap      map[string]any
	}{
		{"maria", a, 1, map[string]any{
			"version": 1, "lang": "ru",
			"task":   map[string]any{"key": "T-1", "title": "Payments " + xss("parent")},
			"stages": []any{"plan", "code"},
			"items": []any{
				map[string]any{"id": "A3", "title": "Retry " + xss("a3"), "stage": 1, "status": "done", "sub": b},
				map[string]any{"id": "A4", "title": "After", "stage": -1, "status": "todo",
					"deps": []any{map[string]any{"id": "A3"}}},
			},
		}},
		{"ivan", b, 2, subSnap("todo")},
	}
	for _, p := range reopen {
		body := map[string]any{"base_rev": p.rev, "snapshot": p.snap}
		if code, out, err := th.send(p.login, "PUT", "/api/v1/graphs/"+p.id+"/snapshot", body); err != nil || code != http.StatusOK {
			t.Fatalf("reopen: %s: %d %s %v", p.id, code, out, err)
		}
	}
	reopened := open("/g/"+a+"#A3", false)
	if got := node(reopened, "A3"); got != "doing" {
		t.Errorf("after B is reopened, A3 is %q, want the computed doing", got)
	}
	if got := node(reopened, "A4"); got != "blocked" {
		t.Errorf("after B is reopened, A4 is %q, want blocked again", got)
	}

	// B's header: both parents, each a link to its graph.
	sub := open("/g/"+b, false)
	nav := regexp.MustCompile(`(?s)<nav class="parents" id="parents"[^>]*>.*?</nav>`).FindString(sub)
	if tag := nav[:strings.IndexByte(nav+">", '>')]; nav == "" || strings.Contains(tag, "hidden") {
		t.Error("the page of B has no visible header of parents")
	}
	for _, want := range []string{
		`href="/g/` + a + `"`, `href="/g/` + c + `"`, ">A3<", ">M5<",
		"Payments &lt;img src=/xss-hit?parent", "Mobile &lt;img src=/xss-hit?other",
	} {
		if !strings.Contains(nav, want) {
			t.Errorf("the header of parents lacks %q", want)
		}
	}

	mu.Lock()
	got := append([]string(nil), hits...)
	mu.Unlock()
	if len(got) > 0 {
		t.Errorf("markup from a graph ran in the page: /xss-hit?%s", strings.Join(got, ", /xss-hit?"))
	}
	for _, html := range []string{before, after, reopened, sub} {
		if regexp.MustCompile(`<(?:img|script)[^>]*xss-hit`).MatchString(html) {
			t.Error("markup from a graph became elements")
		}
	}
}

// TestHandOverInBrowser: an admin hands a graph to another person from the graph's info
// panel; a login the hub does not know is refused in place; a member sees no such control.
func TestHandOverInBrowser(t *testing.T) {
	browser := needBrowser(t)
	th := startTestHub(t, func(c *config.Config) { c.Admins = []string{"alice"} })
	for _, login := range []string{"alice", "maria"} { // signed in once, so the hub knows them
		if code, out := th.as(login, "GET", "/api/v1/me", nil); code != http.StatusOK {
			t.Fatalf("%s: %d %s", login, code, out)
		}
	}
	code, out := th.as("ivan", "POST", "/api/v1/graphs", map[string]any{"snapshot": map[string]any{
		"version": 1, "lang": "en", "task": map[string]any{"title": "Handed " + xss("title")},
		"stages": []any{"plan", "done"}, "items": []any{map[string]any{"id": "A1", "title": "One", "stage": -1, "status": "todo"}},
	}})
	if code != http.StatusCreated {
		t.Fatalf("publish: %d %s", code, out)
	}
	var g struct{ ID string }
	if err := json.Unmarshal(out, &g); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	viewer := "alice"
	target, _ := url.Parse(th.hub)
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.FlushInterval = -1
	rp.ErrorLog = log.New(io.Discard, "", 0)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		login := viewer
		mu.Unlock()
		if r.URL.Path == "/drive.js" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			io.WriteString(w, handOverJS)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/stream") { // EventSource stops: the browser can dump the page
			w.WriteHeader(http.StatusNoContent)
			return
		}
		r.Header.Set("X-Forwarded-User", login)
		r.Header.Set("X-Forwarded-Preferred-Username", login)
		if strings.HasPrefix(r.URL.Path, "/g/") {
			// the page as the hub serves it, CSP included, plus drive.js of the same origin
			rec := httptest.NewRecorder()
			rp.ServeHTTP(rec, r)
			for k, v := range rec.Header() {
				if k != "Content-Length" {
					w.Header()[k] = v
				}
			}
			w.WriteHeader(rec.Code)
			w.Write(bytes.Replace(rec.Body.Bytes(), []byte("</head>"), []byte(`<script src="/drive.js" defer></script></head>`), 1))
			return
		}
		rp.ServeHTTP(w, r)
	})}
	go srv.Serve(th.front)
	t.Cleanup(func() { srv.Close() })

	html, stderr := headless(t, browser, th.base+"/g/"+g.ID, "--dump-dom")
	for _, want := range []string{`data-refused="login"`, `data-handed="maria"`} {
		if !strings.Contains(html, want) {
			t.Fatalf("admin page: no %s\n%s\n%s", want, html, stderr)
		}
	}
	code, out = th.as("maria", "GET", "/api/v1/graphs/"+g.ID, nil)
	if code != http.StatusOK || !strings.Contains(string(out), `"login":"maria"`) {
		t.Fatalf("owner after the page: %d %s", code, out)
	}

	mu.Lock()
	viewer = "maria"
	mu.Unlock()
	html, stderr = headless(t, browser, th.base+"/g/"+g.ID, "--dump-dom")
	if !strings.Contains(html, `data-handover="hidden"`) {
		t.Fatalf("member page: the control shows\n%s\n%s", html, stderr)
	}
}

// handOverJS opens the info panel and, if the hand-over control is there, tries a login the
// hub does not know and then maria. Marks on <body> say what happened.
var handOverJS = `(function () {
  "use strict";
  var loading = 0, waiting = 0;
  function step() {
    var box = document.getElementById("handover");
    var ready = document.body.dataset.rev || document.querySelector(".node");
    if (!ready) {
      if (loading++ < 200) setTimeout(step, 50); else document.body.dataset.handover = "not-loaded";
      return;
    }
    if (box.hidden) {
      // a member: the box stays hidden once /me has answered
      if (waiting++ < 40) { setTimeout(step, 50); return; }
      document.body.dataset.handover = "hidden";
      return;
    }
    box.querySelector(".open").click();
    var input = box.querySelector("input[name=login]");
    input.value = "nobody-here";
    box.querySelector("form").requestSubmit();
    function refused() {
      var msg = box.querySelector("p.bad");
      if (!msg) { setTimeout(refused, 50); return; }
      document.body.dataset.refused = input.isConnected ? "login" : "closed";
      input.value = "@maria";
      box.querySelector("form").requestSubmit();
      function handed() {
        var sub = document.getElementById("sub").textContent;
        if (box.querySelector("form") || sub.indexOf("maria") < 0) { setTimeout(handed, 50); return; }
        document.body.dataset.handed = "maria";
      }
      handed();
    }
    refused();
  }
  step();
})();
`
