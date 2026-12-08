package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

type fakeDB struct{ err error }

func (f fakeDB) Ping(context.Context) error { return f.err }

func newServer(db Pinger) (http.Handler, *bytes.Buffer) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	web := fstest.MapFS{
		"index.html":      {Data: []byte("<!DOCTYPE html><title>hub</title>")},
		"assets/app.js":   {Data: []byte("// js")},
		"docs/index.html": {Data: []byte("<!DOCTYPE html><title>docs</title>")},
	}
	return New(Options{Log: log, DB: db, Web: web, Version: "1.2.3"}), &logs
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestHealthz(t *testing.T) {
	h, _ := newServer(fakeDB{err: errors.New("down")})
	// liveness does not depend on the database
	if rec := get(h, "/healthz"); rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Fatalf("/healthz: %d %q", rec.Code, rec.Body)
	}
}

func TestReadyz(t *testing.T) {
	h, _ := newServer(fakeDB{})
	if rec := get(h, "/readyz"); rec.Code != http.StatusOK {
		t.Fatalf("/readyz with a working db: %d", rec.Code)
	}
	h, _ = newServer(fakeDB{err: errors.New("disk I/O error")})
	rec := get(h, "/readyz")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz with a broken db: %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "disk I/O") {
		t.Fatal("internal error leaked into the response")
	}
}

func TestVersionAndStatic(t *testing.T) {
	h, _ := newServer(fakeDB{})
	if rec := get(h, "/version"); rec.Body.String() != "1.2.3\n" {
		t.Fatalf("/version: %q", rec.Body)
	}
	rec := get(h, "/")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<title>hub</title>") {
		t.Fatalf("/: %d %q", rec.Code, rec.Body)
	}
	if rec := get(h, "/nope.js"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing file: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/healthz", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz: %d", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h, _ := newServer(fakeDB{})
	for _, path := range []string{"/", "/healthz", "/missing"} {
		hdr := get(h, path).Header()
		csp := hdr.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "script-src 'self'", "frame-ancestors 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s: CSP %q lacks %q", path, csp, want)
			}
		}
		if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
			t.Errorf("%s: CSP allows inline code: %q", path, csp)
		}
		if hdr.Get("X-Content-Type-Options") != "nosniff" || hdr.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s: headers %v", path, hdr)
		}
	}
}

func TestRequestLog(t *testing.T) {
	h, logs := newServer(fakeDB{})
	get(h, "/version?code=SECRET-123")
	get(h, "/healthz") // debug level: not written at info

	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("want one log line, got %d: %s", len(lines), logs)
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
		t.Fatalf("log is not JSON: %v", err)
	}
	if entry["path"] != "/version" || entry["status"] != float64(200) || entry["method"] != "GET" {
		t.Fatalf("log entry: %v", entry)
	}
	if strings.Contains(logs.String(), "SECRET-123") {
		t.Fatal("query string leaked into the log")
	}
}

func TestNoDirectoryListing(t *testing.T) {
	h, _ := newServer(fakeDB{})
	if rec := get(h, "/assets/"); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "app.js") {
		t.Fatalf("/assets/: %d %q", rec.Code, rec.Body)
	}
	if rec := get(h, "/assets/app.js"); rec.Code != http.StatusOK {
		t.Fatalf("/assets/app.js: %d", rec.Code)
	}
	if rec := get(h, "/docs/"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "docs") {
		t.Fatalf("/docs/ with index.html: %d", rec.Code)
	}
}

func TestHSTSOnlyOverTLS(t *testing.T) {
	h, _ := newServer(fakeDB{})
	if v := get(h, "/healthz").Header().Get("Strict-Transport-Security"); v != "" {
		t.Fatalf("HSTS over plain HTTP: %q", v)
	}
	req := httptest.NewRequest(http.MethodGet, "https://hub.example.com/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.HasPrefix(rec.Header().Get("Strict-Transport-Security"), "max-age=") {
		t.Fatalf("no HSTS over TLS: %v", rec.Header())
	}
}

func TestLongPathIsCutInLog(t *testing.T) {
	h, logs := newServer(fakeDB{})
	get(h, "/"+strings.Repeat("a", 5000))
	if logs.Len() > 1000 {
		t.Fatalf("log line is %d bytes", logs.Len())
	}
	if !strings.Contains(logs.String(), `"path":"/aaa`) || !strings.Contains(logs.String(), `a..."`) {
		t.Fatalf("cut path not logged: %s", logs)
	}
}
