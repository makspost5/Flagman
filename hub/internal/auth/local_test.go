package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/store"
)

const localBase = "http://127.0.0.1:8780"

type localHub struct {
	*hub
	keyFile string
	stopped chan struct{}
	opened  []string // links the hub opened in the default browser
	openErr error
}

// newLocalHub starts the sign-in in the local mode on the database st (a new one when nil),
// with the owner key in dir.
func newLocalHub(t *testing.T, st *store.Store, dir string) *localHub {
	t.Helper()
	if st == nil {
		var err error
		if st, err = store.Open(context.Background(), t.TempDir()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
	}
	lh := &localHub{keyFile: filepath.Join(dir, "local-owner.key"), stopped: make(chan struct{}, 4)}
	lh.hub = newHubOn(t, st, nil, func(c *Config) {
		c.BaseURL = localBase
		c.Local = &LocalConfig{KeyFile: lh.keyFile, Owner: "ivan", Shutdown: func() { lh.stopped <- struct{}{} },
			Open: func(link string) error { lh.opened = append(lh.opened, link); return lh.openErr }}
	})
	return lh
}

func (lh *localHub) key() string {
	lh.t.Helper()
	b, err := os.ReadFile(lh.keyFile)
	if err != nil {
		lh.t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func withKey(key string) reqOpt { return withHeader("Authorization", "Local "+key) }

func withHost(host string) reqOpt { return func(r *http.Request) { r.Host = host } }

func (lh *localHub) token() tokenAnswer {
	lh.t.Helper()
	rec := lh.do("POST", localBase+"/api/v1/local/token", "", withKey(lh.key()))
	if rec.Code != http.StatusOK {
		lh.t.Fatalf("local token: %d %s", rec.Code, rec.Body)
	}
	var a tokenAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		lh.t.Fatal(err)
	}
	return a
}

func (lh *localHub) link() string {
	lh.t.Helper()
	rec := lh.do("POST", localBase+"/api/v1/local/signin-link", "", withKey(lh.key()))
	if rec.Code != http.StatusOK {
		lh.t.Fatalf("signin-link: %d %s", rec.Code, rec.Body)
	}
	var a struct {
		URL       string `json:"url"`
		ExpiresIn int    `json:"expires_in"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		lh.t.Fatal(err)
	}
	if a.ExpiresIn != 120 || !strings.HasPrefix(a.URL, localBase+"/auth/local?code=") {
		lh.t.Fatalf("signin-link answer %+v", a)
	}
	return a.URL
}

func TestLocalKeyFile(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lh := newLocalHub(t, st, dir)
	key := lh.key()
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`).MatchString(key) {
		t.Fatalf("key %q is not 32 bytes of base64url", key)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(lh.keyFile)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("key file mode %v, want 0600", fi.Mode().Perm())
		}
	}
	if again := newLocalHub(t, st, dir).key(); again != key {
		t.Fatal("a restart made a new key")
	}
}

func TestLocalKeyFileTooShort(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "local-owner.key"), []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, err = New(context.Background(), st.DB, Config{BaseURL: localBase,
		Local: &LocalConfig{KeyFile: filepath.Join(dir, "local-owner.key"), Owner: "ivan"}})
	if err == nil || !strings.Contains(err.Error(), "local-owner.key") {
		t.Fatalf("New with a short key file: %v", err)
	}
}

func TestLocalToken(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	a := lh.token()
	if a.TokenType != "Bearer" || a.User.Login != "ivan" || a.RefreshToken == "" {
		t.Fatalf("token answer %+v", a)
	}
	w := lh.whoami(withHost("127.0.0.1:8780"), withHeader("Authorization", "Bearer "+a.AccessToken))
	if w.Via != "token" || w.Login != "ivan" {
		t.Fatalf("whoami with the local token: %+v", w)
	}
	if rec := lh.do("POST", localBase+"/api/v1/local/token", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no key: %d", rec.Code)
	}
	for i := 0; i < 5; i++ {
		if rec := lh.do("POST", localBase+"/api/v1/local/token", "", withKey(strings.Repeat("x", 43))); rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong key %d: %d", i, rec.Code)
		}
	}
	if rec := lh.do("POST", localBase+"/api/v1/local/token", "", withKey(lh.key())); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after five wrong keys: %d, want 429", rec.Code)
	}
}

