package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/makspost5/Flagman/hub/internal/auth"
	"github.com/makspost5/Flagman/hub/internal/store"
)

type fakeDB struct{ err error }

func (f fakeDB) Ping(context.Context) error { return f.err }

func newServer(t *testing.T, db Pinger) (http.Handler, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	web := fstest.MapFS{
		"index.html":      {Data: []byte("<!DOCTYPE html><title>hub</title>")},
		"assets/app.js":   {Data: []byte("// js")},
		"docs/index.html": {Data: []byte("<!DOCTYPE html><title>docs</title>")},
	}
	return New(Options{Log: log, DB: db, Web: web, Version: "1.2.3", Auth: testAuth(t, log)}), &logs
}

func testAuth(t *testing.T, log *slog.Logger) *auth.Service {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	authn, err := auth.New(context.Background(), st.DB, auth.Config{Log: log})
	if err != nil {
		t.Fatal(err)
	}
	return authn
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestHealthz(t *testing.T) {
	h, _ := newServer(t, fakeDB{err: errors.New("down")})
	// liveness does not depend on the database
	if rec := get(h, "/healthz"); rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Fatalf("/healthz: %d %q", rec.Code, rec.Body)
	}
}

func TestReadyz(t *testing.T) {
	h, _ := newServer(t, fakeDB{})
	if rec := get(h, "/readyz"); rec.Code != http.StatusOK {
		t.Fatalf("/readyz with a working db: %d", rec.Code)
	}
	h, _ = newServer(t, fakeDB{err: errors.New("disk I/O error")})
	rec := get(h, "/readyz")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz with a broken db: %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "disk I/O") {
		t.Fatal("internal error leaked into the response")
	}
}

func TestVersionAndStatic(t *testing.T) {
	h, _ := newServer(t, fakeDB{})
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
	h, _ := newServer(t, fakeDB{})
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
		if hdr.Get("X-Content-Type-Options") != "nosniff" || hdr.Get("Referrer-Policy") != "same-origin" {
			t.Errorf("%s: headers %v", path, hdr)
		}
	}
}

func TestRequestLog(t *testing.T) {
	h, logs := newServer(t, fakeDB{})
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
	h, _ := newServer(t, fakeDB{})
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
	h, _ := newServer(t, fakeDB{})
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
	h, logs := newServer(t, fakeDB{})
	get(h, "/"+strings.Repeat("a", 5000))
	if logs.Len() > 1000 {
		t.Fatalf("log line is %d bytes", logs.Len())
	}
	if !strings.Contains(logs.String(), `"path":"/aaa`) || !strings.Contains(logs.String(), `a..."`) {
		t.Fatalf("cut path not logged: %s", logs)
	}
}

func TestMeAndUnknownAPI(t *testing.T) {
	h, _ := newServer(t, fakeDB{})
	rec := get(h, "/api/v1/me")
	var body struct {
		Error struct {
			Code    string  `json:"code"`
			Message string  `json:"message"`
			Field   *string `json:"field"`
		} `json:"error"`
	}
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != "Bearer" ||
		json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Error.Code != "unauthorized" {
		t.Fatalf("/api/v1/me anonymous: %d %s", rec.Code, rec.Body)
	}
	rec = get(h, "/api/v1/nothing")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"not_found"`) ||
		!strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("unknown API path: %d %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type %q", ct)
	}
	if rec := get(h, "/signin"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "not set up") {
		t.Fatalf("/signin: %d", rec.Code)
	}
}

func TestInfo(t *testing.T) {
	h, _ := newServer(t, fakeDB{})
	rec := get(h, "/api/v1/info")
	var got map[string]any
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("/api/v1/info: %d %s", rec.Code, rec.Body)
	}
	want := `{"api":1,"base_url":"http://example.com","features":["item_moves","group_frames"],"hub_version":"1.2.3",` +
		`"limits":{"entries_page":500,"entry_body_bytes":4096,"request_bytes":65536,"snapshot_bytes":1048576}}`
	if b, _ := json.Marshal(got); string(b) != want {
		t.Fatalf("/api/v1/info: %s", b)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("no Cache-Control")
	}
}

// TestMetrics: requests are counted by the route that served them, never by their path, so
// ids in paths do not make a label each; a scrape is not logged at info level.
func TestMetrics(t *testing.T) {
	h, logs := newServer(t, fakeDB{})
	for _, p := range []string{"/healthz", "/healthz", "/api/v1/nope-1", "/api/v1/nope-2"} {
		get(h, p)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/healthz", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /healthz: %d", rec.Code)
	}

	rec = get(h, "/metrics")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("/metrics: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, want := range []string{
		`flagman_hub_build_info{version="1.2.3"} 1`,
		`flagman_hub_http_requests_total{route="GET /healthz",code="200"} 2`,
		`flagman_hub_http_requests_total{route="GET /",code="404"} 2`,
		`flagman_hub_http_requests_total{route="none",code="405"} 1`,
		`flagman_hub_http_request_duration_seconds_count{route="GET /healthz"} 2`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "nope") {
		t.Errorf("a path reached the metrics:\n%s", body)
	}
	if strings.Contains(logs.String(), `"path":"/metrics"`) {
		t.Errorf("a scrape was logged at info level:\n%s", logs.String())
	}
}

// TestGraphPage: /g/{id} is the same page for every graph, for people who are signed in;
// others go to the sign-in and come back.
func TestGraphPage(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	// httptest requests come from 192.0.2.1: the "proxy" that signs people in
	authn, err := auth.New(context.Background(), st.DB, auth.Config{Log: log, BaseURL: "http://hub.test",
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}})
	if err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{"graph.html": {Data: []byte("<!DOCTYPE html><title>graph page</title>")}}
	h := New(Options{Log: log, DB: fakeDB{}, Web: web, Auth: authn})
	signedIn := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("X-Forwarded-User", "ivan")
		h.ServeHTTP(rec, r)
		return rec
	}

	rec := signedIn("/g/k7q2m9x4p1ab")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "graph page") {
		t.Fatalf("signed in: %d %q", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type %q", ct)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Errorf("headers %v", rec.Header())
	}

	rec = get(h, "/g/k7q2m9x4p1ab")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/signin?next=%2Fg%2Fk7q2m9x4p1ab" {
		t.Fatalf("anonymous: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	if rec := signedIn("/graph.html"); rec.Code != http.StatusNotFound {
		t.Errorf("/graph.html is served outside /g/{id}: %d", rec.Code)
	}
	for _, path := range []string{"/g/K7Q2", "/g/a-b", "/g/" + strings.Repeat("a", 65), "/g/abc/x"} {
		if rec := signedIn(path); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "graph page") {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Body)
		}
	}
}
