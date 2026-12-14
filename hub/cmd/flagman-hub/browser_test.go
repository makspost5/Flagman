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
	as := func(login, method, path string, body any) (int, []byte) {
		t.Helper()
		code, out, err := send(login, method, path, body)
		if err != nil {
			t.Fatal(err)
		}
		return code, out
	}

	// Ivan publishes a graph with markup in every text a person writes, ids included.
	odd := `B"><img src=/xss-hit?id>` // an item id, which ends up in attributes
	snapshot := map[string]any{
		"version": 1, "lang": "en",
		"task":     map[string]any{"key": "T-1", "title": "Task " + xss("task"), "links": []any{map[string]any{"label": xss("tasklink"), "href": "https://tracker.example.com/T-1"}}},
		"stages":   []any{"plan", "code <img src=/xss-hit?stage onerror=fetch('/xss-hit?stage-js')>", "done"},
		"groups":   []any{map[string]any{"id": "G", "title": xss("group")}},
		"sessions": []any{map[string]any{"id": "S1", "name": "one " + xss("session"), "note": xss("note"), "queue": []any{"A1"}}},
		"items": []any{
			map[string]any{"id": "A1", "title": "First " + xss("title"), "group": "G", "session": "S1", "stage": 0, "status": "wait-me",
				"wait": "Which way? " + xss("wait"), "summary": xss("summary"), "details": []any{xss("details")},
				// with this, every item is in a cycle: no item has the depth 0 the layout starts from
				"deps":  []any{map[string]any{"id": odd, "kind": "part"}},
				"links": []any{map[string]any{"label": xss("link"), "href": "https://git.example.com/pr/1"}}},
			map[string]any{"id": odd, "title": "Second", "stage": -1, "status": "todo",
				"deps": []any{map[string]any{"id": "A1", "note": xss("dep")}}},
			// another cycle, which the hub accepts too, and ids that are names of Object's own properties
			map[string]any{"id": "constructor", "title": "Cycle one", "stage": -1, "status": "todo",
				"deps": []any{map[string]any{"id": "__proto__"}}},
			map[string]any{"id": "__proto__", "title": "Cycle two", "stage": -1, "status": "todo",
				"deps": []any{map[string]any{"id": "constructor"}}},
		},
		"conflicts": []any{map[string]any{"a": "A1", "b": odd, "why": xss("why")}},
		"history":   []any{map[string]any{"rev": 3, "at": "2026-12-08T10:00:00", "msg": "add " + xss("history")}},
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
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/xss-hit" {
			mu.Lock()
			hits = append(hits, r.URL.RawQuery)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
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
		r.Header.Set("X-Forwarded-User", "maria")
		r.Header.Set("X-Forwarded-Preferred-Username", "maria")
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
		"Answered, waiting for the agent",
		"Which way? &lt;img src=/xss-hit?wait",     // the question, as text
		"Ivan's note &lt;img src=/xss-hit?comment", // a note
		"Take the first way. &lt;img src=/xss-hit?answer",
		"First &lt;img src=/xss-hit?title",
		"live-update-marker", // came over the stream after the page loaded
		"@ivan",
		"This entry was hidden.",
		"Cycle one",
		`id="notesBtn"`, "💬 Notes", // the notes on the whole graph open from a button
		"<textarea", // A1 waits for an answer: its box is open at once
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if !regexp.MustCompile(`<g class="node st-wait-me[^"]*\banswered\b[^"]*" data-id="A1"`).MatchString(html) {
		t.Error("node A1 is not marked answered")
	}
	for _, hidden := range []string{"hidden-text-marker", "hidden-live-marker"} {
		if strings.Contains(html, hidden) {
			t.Errorf("the page shows the text of a hidden entry: %s", hidden)
		}
	}
	if !regexp.MustCompile(`<h4>Notes \(\d+\)</h4>`).MatchString(html) {
		t.Error("the notes of A1 have no heading with their count")
	}
	if regexp.MustCompile(`<aside class="detail" id="detail" hidden`).MatchString(html) {
		t.Error("the card is hidden while an item is picked")
	}
	// The same page with nothing picked: the card is hidden and the graph has the whole width.
	page = base + "/g/" + g.ID
	closed, _ := runBrowser("--dump-dom")
	for _, want := range []string{`<div class="main nodetail">`, `<aside class="detail" id="detail" hidden`} {
		if !strings.Contains(closed, want) {
			t.Errorf("with nothing picked the page lacks %q", want)
		}
	}
	// An item that waits for nothing: its comment box is a button until asked for.
	page = base + "/g/" + g.ID + "#constructor"
	quiet, _ := runBrowser("--dump-dom")
	if !strings.Contains(quiet, `class="opener"`) || strings.Contains(quiet, "<textarea") {
		t.Error("the comment box of an item that waits for nothing is open")
	}
	if n := strings.Count(html, `<g class="node `); n != 4 {
		t.Errorf("%d nodes in the graph, want 4", n)
	}
	if t.Failed() {
		t.Logf("page:\n%s\nbrowser:\n%s", html, stderr)
	}
}
