package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/makspost5/Flagman/hub/internal/auth"
	"github.com/makspost5/Flagman/hub/internal/graphs"
	"github.com/makspost5/Flagman/hub/internal/store"
)

// TestOutsiderReadsNothing is the goal of the allowlist: someone the identity provider signs
// in but the list keeps out gets no graph data from any graph route of routes.go. They try
// through the sign-in proxy, with an fm token and a web session they got before the list was
// on, and with nothing at all.
func TestOutsiderReadsNothing(t *testing.T) {
	const hubURL = "https://hub.example"
	const secret = "SECRET-GRAPH-DATA"
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	web := fstest.MapFS{
		graphPage:    {Data: []byte("<!DOCTYPE html><title>graph</title>")},
		"index.html": {Data: []byte("<!DOCTYPE html><title>hub</title>")},
		"hub.css":    {Data: []byte("body{}")},
	}
	start := func(allowed []string) http.Handler {
		t.Helper()
		log := slog.New(slog.DiscardHandler)
		authn, err := auth.New(context.Background(), st.DB, auth.Config{
			BaseURL: hubURL, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")},
			AllowedEmails: allowed, Log: log,
		})
		if err != nil {
			t.Fatal(err)
		}
		g := graphs.New(st.DB, graphs.Config{BaseURL: hubURL, Log: log, Identify: authn.Identify})
		t.Cleanup(g.Stop)
		return New(Options{Log: log, DB: st, Web: web, Version: "test", Auth: authn, BaseURL: hubURL, Graphs: g})
	}
	type opt func(*http.Request)
	do := func(h http.Handler, method, target, body string, opts ...opt) *httptest.ResponseRecorder {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second) // a stream that opens ends
		defer cancel()
		r := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
		r.RemoteAddr = "198.51.100.7:1000"
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		for _, o := range opts {
			o(r)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	proxy := func(user, email string) opt {
		return func(r *http.Request) {
			r.RemoteAddr = "192.0.2.1:4000"
			r.Header.Set("X-Forwarded-User", user)
			r.Header.Set("X-Forwarded-Preferred-Username", user)
			r.Header.Set("X-Forwarded-Email", email)
			r.Header.Set("Origin", hubURL)
		}
	}
	bearer := func(tok string) opt {
		return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
	}
	// signInFm runs fm's device flow for a person of the proxy and returns the access token.
	signInFm := func(h http.Handler, person opt) string {
		t.Helper()
		var code struct {
			DeviceCode string `json:"device_code"`
			UserCode   string `json:"user_code"`
		}
		rec := do(h, "POST", "/api/v1/device/code", "{}")
		if err := json.Unmarshal(rec.Body.Bytes(), &code); err != nil || code.UserCode == "" {
			t.Fatalf("device code: %d %s", rec.Code, rec.Body)
		}
		for _, action := range []string{"check", "approve"} {
			r := httptest.NewRequest("POST", "/device", strings.NewReader(url.Values{"action": {action}, "code": {code.UserCode}}.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			person(r)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			if rec.Code != http.StatusOK {
				t.Fatalf("/device %s: %d %s", action, rec.Code, rec.Body)
			}
		}
		rec = do(h, "POST", "/api/v1/token", `{"grant_type":"urn:ietf:params:oauth:grant-type:device_code","device_code":"`+code.DeviceCode+`"}`)
		var tok struct {
			AccessToken string `json:"access_token"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &tok); err != nil || tok.AccessToken == "" {
			t.Fatalf("token: %d %s", rec.Code, rec.Body)
		}
		return tok.AccessToken
	}

	// Before the list: alice publishes a graph; mallory signs fm in and has a web session.
	open := start(nil)
	alice, mallory := proxy("alice", "alice@example.com"), proxy("mallory", "mallory@example.org")
	aliceFm := signInFm(open, alice)
	malloryFm := signInFm(open, mallory)
	snapshot := `{"version":1,"lang":"en","stages":["plan","done"],"items":[{"id":"A1","title":"` + secret +
		`","stage":0,"status":"doing"}]}`
	rec := do(open, "POST", "/api/v1/graphs", `{"snapshot":`+snapshot+`}`, bearer(aliceFm))
	var g struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &g); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", rec.Code, rec.Body)
	}
	if rec := do(open, "POST", "/api/v1/graphs/"+g.ID+"/entries", `{"kind":"decision","item":"A1","body":"`+secret+`"}`,
		bearer(aliceFm)); rec.Code != http.StatusCreated {
		t.Fatalf("entry: %d %s", rec.Code, rec.Body)
	}
	const sessionToken = "mallory-session-from-before-the-list"
	hash := sha256.Sum256([]byte(sessionToken))
	if _, err := st.DB.Exec(`INSERT INTO web_sessions (token_hash, user_id, created_at, expires_at)
		SELECT ?, id, ?, ? FROM users WHERE login = 'mallory'`, hash[:], store.Stamp(time.Now()),
		store.Stamp(time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}

	// The list goes on with a restart.
	h := start([]string{"alice@example.com"})
	// alice still reads the graph, so a leak would show
	for _, o := range []opt{alice, bearer(aliceFm)} {
		if rec := do(h, "GET", "/api/v1/graphs/"+g.ID+"/snapshot", "", o); rec.Code != http.StatusOK ||
			!strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("alice: %d %s", rec.Code, rec.Body)
		}
	}

	outsiders := map[string]opt{
		"proxy, not on the list": mallory,
		"fm token from before":   bearer(malloryFm),
		"web session from before": func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: "__Host-flagman_session", Value: sessionToken})
			r.Header.Set("Origin", hubURL)
		},
		"no credentials": func(r *http.Request) {},
		"proxy with a made-up session": func(r *http.Request) {
			mallory(r)
			r.AddCookie(&http.Cookie{Name: "__Host-flagman_session", Value: "x"})
		},
	}
	fill := strings.NewReplacer("{id}", g.ID, "{seq}", "1", "{item}", "A1")
	walked := 0
	for _, c := range routeTable {
		if !strings.Contains(c.pattern, "/graphs") && !strings.Contains(c.pattern, "/g/") && c.pattern != "GET /api/v1/me" {
			continue
		}
		method, path, _ := strings.Cut(c.pattern, " ")
		path = fill.Replace(path)
		body := ""
		switch method {
		case "POST", "PUT":
			body = `{"snapshot":` + snapshot + `,"kind":"comment","body":"x","base_rev":1}`
		}
		walked++
		for name, o := range outsiders {
			rec := do(h, method, path, body, o)
			if strings.Contains(rec.Body.String(), secret) {
				t.Errorf("%s, %s: graph data in the answer: %s", name, c.pattern, rec.Body)
			}
			switch {
			case strings.HasPrefix(path, "/g/"):
				// the graph's page is a static file; it sends people who are not signed in to the sign-in
				if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/signin?") {
					t.Errorf("%s, %s: %d %q", name, c.pattern, rec.Code, rec.Header().Get("Location"))
				}
			case rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden:
				t.Errorf("%s, %s: %d %s", name, c.pattern, rec.Code, rec.Body)
			}
		}
	}
	if walked < 13 {
		t.Fatalf("walked %d graph routes", walked)
	}
	// and the sign-in page tells the person behind the proxy why
	if rec := do(h, "GET", "/signin?next=/g/"+g.ID, "", mallory); rec.Code != http.StatusForbidden ||
		!strings.Contains(rec.Body.String(), "not allowed") {
		t.Fatalf("sign-in page: %d %s", rec.Code, rec.Body)
	}
	// nothing they sent changed the graph
	var entries, graphsLeft int
	st.DB.QueryRow("SELECT count(*) FROM entries WHERE graph_id = ?", g.ID).Scan(&entries)
	st.DB.QueryRow("SELECT count(*) FROM graphs").Scan(&graphsLeft)
	if entries != 1 || graphsLeft != 1 {
		t.Fatalf("after the walk: %d entries, %d graphs", entries, graphsLeft)
	}
}
