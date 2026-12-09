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
	// The realm allows only this redirect URL.
	const hubURL = "http://127.0.0.1:18081"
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
	var logs syncBuffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	listening := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, log, func(a string) { listening <- a }) }()
	select {
	case <-listening:
	case err := <-done:
		t.Fatalf("hub did not start: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("hub did not start")
	}
	defer func() {
		cancel()
		<-done
		if t.Failed() {
			t.Log(logs.String())
		}
	}()

	for _, c := range []struct{ user, password, login, name, role string }{
		{"alice", "alice-test-pass", "alice", "Alice Admin", "admin"},
		{"bob", "bob-test-pass", "bob", "Bob Member", "member"},
	} {
		t.Run(c.user, func(t *testing.T) {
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
				"username": {c.user}, "password": {c.password}, "credentialId": {""},
			})
			if err != nil {
				t.Fatal(err)
			}
			body := readAll(t, resp)
			if resp.StatusCode != http.StatusOK || resp.Request.URL.String() != hubURL+"/api/v1/me" {
				t.Fatalf("after Keycloak: %d at %s:\n%s", resp.StatusCode, resp.Request.URL, body)
			}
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