func TestLocalLink(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	link := lh.link()
	rec := lh.do("GET", link, "")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("open link: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	c := cookie(rec, "flagman_session_8780")
	if c == nil {
		t.Fatal("no session cookie")
	}
	w := lh.whoami(withHost("127.0.0.1:8780"), withCookies(c))
	if w.Via != "session" || w.Role != Admin || w.Login != "ivan" {
		t.Fatalf("whoami with the link's session: %+v", w)
	}
	if rec := lh.do("GET", link, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("second use: %d", rec.Code)
	}
	old := lh.link()
	lh.clock.add(LocalLinkTTL + time.Second)
	if rec := lh.do("GET", old, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expired link: %d", rec.Code)
	}
	if rec := lh.do("GET", localBase+"/auth/local?code=nope", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("unknown code: %d", rec.Code)
	}
}

func TestLocalHost(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	for _, host := range []string{"localhost:8780", "evil.example:8780", "127.0.0.1:9999", "127.0.0.1"} {
		for _, path := range []string{"/api/v1/local/token", "/auth/local?code=x", "/whoami", "/readyz", "/healthz"} {
			method := "GET"
			if strings.HasPrefix(path, "/api/") {
				method = "POST"
			}
			rec := lh.do(method, localBase+path, "", withHost(host), withKey(lh.key()))
			if rec.Code != http.StatusMisdirectedRequest {
				t.Errorf("Host %s %s: %d, want 421", host, path, rec.Code)
			}
		}
	}
	if rec := lh.do("POST", localBase+"/api/v1/local/token", "", withKey(lh.key())); rec.Code != http.StatusOK {
		t.Fatalf("own Host: %d", rec.Code)
	}
}

func TestLocalShutdown(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	if rec := lh.do("POST", localBase+"/api/v1/local/shutdown", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no key: %d", rec.Code)
	}
	select {
	case <-lh.stopped:
		t.Fatal("stopped without the key")
	case <-time.After(50 * time.Millisecond):
	}
	if rec := lh.do("POST", localBase+"/api/v1/local/shutdown", "", withKey(lh.key())); rec.Code != http.StatusAccepted {
		t.Fatalf("with the key: %d", rec.Code)
	}
	select {
	case <-lh.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown was not called")
	}
}

func TestLocalOff(t *testing.T) {
	h := newHub(t, nil, nil)
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/v1/local/token"}, {"POST", "/api/v1/local/signin-link"},
		{"POST", "/api/v1/local/shutdown"}, {"GET", "/auth/local?code=x"}, {"POST", "/auth/local"},
	} {
		if rec := h.do(c.method, base+c.path, "", withKey(strings.Repeat("x", 43))); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s without the local mode: %d", c.method, c.path, rec.Code)
		}
	}
	if rec := h.do("GET", "/whoami", "", withHost("anything.example")); rec.Code != http.StatusOK {
		t.Fatalf("Host checked without the local mode: %d", rec.Code)
	}
}

func TestLocalRestart(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lh := newLocalHub(t, st, dir)
	a := lh.token()
	c := cookie(lh.do("GET", lh.link(), ""), "flagman_session_8780")

	again := newLocalHub(t, st, dir)
	w := again.whoami(withHost("127.0.0.1:8780"), withHeader("Authorization", "Bearer "+a.AccessToken))
	if w.Via != "token" {
		t.Fatalf("token after a restart: %+v", w)
	}
	w = again.whoami(withHost("127.0.0.1:8780"), withCookies(c))
	if w.Via != "session" || w.Role != Admin {
		t.Fatalf("session after a restart: %+v", w)
	}
}

func TestLocalNewKey(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lh := newLocalHub(t, st, dir)
	a := lh.token()
	oldKey := lh.key()
	if err := os.Remove(lh.keyFile); err != nil {
		t.Fatal(err)
	}
	again := newLocalHub(t, st, dir)
	if again.key() == oldKey {
		t.Fatal("the key did not change")
	}
	if w := again.whoami(withHost("127.0.0.1:8780"), withHeader("Authorization", "Bearer "+a.AccessToken)); w.Kind != Anonymous {
		t.Fatalf("old token after a new key: %+v", w)
	}
}

func TestLocalSignInPage(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	rec := lh.do("GET", localBase+"/signin", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "fm hub open") ||
		strings.Contains(rec.Body.String(), "/auth/emergency") || strings.Contains(rec.Body.String(), "not set up") {
		t.Fatalf("sign-in page: %d %s", rec.Code, rec.Body)
	}
}
