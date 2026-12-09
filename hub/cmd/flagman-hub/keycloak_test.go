package main

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/config"
)

// TestKeycloakSignIn signs two people in through a real Keycloak with the realm in
// testdata/keycloak and checks the role each gets. It runs when FLAGMAN_HUB_TEST_KEYCLOAK
// holds Keycloak's URL (CI starts one; see .github/workflows/hub.yml):
//
//	docker run --rm -p 127.0.0.1:8180:8080 -e KC_BOOTSTRAP_ADMIN_USERNAME=admin -e KC_BOOTSTRAP_ADMIN_PASSWORD=admin \
//	  -v "$PWD/testdata/keycloak:/opt/keycloak/data/import:ro" quay.io/keycloak/keycloak:26.4 start-dev --import-realm
//	FLAGMAN_HUB_TEST_KEYCLOAK=http://127.0.0.1:8180 go test -run Keycloak ./cmd/flagman-hub
func TestKeycloakSignIn(t *testing.T) {
	kc := strings.TrimRight(os.Getenv("FLAGMAN_HUB_TEST_KEYCLOAK"), "/")
	if kc == "" {
		t.Skip("FLAGMAN_HUB_TEST_KEYCLOAK is not set")
	}
	logs := startKeycloakHub(t, kc)

	for _, c := range []struct{ user, password, login, name, role string }{
		{"alice", "alice-test-pass", "alice", "Alice Admin", "admin"},
		{"bob", "bob-test-pass", "bob", "Bob Member", "member"},
	} {
		t.Run(c.user, func(t *testing.T) {
			_, body := keycloakBrowser(t, kc, c.user, c.password)
			var me struct {
				ID, Login, Role string
				Name            *string
			}
			if err := json.Unmarshal([]byte(body), &me); err != nil {
				t.Fatalf("/api/v1/me: %v: %s", err, body)
			}
			if me.Login != c.login || me.Role != c.role || me.Name == nil || *me.Name != c.name ||
				!strings.HasPrefix(me.ID, "u_") {
				t.Fatalf("/api/v1/me = %s, want login %s, name %s, role %s", body, c.login, c.name, c.role)
			}
		})
	}
	if !strings.Contains(logs.String(), `"event":"sign_in"`) {
		t.Fatalf("no sign-in in the audit log:\n%s", logs.String())
	}
}

// The realm allows only this redirect URL.
const hubURL = "http://127.0.0.1:18081"

// startKeycloakHub runs a hub signing people in through the test realm until the test ends.
func startKeycloakHub(t *testing.T, kc string) *syncBuffer {
	t.Helper()
	cfg := config.Config{
		Addr:     "127.0.0.1:18081",
		DataDir:  t.TempDir(),
		BaseURL:  hubURL,
		LogLevel: slog.LevelInfo,
		OIDC: config.OIDC{
			Issuer:       kc + "/realms/flagman-test",
			ClientID:     "flagman-hub",
			ClientSecret: "flagman-test+secret:50%/x",
			Scopes:       []string{"openid", "profile", "email"},
			GroupsClaim:  "groups",
		},
		AdminGroups: []string{"flagman-admins"},
	}
	logs := &syncBuffer{}
	log := slog.New(slog.NewJSONHandler(logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	listening := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, log, func(a string) { listening <- a }) }()
	select {
	case <-listening:
	case err := <-done:
		cancel()
		t.Fatalf("hub did not start: %v", err)
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("hub did not start")
	}
	t.Cleanup(func() {
		cancel()
		<-done
		if t.Failed() {
			t.Log(logs.String())
		}
	})
	return logs
}

