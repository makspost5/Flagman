package graphs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/auth"
	"github.com/makspost5/Flagman/hub/internal/store"
)

const (
	base  = "https://hub.example"
	proxy = "192.0.2.1:4000" // the trusted sign-in proxy: requests from it are web requests
)

var fixtures = filepath.Join("..", "..", "..", "docs", "hub", "fixtures")

func readFixture(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

type hub struct {
	t      *testing.T
	st     *store.Store
	h      http.Handler
	svc    *Service
	mu     sync.Mutex           // guards tokens and clock: streams use them from their own goroutines
	tokens map[string]auth.User // bearer token -> person
	broken map[string]string    // bearer token -> how checking it goes wrong: "fails" or "hangs"
	clock  time.Time
	logs   *bytes.Buffer // what the hub wrote to stdout
}

// newHub runs the graph endpoints behind the real sign-in: people come through the trusted
// proxy (web) or with a bearer token this test hands out (fm).
func newHub(t *testing.T) *hub {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &hub{t: t, st: st, tokens: map[string]auth.User{}, broken: map[string]string{}, clock: time.Now(), logs: &bytes.Buffer{}}
	now := func() time.Time {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.clock
	}
	log := slog.New(slog.NewJSONHandler(h.logs, nil))
	authn, err := auth.New(context.Background(), st.DB, auth.Config{
		BaseURL: base, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")},
		Admins: []string{"alice"}, Now: now, Log: log, EmergencyPassword: emergencyPassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	authn.Bearer = func(ctx context.Context, tok string) (auth.User, bool, error) {
		h.mu.Lock()
		u, ok := h.tokens[tok]
		broken := h.broken[tok]
		h.mu.Unlock()
		switch broken {
		case "fails":
			return auth.User{}, false, errors.New("database is locked")
		case "hangs":
			<-ctx.Done()
			return auth.User{}, false, ctx.Err()
		}
		return u, ok, nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/emergency", authn.Emergency) // a web session with a cookie
	mux.HandleFunc("POST /auth/signout", authn.SignOut)
	// The same routes as internal/server/routes.go; the server's tests check that they are there.
	svc := New(st.DB, Config{BaseURL: base, Now: now, Log: log, Identify: authn.Identify})
	h.svc = svc
	t.Cleanup(svc.Stop)
	mux.HandleFunc("GET /api/v1/graphs", svc.List)
	mux.HandleFunc("POST /api/v1/graphs", svc.Create)
	mux.HandleFunc("GET /api/v1/graphs/{id}", svc.Get)
	mux.HandleFunc("DELETE /api/v1/graphs/{id}", svc.Delete)
	mux.HandleFunc("GET /api/v1/graphs/{id}/snapshot", svc.GetSnapshot)
	mux.HandleFunc("PUT /api/v1/graphs/{id}/snapshot", svc.PutSnapshot)
	mux.HandleFunc("PUT /api/v1/graphs/{id}/archive", svc.SetArchive)
	mux.HandleFunc("POST /api/v1/graphs/{id}/owner", svc.SetOwner)
	mux.HandleFunc("GET /api/v1/graphs/{id}/export", svc.Export)
	mux.HandleFunc("GET /api/v1/graphs/{id}/entries", svc.Entries)
	mux.HandleFunc("POST /api/v1/graphs/{id}/entries", svc.AddEntry)
	mux.HandleFunc("POST /api/v1/graphs/{id}/entries/{seq}/hide", svc.Hide)
	mux.HandleFunc("GET /api/v1/graphs/{id}/stream", svc.Stream)
	mux.HandleFunc("GET /api/v1/graphs/{id}/subgraphs", svc.Subgraphs)
	mux.HandleFunc("GET /api/v1/graphs/{id}/parents", svc.Parents)
	mux.HandleFunc("GET /api/v1/graphs/{id}/items/{item}/history", svc.ItemHistory)
	h.h = authn.Middleware(mux)
	return h
}

// person signs someone in through the proxy once, so they exist, and gives them a token.
func (h *hub) person(login string) string {
	h.t.Helper()
	rec := h.call("GET", "/api/v1/graphs/none", "", web(login))
	if rec.Code != http.StatusNotFound {
		h.t.Fatalf("sign in %s: %d", login, rec.Code)
	}
	var id string
	if err := h.st.DB.QueryRow("SELECT id FROM users WHERE login = ?", login).Scan(&id); err != nil {
		h.t.Fatal(err)
	}
	role := auth.Member
	if login == "alice" {
		role = auth.Admin
	}
	tok := "tok-" + login
	h.mu.Lock()
	h.tokens[tok] = auth.User{ID: id, Login: login, Role: role}
	h.mu.Unlock()
	return tok
}

type opt func(*http.Request)

func web(login string) opt {
	return func(r *http.Request) {
		r.RemoteAddr = proxy
		r.Header.Set("X-Forwarded-User", login)
		r.Header.Set("X-Forwarded-Preferred-Username", login)
		r.Header.Set("Origin", base)
	}
}

func bearer(tok string) opt {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

func header(k, v string) opt { return func(r *http.Request) { r.Header.Set(k, v) } }

func (h *hub) call(method, path, body string, opts ...opt) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.RemoteAddr = "198.51.100.5:1"
	for _, o := range opts {
		o(r)
	}
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, r)
	return rec
}

func mustJSON(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
	}
}

type apiError struct {
	Error struct {
		Code    string         `json:"code"`
		Field   *string        `json:"field"`
		Details map[string]any `json:"details"`
	} `json:"error"`
}

func errOf(t *testing.T, rec *httptest.ResponseRecorder) apiError {
	t.Helper()
	var e apiError
	mustJSON(t, rec, &e)
	return e
}

func body(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

const emergencyPassword = "emergency-password-for-tests"

// session signs the emergency admin in and returns the session cookie the hub set.
func (h *hub) session() *http.Cookie {
	h.t.Helper()
	r := httptest.NewRequest("POST", "/auth/emergency", strings.NewReader("password="+emergencyPassword))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", base)
	r.RemoteAddr = "198.51.100.5:1"
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, r)
	for _, c := range rec.Result().Cookies() {
		if strings.HasSuffix(c.Name, "flagman_session") && c.Value != "" {
			return c
		}
	}
	h.t.Fatalf("emergency sign-in: %d %s", rec.Code, rec.Body)
	return nil
}

// signOut ends the web session of cookie c.
func (h *hub) signOut(c *http.Cookie) {
	h.t.Helper()
	rec := h.call("POST", "/auth/signout", "", withCookie(c), func(r *http.Request) { r.Header.Set("Origin", base) })
	if rec.Code != http.StatusSeeOther {
		h.t.Fatalf("sign out: %d %s", rec.Code, rec.Body)
	}
}

func withCookie(c *http.Cookie) opt {
	return func(r *http.Request) { r.AddCookie(c) }
}

const minimal = `{"version":1,"lang":"en","stages":["plan","done"]}`

func (h *hub) publish(tok, snapshot string) metadata {
	h.t.Helper()
	rec := h.call("POST", "/api/v1/graphs", `{"snapshot":`+snapshot+`}`, bearer(tok))
	if rec.Code != http.StatusCreated {
		h.t.Fatalf("publish: %d %s", rec.Code, rec.Body)
	}
	var m metadata
	mustJSON(h.t, rec, &m)
	return m
}

// setRev makes the graph's current snapshot have revision rev.
func (h *hub) setRev(id string, rev int64) {
	h.t.Helper()
	for _, q := range []string{"UPDATE snapshots SET rev = ? WHERE graph_id = ?", "UPDATE graphs SET rev = ? WHERE id = ?"} {
		if _, err := h.st.DB.Exec(q, rev, id); err != nil {
			h.t.Fatal(err)
		}
	}
}

// ---- tests ----

func TestAllowListIsTheProtocols(t *testing.T) {
	want, err := os.ReadFile(filepath.Join(fixtures, "snapshot-fields.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, fieldsJSON) {
		t.Fatal("hub/internal/graphs/snapshot-fields.json differs from docs/hub/fixtures/snapshot-fields.json; copy it")
	}
}

type fixtureCase struct {
	Name     string          `json:"name"`
	Endpoint string          `json:"endpoint"`
	Request  json.RawMessage `json:"request"`
	Status   int             `json:"status"`
	Error    struct {
		Code    string         `json:"code"`
		Field   *string        `json:"field"`
		Details map[string]any `json:"details"`
	} `json:"error"`
}

func (h *hub) send(c fixtureCase, tok string) *httptest.ResponseRecorder {
	h.t.Helper()
	if c.Endpoint == "POST graphs" {
		return h.call("POST", "/api/v1/graphs", string(c.Request), bearer(tok))
	}
	g := h.publish(tok, minimal)
	var req struct {
		BaseRev json.RawMessage `json:"base_rev"`
	}
	_ = json.Unmarshal(c.Request, &req)
	var rev int64
	if json.Unmarshal(req.BaseRev, &rev) == nil && rev > 0 {
		h.setRev(g.ID, rev)
	}
	return h.call("PUT", "/api/v1/graphs/"+g.ID+"/snapshot", string(c.Request), bearer(tok))
}

func TestValidFixtures(t *testing.T) {
	var cases []fixtureCase
	readFixture(t, "snapshot/valid.json", &cases)
	h := newHub(t)
	tok := h.person("ivan")
	for _, c := range cases {
		rec := h.send(c, tok)
		want := http.StatusOK
		if c.Endpoint == "POST graphs" {
			want = http.StatusCreated
		}
		if rec.Code != want {
			t.Errorf("%s: %d %s", c.Name, rec.Code, rec.Body)
		}
	}
	// prepared snapshots are accepted too
	for _, name := range []string{"snapshot/prepare-full.json", "snapshot/prepare-minimal.json"} {
		var f struct {
			Sent json.RawMessage `json:"sent"`
		}
		readFixture(t, name, &f)
		h.publish(tok, string(f.Sent))
	}
}

func TestInvalidFixtures(t *testing.T) {
	var cases []fixtureCase
	readFixture(t, "snapshot/invalid.json", &cases)
	h := newHub(t)
	tok := h.person("ivan")
	for _, c := range cases {
		rec := h.send(c, tok)
		if rec.Code != c.Status {
			t.Errorf("%s: status %d, want %d: %s", c.Name, rec.Code, c.Status, rec.Body)
			continue
		}
		e := errOf(t, rec)
		if e.Error.Code != c.Error.Code || fmt.Sprint(deref(e.Error.Field)) != fmt.Sprint(deref(c.Error.Field)) {
			t.Errorf("%s: %s %v, want %s %v", c.Name, e.Error.Code, deref(e.Error.Field), c.Error.Code, deref(c.Error.Field))
		}
		if c.Error.Details != nil && fmt.Sprint(e.Error.Details) != fmt.Sprint(c.Error.Details) {
			t.Errorf("%s: details %v, want %v", c.Name, e.Error.Details, c.Error.Details)
		}
	}
	if n := len(cases); n < 60 {
		t.Fatalf("only %d invalid cases", n)
	}
}

func deref(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func TestPublishAndRead(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	snap := `{"version":1,"lang":"en","task":{"title":"T","due":null},"stages":["plan","done"],` +
		`"items":[{"id":"A1","stage":0,"status":"wait-me","wait":"Which?"}]}`
	rec := h.call("POST", "/api/v1/graphs", `{"snapshot":`+snap+`}`, bearer(ivan))
	var m metadata
	mustJSON(t, rec, &m)
	if rec.Code != 201 || rec.Header().Get("Location") != "/api/v1/graphs/"+m.ID || len(m.ID) != 12 ||
		m.URL != base+"/g/"+m.ID || m.Owner.Login != "ivan" || m.Rev != 1 || m.LastSeq != 0 ||
		m.OwnerSyncedAt == nil || m.CreatedAt == "" || m.UpdatedAt != m.CreatedAt {
		t.Fatalf("publish: %d %s", rec.Code, rec.Body)
	}
	// metadata: every field present, null when not set
	var raw map[string]any
	mustJSON(t, h.call("GET", "/api/v1/graphs/"+m.ID, "", web("maria")), &raw)
	for _, k := range []string{"id", "url", "owner", "created_at", "rev", "updated_at", "owner_synced_at", "last_seq"} {
		if _, ok := raw[k]; !ok {
			t.Fatalf("metadata has no %s: %v", k, raw)
		}
	}
	owner := raw["owner"].(map[string]any)
	if _, ok := owner["name"]; !ok || owner["login"] != "ivan" || len(owner) != 3 {
		t.Fatalf("owner: %v", owner)
	}

	// the snapshot comes back re-encoded, nulls dropped, with ETag and wait_since
	rec = h.call("GET", "/api/v1/graphs/"+m.ID+"/snapshot", "", bearer(ivan))
	var s snapshotAnswer
	mustJSON(t, rec, &s)
	if rec.Code != 200 || rec.Header().Get("ETag") != `"1"` || s.Rev != 1 || s.WaitSince["A1"] != 0 ||
		len(s.WaitSince) != 1 || strings.Contains(string(s.Snapshot), "due") || !strings.Contains(string(s.Snapshot), `"wait":"Which?"`) {
		t.Fatalf("snapshot: %d %s", rec.Code, rec.Body)
	}
	if rec := h.call("GET", "/api/v1/graphs/"+m.ID+"/snapshot", "", bearer(ivan), header("If-None-Match", `"1"`)); rec.Code != 304 ||
		rec.Body.Len() != 0 || rec.Header().Get("ETag") != `"1"` {
		t.Fatalf("304: %d %s", rec.Code, rec.Body)
	}
	if rec := h.call("GET", "/api/v1/graphs/"+m.ID+"/snapshot", "", bearer(ivan), header("If-None-Match", `"0", W/"1"`)); rec.Code != 304 {
		t.Fatalf("weak 304: %d", rec.Code)
	}

	// who may do what
	if rec := h.call("GET", "/api/v1/graphs/"+m.ID, ""); rec.Code != 401 {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	for _, id := range []string{"nothere00000", "ABC", strings.Repeat("a", 65)} {
		if rec := h.call("GET", "/api/v1/graphs/"+id, "", bearer(ivan)); rec.Code != 404 || errOf(t, rec).Error.Code != "not_found" {
			t.Fatalf("missing %q: %d", id, rec.Code)
		}
	}
}

func TestPutAndConflict(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	maria := h.person("maria")
	g := h.publish(ivan, minimal)
	put := func(tok string, baseRev any, snap string) *httptest.ResponseRecorder {
		return h.call("PUT", "/api/v1/graphs/"+g.ID+"/snapshot", `{"base_rev":`+body(baseRev)+`,"snapshot":`+snap+`}`, bearer(tok))
	}
	two := `{"version":1,"lang":"en","stages":["plan","code","done"]}`
	three := `{"version":1,"lang":"ru","stages":["plan","code","done"]}`

	// only the owner, checked before the body
	if rec := put(maria, 1, two); rec.Code != 403 || errOf(t, rec).Error.Code != "forbidden" {
		t.Fatalf("not the owner: %d", rec.Code)
	}
	if rec := put(maria, "x", "[]"); rec.Code != 403 {
		t.Fatalf("not the owner, bad body: %d", rec.Code)
	}
	if rec := h.call("PUT", "/api/v1/graphs/"+g.ID+"/snapshot", `{"base_rev":1,"snapshot":`+two+`}`, web("ivan")); rec.Code != 200 {
		t.Fatalf("owner from the web: %d %s", rec.Code, rec.Body)
	}
	g2 := h.publish(ivan, minimal)
	g = g2

	var a putAnswer
	rec := put(ivan, 1, two)
	mustJSON(t, rec, &a)
	if rec.Code != 200 || a.Rev != 2 || !a.Changed || a.WaitSince == nil {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	// the same content again, also with the old base_rev: 200, nothing changes
	for _, b := range []int{2, 1, 0} {
		rec = put(ivan, b, two)
		mustJSON(t, rec, &a)
		if rec.Code != 200 || a.Rev != 2 || a.Changed {
			t.Fatalf("repeat with base_rev %d: %d %s", b, rec.Code, rec.Body)
		}
	}
	// same content with other key order and explicit nulls is equal by content
	rec = put(ivan, 1, `{"stages":["plan","code","done"],"lang":"en","task":null,"version":1}`)
	mustJSON(t, rec, &a)
	if rec.Code != 200 || a.Changed {
		t.Fatalf("equal by content: %d %s", rec.Code, rec.Body)
	}
	// new content on a stale base: 409 with the current rev
	rec = put(ivan, 1, three)
	e := errOf(t, rec)
	if rec.Code != 409 || e.Error.Code != "rev_conflict" || e.Error.Details["rev"] != float64(2) {
		t.Fatalf("stale base_rev: %d %s", rec.Code, rec.Body)
	}
	if rec = put(ivan, 7, three); rec.Code != 409 {
		t.Fatalf("future base_rev: %d", rec.Code)
	}
	rec = put(ivan, 2, three)
	mustJSON(t, rec, &a)
	if rec.Code != 200 || a.Rev != 3 || !a.Changed {
		t.Fatalf("put on the current rev: %d %s", rec.Code, rec.Body)
	}
	if rec := h.call("GET", "/api/v1/graphs/"+g.ID+"/snapshot", "", bearer(ivan), header("If-None-Match", `"2"`)); rec.Code != 200 ||
		rec.Header().Get("ETag") != `"3"` {
		t.Fatalf("after put: %d %q", rec.Code, rec.Header().Get("ETag"))
	}
	// a body over 1 MiB
	big := `{"version":1,"lang":"en","stages":["a","b"],"task":{"title":"` + strings.Repeat("x", SnapshotBody) + `"}}`
	if rec := put(ivan, 3, big); rec.Code != 413 || errOf(t, rec).Error.Code != "too_large" {
		t.Fatalf("too large: %d", rec.Code)
	}
}

func TestKeepsLastSnapshots(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	for rev := 1; rev <= KeepSnapshots+5; rev++ {
		snap := fmt.Sprintf(`{"version":1,"lang":"en","stages":["plan","done"],"task":{"rev":%d}}`, rev)
		if rec := h.call("PUT", "/api/v1/graphs/"+g.ID+"/snapshot", fmt.Sprintf(`{"base_rev":%d,"snapshot":%s}`, rev, snap), bearer(ivan)); rec.Code != 200 {
			t.Fatalf("put %d: %d %s", rev, rec.Code, rec.Body)
		}
	}
	var n, low int
	if err := h.st.DB.QueryRow("SELECT count(*), min(rev) FROM snapshots WHERE graph_id = ?", g.ID).Scan(&n, &low); err != nil {
		t.Fatal(err)
	}
	if n != KeepSnapshots || low != 7 {
		t.Fatalf("kept %d snapshots from rev %d", n, low)
	}
}

func TestIdempotency(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	maria := h.person("maria")
	req := `{"snapshot":` + minimal + `}`
	first := h.call("POST", "/api/v1/graphs", req, bearer(ivan), header("Idempotency-Key", "k-1"))
	again := h.call("POST", "/api/v1/graphs", req, bearer(ivan), header("Idempotency-Key", "k-1"))
	if first.Code != 201 || again.Code != 201 || first.Body.String() != again.Body.String() ||
		again.Header().Get("Location") != first.Header().Get("Location") {
		t.Fatalf("repeat: %d %d\n%s\n%s", first.Code, again.Code, first.Body, again.Body)
	}
	count := func() int {
		var n int
		_ = h.st.DB.QueryRow("SELECT count(*) FROM graphs").Scan(&n)
		return n
	}
	if count() != 1 {
		t.Fatalf("%d graphs", count())
	}
	// the same key with another body
	other := `{"snapshot":{"version":1,"lang":"ru","stages":["a","b"]}}`
	if rec := h.call("POST", "/api/v1/graphs", other, bearer(ivan), header("Idempotency-Key", "k-1")); rec.Code != 409 ||
		errOf(t, rec).Error.Code != "idempotency_key_reused" {
		t.Fatalf("reused: %d %s", rec.Code, rec.Body)
	}
	// keys belong to the person; a failed request is not remembered
	if rec := h.call("POST", "/api/v1/graphs", req, bearer(maria), header("Idempotency-Key", "k-1")); rec.Code != 201 || count() != 2 {
		t.Fatalf("another person's key: %d", rec.Code)
	}
	if rec := h.call("POST", "/api/v1/graphs", `{"snapshot":{"version":2}}`, bearer(ivan), header("Idempotency-Key", "k-2")); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
	if rec := h.call("POST", "/api/v1/graphs", req, bearer(ivan), header("Idempotency-Key", "k-2")); rec.Code != 201 || count() != 3 {
		t.Fatalf("after a failure: %d", rec.Code)
	}
	for _, bad := range []string{"", "has space", strings.Repeat("k", 65), "k.1"} {
		if rec := h.call("POST", "/api/v1/graphs", req, bearer(ivan), header("Idempotency-Key", bad)); rec.Code != 400 {
			t.Fatalf("key %q: %d", bad, rec.Code)
		}
	}
	// forgotten after 7 days
	h.clock = h.clock.Add(idempotencyTTL + time.Minute)
	if rec := h.call("POST", "/api/v1/graphs", req, bearer(ivan), header("Idempotency-Key", "k-1")); rec.Code != 201 ||
		rec.Body.String() == first.Body.String() {
		t.Fatalf("after 7 days: %d", rec.Code)
	}
}

func TestOwnerSyncedAt(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	maria := h.person("maria")
	rec := h.call("POST", "/api/v1/graphs", `{"snapshot":`+minimal+`}`, web("ivan"))
	var m metadata
	mustJSON(t, rec, &m)
	if m.OwnerSyncedAt != nil {
		t.Fatal("published from the web, owner_synced_at set")
	}
	get := func(o opt) metadata {
		var m2 metadata
		mustJSON(t, h.call("GET", "/api/v1/graphs/"+m.ID, "", o), &m2)
		return m2
	}
	if get(bearer(maria)).OwnerSyncedAt != nil || get(web("ivan")).OwnerSyncedAt != nil {
		t.Fatal("moved by someone else or by the web")
	}
	got := get(bearer(ivan)).OwnerSyncedAt
	if got == nil || *got != store.Stamp(h.clock) {
		t.Fatalf("owner's fm: %v", got)
	}
	h.clock = h.clock.Add(time.Second)
	if *get(bearer(ivan)).OwnerSyncedAt != *got {
		t.Fatal("moved more often than every 30 s")
	}
	h.clock = h.clock.Add(syncedStep)
	if *get(bearer(ivan)).OwnerSyncedAt == *got {
		t.Fatal("did not move after 30 s")
	}
}

func TestDelete(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	maria := h.person("maria")
	alice := h.person("alice") // admin
	g := h.publish(ivan, minimal)
	del := func(o opt) int { return h.call("DELETE", "/api/v1/graphs/"+g.ID, "", o).Code }
	if del(bearer(maria)) != 403 || del(web("maria")) != 403 {
		t.Fatal("a member deleted someone else's graph")
	}
	if del(bearer(alice)) != 403 {
		t.Fatal("an admin's token deleted someone else's graph")
	}
	if del(web("alice")) != 204 {
		t.Fatal("an admin on the web could not delete")
	}
	if rec := h.call("GET", "/api/v1/graphs/"+g.ID+"/snapshot", "", bearer(ivan)); rec.Code != 404 {
		t.Fatalf("after delete: %d", rec.Code)
	}
	var n int
	_ = h.st.DB.QueryRow("SELECT count(*) FROM snapshots WHERE graph_id = ?", g.ID).Scan(&n)
	if n != 0 {
		t.Fatal("snapshots left")
	}
	g = h.publish(ivan, minimal)
	if del(bearer(ivan)) != 204 || del(bearer(ivan)) != 404 {
		t.Fatal("owner delete")
	}
	// web changes need the hub's Origin
	g = h.publish(ivan, minimal)
	rec := h.call("DELETE", "/api/v1/graphs/"+g.ID, "", web("ivan"), header("Origin", "https://evil.example"))
	if rec.Code != 403 || errOf(t, rec).Error.Code != "bad_origin" {
		t.Fatalf("cross-site delete: %d", rec.Code)
	}
}

func TestWaitSinceFixture(t *testing.T) {
	var f struct {
		Base  map[string]any `json:"base"`
		Steps []struct {
			Note      string           `json:"note"`
			Put       []map[string]any `json:"put"`
			Seq       int64            `json:"seq"`
			Entry     map[string]any   `json:"entry"`
			WaitSince map[string]int64 `json:"wait_since"`
			Answered  []string         `json:"answered"`
		} `json:"steps"`
	}
	readFixture(t, "wait-since.json", &f)
	h := newHub(t)
	ivan := h.person("ivan")
	snap := func(items []map[string]any) string {
		s := map[string]any{}
		for k, v := range f.Base {
			s[k] = v
		}
		s["items"] = items
		return body(s)
	}
	g := h.publish(ivan, minimal)
	rev := int64(1)
	for _, st := range f.Steps {
		if st.Put == nil {
			h.writeEntry(g.ID, st.Entry, st.Seq, ivan)
			h.checkAnswered(g.ID, st.Note, st.Answered, ivan)
			continue
		}
		rec := h.call("PUT", "/api/v1/graphs/"+g.ID+"/snapshot", fmt.Sprintf(`{"base_rev":%d,"snapshot":%s}`, rev, snap(st.Put)), bearer(ivan))
		var a putAnswer
		mustJSON(t, rec, &a)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", st.Note, rec.Code, rec.Body)
		}
		rev = a.Rev
		if fmt.Sprint(a.WaitSince) != fmt.Sprint(st.WaitSince) {
			t.Errorf("%s: wait_since %v, want %v", st.Note, a.WaitSince, st.WaitSince)
		}
		var s snapshotAnswer
		mustJSON(t, h.call("GET", "/api/v1/graphs/"+g.ID+"/snapshot", "", bearer(ivan)), &s)
		if fmt.Sprint(s.WaitSince) != fmt.Sprint(st.WaitSince) {
			t.Errorf("%s: GET wait_since %v, want %v", st.Note, s.WaitSince, st.WaitSince)
		}
		h.checkAnswered(g.ID, st.Note, st.Answered, ivan)
	}
}

func TestURLForm(t *testing.T) {
	for u, want := range map[string]bool{
		"https://git.example.com/pr/1": true,
		"HTTP://a":                     true,
		"https://[::1]:8080/x?y#z":     true,
		"https://[::ffff:1.2.3.4]/":    true,
		"https://h/%41%zz":             false,
		"https://[1.2.3.4]/":           false,
		"https://[fe80::1%25eth0]/":    false,
		"https://user:pw@host/":        false,
		"ftp://host/":                  false,
		"https://":                     false,
		"https://-host/":               false,
		"https://host:/":               false,
		"https://host/a b":             false,
		"https://host/caf\u00e9":       true,
		"https://host/\u202ex":         false,
		"https://ho\u017ft/":           false,
		"https://host:123456/":         false,
		"http\u017f://host/":           false,
		"HTTPS://host/":                true,
		"https://[::1/":                false,
		"https://host/x\n":             false,
		"https://[::01.2.3.4]/":        false,
	} {
		if got := isURL(u); got != want {
			t.Errorf("%q: %v", u, got)
		}
	}
}

func TestCanonical(t *testing.T) {
	a, _ := decode([]byte(`{"b":[1,{"y":null,"x":"<&>\u00e9"}],"a":-0,"c":null}`))
	if got := string(canonical(a)); got != `{"a":0,"b":[1,{"x":"<&>`+"\u00e9"+`"}]}` {
		t.Fatalf("canonical: %s", got)
	}
}