// keycloakBrowser signs a person in on the hub's web through Keycloak's login page, like a
// browser, and returns the browser and the body of /api/v1/me it lands on.
func keycloakBrowser(t *testing.T, kc, user, password string) (*http.Client, string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 30 * time.Second}

	// The hub sends the browser to Keycloak's login page.
	resp, err := client.Get(hubURL + "/auth/oidc?next=/api/v1/me")
	if err != nil {
		t.Fatal(err)
	}
	page := readAll(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Request.URL.String(), kc+"/") {
		t.Fatalf("expected Keycloak's login page, got %d at %s:\n%s", resp.StatusCode, resp.Request.URL, page)
	}
	action := loginFormAction(t, page)

	// Sign in there; Keycloak sends the browser back to the hub, which sends it on to next.
	resp, err = client.PostForm(action, url.Values{
		"username": {user}, "password": {password}, "credentialId": {""},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := readAll(t, resp)
	if resp.StatusCode != http.StatusOK || resp.Request.URL.String() != hubURL+"/api/v1/me" {
		t.Fatalf("after Keycloak: %d at %s:\n%s", resp.StatusCode, resp.Request.URL, body)
	}
	return client, body
}

// TestKeycloakDeviceFlow signs fm in with the device flow, the person confirming in a browser
// signed in through Keycloak, then revokes the sign-in on the web: fm loses access.
func TestKeycloakDeviceFlow(t *testing.T) {
	kc := strings.TrimRight(os.Getenv("FLAGMAN_HUB_TEST_KEYCLOAK"), "/")
	if kc == "" {
		t.Skip("FLAGMAN_HUB_TEST_KEYCLOAK is not set")
	}
	logs := startKeycloakHub(t, kc)
	browser, _ := keycloakBrowser(t, kc, "bob", "bob-test-pass")
	fm := &http.Client{Timeout: 30 * time.Second}
	call := func(method, path, token string, body any) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, hubURL+path, rd)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := fm.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		_ = json.Unmarshal([]byte(readAll(t, resp)), &out)
		return resp.StatusCode, out
	}
	page := func(path string, form url.Values) string {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, hubURL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", hubURL)
		resp, err := browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body := readAll(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST %s: %d\n%s", path, resp.StatusCode, body)
		}
		return body
	}

	status, start := call("POST", "/api/v1/device/code", "", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("device/code: %d %v", status, start)
	}
	code, _ := start["user_code"].(string)
	if body := page("/device", url.Values{"action": {"check"}, "code": {code}}); !strings.Contains(body, "@bob") {
		t.Fatalf("check:\n%s", body)
	}
	page("/device", url.Values{"action": {"approve"}, "code": {code}})
	status, tok := call("POST", "/api/v1/token", "", map[string]any{
		"grant_type": "urn:ietf:params:oauth:grant-type:device_code", "device_code": start["device_code"]})
	access, _ := tok["access_token"].(string)
	refresh, _ := tok["refresh_token"].(string)
	if status != http.StatusOK || access == "" || refresh == "" {
		t.Fatalf("token: %d %v", status, tok)
	}
	if status, me := call("GET", "/api/v1/me", access, nil); status != http.StatusOK || me["login"] != "bob" {
		t.Fatalf("/api/v1/me with the token: %d %v", status, me)
	}

	// the person revokes it on the web: fm can neither use nor refresh it
	resp, err := browser.Get(hubURL + "/tokens")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`name="id" value="(t_[a-z0-9]+)"`).FindStringSubmatch(readAll(t, resp))
	if m == nil {
		t.Fatal("the sign-in is not on /tokens")
	}
	page("/tokens/revoke", url.Values{"id": {m[1]}})
	if status, _ := call("GET", "/api/v1/me", access, nil); status != http.StatusUnauthorized {
		t.Fatalf("/api/v1/me after revoke: %d", status)
	}
	if status, e := call("POST", "/api/v1/token", "", map[string]any{"grant_type": "refresh_token", "refresh_token": refresh}); status != http.StatusBadRequest ||
		e["error"].(map[string]any)["code"] != "invalid_grant" {
		t.Fatalf("refresh after revoke: %d %v", status, e)
	}
	for _, ev := range []string{"device_approved", "token_issued", "token_revoked"} {
		if !strings.Contains(logs.String(), `"event":"`+ev+`"`) {
			t.Fatalf("no %s in the audit log", ev)
		}
	}
	if strings.Contains(logs.String(), access) || strings.Contains(logs.String(), refresh) {
		t.Fatal("a token in the log")
	}
}

var formAction = regexp.MustCompile(`(?s)<form[^>]*\bid="kc-form-login"[^>]*>|<form[^>]*\baction="[^"]*"[^>]*\bid="kc-form-login"[^>]*>`)
var actionAttr = regexp.MustCompile(`\baction="([^"]+)"`)

func loginFormAction(t *testing.T, page string) string {
	t.Helper()
	form := formAction.FindString(page)
	m := actionAttr.FindStringSubmatch(form)
	if m == nil {
		t.Fatalf("no login form on Keycloak's page:\n%s", page)
	}
	return html.UnescapeString(m[1])
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// syncBuffer is a bytes.Buffer safe for the hub's goroutines and the test.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
