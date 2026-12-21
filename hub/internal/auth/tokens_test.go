package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/store"
)

// apiCall sends a JSON request the way fm does.
func (h *hub) apiCall(method, target, body string, opts ...reqOpt) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", "flagman-fm/2.0.0")
	r.RemoteAddr = "192.0.2.10:50000"
	for _, o := range opts {
		o(r)
	}
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, r)
	return rec
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e struct {
		Error struct {
			Code  string  `json:"code"`
			Field *string `json:"field"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("not an error body: %d %s", rec.Code, rec.Body)
	}
	return e.Error.Code
}

type started struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

func (h *hub) startDevice() started {
	h.t.Helper()
	rec := h.apiCall("POST", "/api/v1/device/code", "{}")
	var s started
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &s) != nil {
		h.t.Fatalf("device/code: %d %s", rec.Code, rec.Body)
	}
	return s
}

type granted struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	User         struct {
		ID    string  `json:"id"`
		Login string  `json:"login"`
		Name  *string `json:"name"`
	} `json:"user"`
}

func (h *hub) poll(device string) (*httptest.ResponseRecorder, granted) {
	h.t.Helper()
	h.clock.add(DeviceInterval)
	body, _ := json.Marshal(map[string]string{"grant_type": deviceGrant, "device_code": device})
	rec := h.apiCall("POST", "/api/v1/token", string(body))
	var g granted
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &g); err != nil {
			h.t.Fatal(err)
		}
	}
	return rec, g
}

func (h *hub) refreshWith(refresh string) (*httptest.ResponseRecorder, granted) {
	h.t.Helper()
	body, _ := json.Marshal(map[string]string{"grant_type": "refresh_token", "refresh_token": refresh})
	rec := h.apiCall("POST", "/api/v1/token", string(body))
	var g granted
	if rec.Code == http.StatusOK {
		_ = json.Unmarshal(rec.Body.Bytes(), &g)
	}
	return rec, g
}

func bearer(token string) reqOpt { return withHeader("Authorization", "Bearer "+token) }

// confirm plays the person on the /device page: enter the code, check, then approve or deny.
func (h *hub) confirm(session *http.Cookie, userCode, action string) *httptest.ResponseRecorder {
	h.t.Helper()
	origin := withHeader("Origin", base)
	rec := h.do("POST", "/device", url.Values{"action": {"check"}, "code": {userCode}}.Encode(), withCookies(session), origin)
	if rec.Code != http.StatusOK {
		return rec
	}
	return h.do("POST", "/device", url.Values{"action": {action}, "code": {userCode}}.Encode(), withCookies(session), origin)
}

// signInFm runs the whole device flow for the person of session and returns the tokens.
func (h *hub) signInFm(session *http.Cookie) granted {
	h.t.Helper()
	s := h.startDevice()
	if rec := h.confirm(session, s.UserCode, "approve"); rec.Code != http.StatusOK {
		h.t.Fatalf("approve: %d %s", rec.Code, rec.Body)
	}
	rec, g := h.poll(s.DeviceCode)
	if rec.Code != http.StatusOK {
		h.t.Fatalf("poll: %d %s", rec.Code, rec.Body)
	}
	return g
}

var tokenShape = regexp.MustCompile(`^fmh_(at|rt|dc)_[A-Za-z0-9_-]{43}$`)

func TestDeviceFlow(t *testing.T) {
	idp := newIdP(t)
	h := newHub(t, idp, nil)
	session := h.mustSignIn(nil)

	s := h.startDevice()
	if !tokenShape.MatchString(s.DeviceCode) || !strings.HasPrefix(s.DeviceCode, "fmh_dc_") {
		t.Fatalf("device code %q", s.DeviceCode)
	}
	if !regexp.MustCompile(`^[BCDFGHJKLMNPQRSTVWXZ]{4}-[BCDFGHJKLMNPQRSTVWXZ]{4}$`).MatchString(s.UserCode) {
		t.Fatalf("user code %q", s.UserCode)
	}
	if s.VerificationURI != base+"/device" || s.VerificationURIComplete != base+"/device?code="+s.UserCode ||
		s.ExpiresIn != 600 || s.Interval != 5 {
		t.Fatalf("answer %+v", s)
	}

	// before the person confirms
	if rec, _ := h.poll(s.DeviceCode); rec.Code != 400 || errCode(t, rec) != "authorization_pending" {
		t.Fatalf("pending: %d %s", rec.Code, rec.Body)
	}

	// the link sends a browser without a session to sign in, and back
	rec := h.do("GET", "/device?code="+strings.ToLower(s.UserCode), "")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/signin?next="+url.QueryEscape("/device?code="+s.UserCode) {
		t.Fatalf("anonymous /device: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	// signed in, the link fills the code in but does not confirm anything
	rec = h.do("GET", "/device?code="+s.UserCode, "", withCookies(session))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `value="`+s.UserCode+`"`) ||
		strings.Contains(rec.Body.String(), `value="approve"`) {
		t.Fatalf("/device with a code: %d %s", rec.Code, rec.Body)
	}
	// checking the code shows where the request came from and asks to confirm
	rec = h.do("POST", "/device", url.Values{"action": {"check"}, "code": {strings.ToLower(strings.ReplaceAll(s.UserCode, "-", ""))}}.Encode(),
		withCookies(session), withHeader("Origin", base))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "192.0.2.10") || !strings.Contains(body, "flagman-fm/2.0.0") ||
		!strings.Contains(body, `value="approve"`) || !strings.Contains(body, "@ivan") {
		t.Fatalf("check: %d %s", rec.Code, body)
	}
	// still pending: checking is not confirming
	if rec, _ := h.poll(s.DeviceCode); errCode(t, rec) != "authorization_pending" {
		t.Fatalf("after check: %s", rec.Body)
	}
	rec = h.do("POST", "/device", url.Values{"action": {"approve"}, "code": {s.UserCode}}.Encode(),
		withCookies(session), withHeader("Origin", base))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Confirmed") {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body)
	}

	rec, g := h.poll(s.DeviceCode)
	if rec.Code != 200 || g.TokenType != "Bearer" || g.ExpiresIn != 3600 ||
		!strings.HasPrefix(g.AccessToken, "fmh_at_") || !strings.HasPrefix(g.RefreshToken, "fmh_rt_") ||
		!tokenShape.MatchString(g.AccessToken) || !tokenShape.MatchString(g.RefreshToken) ||
		g.User.Login != "ivan" || g.User.Name == nil || *g.User.Name != "Ivan Petrov" || g.User.ID == "" {
		t.Fatalf("tokens: %d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("token answer may be cached")
	}
	// a device code works once
	if rec, _ := h.poll(s.DeviceCode); errCode(t, rec) != "invalid_grant" {
		t.Fatalf("second poll: %s", rec.Body)
	}
	// and so does the user code
	if rec := h.confirm(session, s.UserCode, "approve"); rec.Code != http.StatusNotFound {
		t.Fatalf("used user code: %d", rec.Code)
	}

	// the access token signs fm in, as a bearer request
	if w := h.whoami(bearer(g.AccessToken)); w.Kind != Bearer || w.Login != "ivan" || w.Via != "token" {
		t.Fatalf("bearer: %+v", w)
	}
	// a refresh token is not an access token, and the reverse
	if w := h.whoami(bearer(g.RefreshToken)); w.Kind != Anonymous {
		t.Fatal("a refresh token works as a bearer token")
	}
	if rec, _ := h.refreshWith(g.AccessToken); errCode(t, rec) != "invalid_grant" {
		t.Fatal("an access token works as a refresh token")
	}

	// refresh: a new access token and a new refresh token (rotation)
	rec, r1 := h.refreshWith(g.RefreshToken)
	if rec.Code != 200 || r1.AccessToken == "" || r1.AccessToken == g.AccessToken ||
		!strings.HasPrefix(r1.RefreshToken, prefixRefresh) || r1.RefreshToken == g.RefreshToken ||
		r1.User.Login != "ivan" {
		t.Fatalf("refresh: %d %s", rec.Code, rec.Body)
	}
	if h.whoami(bearer(r1.AccessToken)).Kind != Bearer || h.whoami(bearer(g.AccessToken)).Kind != Bearer {
		t.Fatal("access tokens after refresh")
	}

	// revoke: the refresh token and every access token from it stop working
	if rec := h.apiCall("POST", "/api/v1/token/revoke", `{"token":"`+r1.RefreshToken+`"}`); rec.Code != http.StatusNoContent ||
		rec.Body.Len() != 0 {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	for _, tok := range []string{g.AccessToken, r1.AccessToken} {
		if w := h.whoami(bearer(tok)); w.Kind != Anonymous {
			t.Fatalf("access token after revoke: %+v", w)
		}
	}
	if rec, _ := h.refreshWith(r1.RefreshToken); rec.Code != 400 || errCode(t, rec) != "invalid_grant" {
		t.Fatalf("refresh after revoke: %d %s", rec.Code, rec.Body)
	}
	// revoking again, or an unknown token, is still 204
	for _, tok := range []string{r1.RefreshToken, g.RefreshToken, "fmh_rt_nothing", "whatever"} {
		if rec := h.apiCall("POST", "/api/v1/token/revoke", `{"token":"`+tok+`"}`); rec.Code != http.StatusNoContent {
			t.Fatalf("revoke %q: %d", tok, rec.Code)
		}
	}

	// a revoked token decides alone, even with a session cookie
	if w := h.whoami(bearer(g.AccessToken), withCookies(session)); w.Kind != Anonymous {
		t.Fatal("a revoked token with a session cookie is not anonymous")
	}

	// the approval, the token and its revocation are in the audit table, without the token
	var events, details string
	err := h.svc.users.db.QueryRow("SELECT group_concat(event, ' '), group_concat(details, ' ') FROM audit WHERE user_id = ?",
		g.User.ID).Scan(&events, &details)
	if err != nil || events != "sign_in device_approved token_issued token_revoked" ||
		strings.Contains(details, g.RefreshToken) || strings.Contains(details, g.AccessToken) ||
		strings.Contains(details, r1.RefreshToken) {
		t.Fatalf("audit: %q %q %v", events, details, err)
	}
}

func TestDeviceRevokeAccessToken(t *testing.T) {
	h := newHub(t, newIdP(t), nil)
	g := h.signInFm(h.mustSignIn(nil))
	// revoking with the access token ends the whole sign-in (RFC 7009 allows either)
	if rec := h.apiCall("POST", "/api/v1/token/revoke", `{"token":"`+g.AccessToken+`"}`); rec.Code != 204 {
		t.Fatal(rec.Code)
	}
	if rec, _ := h.refreshWith(g.RefreshToken); errCode(t, rec) != "invalid_grant" {
		t.Fatal("the refresh token survived revoking its access token")
	}
}

func TestDeviceDenyExpireSlowDown(t *testing.T) {
	h := newHub(t, newIdP(t), nil)
	session := h.mustSignIn(nil)

	s := h.startDevice()
	if rec := h.confirm(session, s.UserCode, "deny"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Declined") {
		t.Fatalf("deny: %d %s", rec.Code, rec.Body)
	}
	if rec, _ := h.poll(s.DeviceCode); errCode(t, rec) != "access_denied" {
		t.Fatalf("denied: %s", rec.Body)
	}
	if rec := h.confirm(session, s.UserCode, "approve"); rec.Code != http.StatusNotFound {
		t.Fatal("a declined code can be approved")
	}

	// polling too fast: slow_down, and the hub expects 5 more seconds from then on
	s = h.startDevice()
	h.poll(s.DeviceCode)
	body := `{"grant_type":"` + deviceGrant + `","device_code":"` + s.DeviceCode + `"}`
	if rec := h.apiCall("POST", "/api/v1/token", body); errCode(t, rec) != "slow_down" {
		t.Fatalf("fast poll: %s", rec.Body)
	}
	h.clock.add(DeviceInterval) // 5 s is now too fast: the interval is 10 s
	if rec := h.apiCall("POST", "/api/v1/token", body); errCode(t, rec) != "slow_down" {
		t.Fatalf("poll at the old interval: %s", rec.Body)
	}
	h.clock.add(15 * time.Second) // each slow_down adds 5 s, on the client and on the hub
	if rec := h.apiCall("POST", "/api/v1/token", body); errCode(t, rec) != "authorization_pending" {
		t.Fatalf("poll at the new interval: %s", rec.Body)
	}

	// a code expires after 10 minutes, also when approved too late
	s = h.startDevice()
	h.clock.add(DeviceCodeTTL)
	if rec := h.confirm(session, s.UserCode, "approve"); rec.Code != http.StatusNotFound {
		t.Fatalf("approve expired: %d", rec.Code)
	}
	if rec, _ := h.poll(s.DeviceCode); errCode(t, rec) != "expired_token" {
		t.Fatalf("expired: %s", rec.Body)
	}
	// approved, then expired before the client came back
	s = h.startDevice()
	h.confirm(session, s.UserCode, "approve")
	h.clock.add(DeviceCodeTTL)
	if rec, _ := h.poll(s.DeviceCode); errCode(t, rec) != "expired_token" {
		t.Fatalf("approved but expired: %s", rec.Body)
	}
	// long after, the code is forgotten
	h.clock.add(2 * keepExpired)
	h.startDevice()
	if rec, _ := h.poll(s.DeviceCode); errCode(t, rec) != "invalid_grant" {
		t.Fatalf("forgotten: %s", rec.Body)
	}
	if rec, _ := h.poll("fmh_dc_unknown"); errCode(t, rec) != "invalid_grant" {
		t.Fatalf("unknown: %s", rec.Body)
	}
}

func TestTokenLifetimes(t *testing.T) {
	h := newHub(t, newIdP(t), nil)
	session := h.mustSignIn(nil)

	g := h.signInFm(session)
	h.clock.add(AccessTokenTTL)
	if h.whoami(bearer(g.AccessToken)).Kind != Anonymous {
		t.Fatal("access token lives longer than an hour")
	}
	rec, r := h.refreshWith(g.RefreshToken)
	if rec.Code != 200 || h.whoami(bearer(r.AccessToken)).Kind != Bearer {
		t.Fatalf("refresh after an hour: %d", rec.Code)
	}

	// 30 days without use end the sign-in
	h.clock.add(RefreshIdleTTL - time.Minute)
	rec, r = h.refreshWith(r.RefreshToken)
	if rec.Code != 200 {
		t.Fatal("refresh within 30 days")
	}
	h.clock.add(RefreshIdleTTL)
	if rec, _ := h.refreshWith(r.RefreshToken); errCode(t, rec) != "invalid_grant" {
		t.Fatal("refresh after 30 idle days")
	}
}

func TestTokenHardLimit(t *testing.T) {
	h := newHub(t, newIdP(t), nil)
	refresh := h.signInFm(h.mustSignIn(nil)).RefreshToken
	for d := time.Duration(0); d < RefreshTokenTTL-20*24*time.Hour; d += 20 * 24 * time.Hour {
		h.clock.add(20 * 24 * time.Hour)
		rec, r := h.refreshWith(refresh)
		if rec.Code != 200 {
			t.Fatalf("refresh on day %d: %s", d/(24*time.Hour)+20, rec.Body)
		}
		refresh = r.RefreshToken
	}
	h.clock.add(20 * 24 * time.Hour) // day 100
	if rec, _ := h.refreshWith(refresh); errCode(t, rec) != "invalid_grant" {
		t.Fatal("refresh after 90 days")
	}
}

// Every refresh replaces the refresh token. The old one is refused; soon after its refresh that
// is all (a second fm raced the first), later it ends the sign-in (someone else has a copy).
func TestRefreshRotation(t *testing.T) {
	h := newHub(t, newIdP(t), nil)
	g := h.signInFm(h.mustSignIn(nil))
	other := h.signInFm(h.mustSignIn(nil)) // a second sign-in of the same person

	rec, r1 := h.refreshWith(g.RefreshToken)
	if rec.Code != 200 || r1.RefreshToken == "" || r1.RefreshToken == g.RefreshToken {
		t.Fatalf("refresh: %d %s", rec.Code, rec.Body)
	}
	// the race: the old token right after its refresh is refused, the sign-in lives on
	h.clock.add(RefreshReuseGrace - time.Second)
	if rec, _ := h.refreshWith(g.RefreshToken); errCode(t, rec) != "invalid_grant" {
		t.Fatalf("the replaced token still works: %s", rec.Body)
	}
	rec, r2 := h.refreshWith(r1.RefreshToken)
	if rec.Code != 200 || h.whoami(bearer(r2.AccessToken)).Kind != Bearer {
		t.Fatalf("a late copy within the grace ended the sign-in: %d %s", rec.Code, rec.Body)
	}

	// later, any token the sign-in had before ends it, with every access token from it
	h.clock.add(RefreshReuseGrace + time.Second)
	if rec, _ := h.refreshWith(g.RefreshToken); errCode(t, rec) != "invalid_grant" {
		t.Fatalf("reuse: %s", rec.Body)
	}
	if h.whoami(bearer(r2.AccessToken)).Kind != Anonymous {
		t.Fatal("the access token survived the reuse of a replaced refresh token")
	}
	if rec, _ := h.refreshWith(r2.RefreshToken); errCode(t, rec) != "invalid_grant" {
		t.Fatal("the current refresh token survived the reuse")
	}
	// the person's other sign-in is not touched
	if h.whoami(bearer(other.AccessToken)).Kind != Bearer {
		t.Fatal("the reuse ended another sign-in")
	}
	var n int
	err := h.svc.users.db.QueryRow(`SELECT count(*) FROM audit WHERE event = 'access_removed'
		AND user_id = ? AND details LIKE '%refresh_reused%'`, g.User.ID).Scan(&n)
	if err != nil || n != 1 {
		t.Fatalf("audit of the reuse: %d %v", n, err)
	}
	// the ended sign-in's old tokens are gone with it: no second audit record
	if rec, _ := h.refreshWith(r1.RefreshToken); errCode(t, rec) != "invalid_grant" {
		t.Fatal("an old token after the end")
	}
	var used int
	if err := h.svc.users.db.QueryRow("SELECT count(*) FROM refresh_used").Scan(&used); err != nil || used != 0 {
		t.Fatalf("refresh_used keeps %d rows of ended sign-ins (%v)", used, err)
	}
}

// fm hub logout may hold a refresh token another fm has just replaced: it still ends the sign-in.
func TestRevokeWithAReplacedRefreshToken(t *testing.T) {
	h := newHub(t, newIdP(t), nil)
	g := h.signInFm(h.mustSignIn(nil))
	_, r1 := h.refreshWith(g.RefreshToken)
	if rec := h.apiCall("POST", "/api/v1/token/revoke", `{"token":"`+g.RefreshToken+`"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	if h.whoami(bearer(r1.AccessToken)).Kind != Anonymous {
		t.Fatal("the sign-in survived revoking its replaced refresh token")
	}
	if rec, _ := h.refreshWith(r1.RefreshToken); errCode(t, rec) != "invalid_grant" {
		t.Fatal("the current refresh token survived")
	}
}

// A client refreshing in a loop keeps only keepReplaced old hashes; an older copy is refused
// without ending the sign-in.
func TestReplacedTokensAreCapped(t *testing.T) {
	h := newHub(t, newIdP(t), nil)
	first := h.signInFm(h.mustSignIn(nil)).RefreshToken
	refresh := first
	for i := 0; i < keepReplaced+5; i++ {
		rec, r := h.refreshWith(refresh)
		if rec.Code != 200 {
			t.Fatalf("refresh %d: %s", i, rec.Body)
		}
		refresh = r.RefreshToken
	}
	var n int
	if err := h.svc.users.db.QueryRow("SELECT count(*) FROM refresh_used").Scan(&n); err != nil || n != keepReplaced {
		t.Fatalf("refresh_used keeps %d rows, want %d (%v)", n, keepReplaced, err)
	}
	h.clock.add(RefreshReuseGrace + time.Second)
	if rec, _ := h.refreshWith(first); errCode(t, rec) != "invalid_grant" {
		t.Fatal("the oldest token works")
	}
	if rec, _ := h.refreshWith(refresh); rec.Code != 200 {
		t.Fatalf("a copy older than the cap ended the sign-in: %s", rec.Body)
	}
}

func TestTokensStoredHashed(t *testing.T) {
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := newHubOn(t, st, newIdP(t), nil)
	session := h.mustSignIn(nil)
	s := h.startDevice()
	h.confirm(session, s.UserCode, "approve")
	_, g := h.poll(s.DeviceCode)
	_, r := h.refreshWith(g.RefreshToken)

	for _, table := range []string{"device_codes", "refresh_tokens", "refresh_used", "access_tokens"} {
		rows, err := st.DB.Query("SELECT * FROM " + table)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for _, v := range vals {
				var b []byte
				switch v := v.(type) {
				case string:
					b = []byte(v)
				case []byte:
					b = v
				}
				for _, secret := range []string{s.DeviceCode, g.AccessToken, g.RefreshToken, r.AccessToken, r.RefreshToken} {
					if bytes.Contains(b, []byte(secret)) || bytes.Contains(b, []byte(strings.SplitN(secret, "_", 3)[2])) {
						t.Fatalf("%s stores a token in the clear", table)
					}
				}
			}
		}
		rows.Close()
	}
}

func TestTokensPage(t *testing.T) {
	h := newHub(t, newIdP(t), func(c *Config) { c.Admins = []string{"alice"} })
	origin := withHeader("Origin", base)
	ivan := h.mustSignIn(nil)
	alice := h.mustSignIn(map[string]any{"sub": "sub-2", "preferred_username": "alice", "name": "Alice"})

	g1 := h.signInFm(ivan)
	g2 := h.signInFm(ivan)
	ga := h.signInFm(alice)

	// the list shows ivan's two sign-ins, not alice's, and never a token
	rec := h.do("GET", "/tokens", "", withCookies(ivan))
	body := rec.Body.String()
	ids := regexp.MustCompile(`name="id" value="(t_[a-z0-9]+)"`).FindAllStringSubmatch(body, -1)
	if rec.Code != 200 || len(ids) != 2 || !strings.Contains(body, "flagman-fm/2.0.0") ||
		strings.Contains(body, "Everyone") || strings.Contains(body, "fmh_") {
		t.Fatalf("ivan's list: %d %s", rec.Code, body)
	}

	// changes need the hub's Origin
	if rec := h.do("POST", "/tokens/revoke", "all=1", withCookies(ivan)); rec.Code != http.StatusForbidden {
		t.Fatalf("revoke without Origin: %d", rec.Code)
	}
	// bearer tokens cannot manage tokens, nor can anonymous requests
	if rec := h.do("GET", "/tokens", "", bearer(g1.AccessToken)); rec.Code != http.StatusForbidden {
		t.Fatalf("bearer /tokens: %d", rec.Code)
	}
	if rec := h.do("POST", "/tokens/revoke", "all=1", bearer(g1.AccessToken)); rec.Code != http.StatusForbidden ||
		h.whoami(bearer(g1.AccessToken)).Kind != Bearer {
		t.Fatalf("bearer revoke: %d", rec.Code)
	}
	if rec := h.do("GET", "/tokens", ""); rec.Code != http.StatusSeeOther {
		t.Fatalf("anonymous /tokens: %d", rec.Code)
	}

	// alice cannot revoke ivan's sign-in by its id through her own form
	h.do("POST", "/tokens/revoke", "id="+ids[0][1], withCookies(alice), origin)
	if h.whoami(bearer(g1.AccessToken)).Kind != Bearer || h.whoami(bearer(g2.AccessToken)).Kind != Bearer {
		t.Fatal("someone else's id revoked a token")
	}

	// ivan revokes one: that computer loses access, the other keeps it
	rec = h.do("POST", "/tokens/revoke", "id="+ids[0][1], withCookies(ivan), origin)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("revoke one: %d", rec.Code)
	}
	gone, kept := 0, 0
	for _, g := range []granted{g1, g2} {
		if h.whoami(bearer(g.AccessToken)).Kind == Bearer {
			kept++
		} else if rec, _ := h.refreshWith(g.RefreshToken); errCode(t, rec) == "invalid_grant" {
			gone++
		}
	}
	if gone != 1 || kept != 1 {
		t.Fatalf("revoke one: gone %d kept %d", gone, kept)
	}

	// a member may not revoke someone else's sign-ins
	rec = h.do("GET", "/whoami", "", withCookies(alice))
	var a who
	_ = json.Unmarshal(rec.Body.Bytes(), &a)
	if rec := h.do("POST", "/tokens/revoke-user", "user="+a.ID, withCookies(ivan), origin); rec.Code != http.StatusForbidden ||
		h.whoami(bearer(ga.AccessToken)).Kind != Bearer {
		t.Fatalf("member revoke-user: %d", rec.Code)
	}

	// the admin sees everyone, also a person with a web session and no fm, and revokes all of ivan's
	webOnly := h.mustSignIn(map[string]any{"sub": "sub-3", "preferred_username": "maria"})
	rec = h.do("GET", "/tokens", "", withCookies(alice))
	if !strings.Contains(rec.Body.String(), "Everyone") || !strings.Contains(rec.Body.String(), "@ivan") ||
		!strings.Contains(rec.Body.String(), "@maria") {
		t.Fatalf("admin list: %s", rec.Body)
	}
	ma := h.whoami(withCookies(webOnly))
	if rec := h.do("POST", "/tokens/revoke-user", "user="+ma.ID, withCookies(alice), origin); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/tokens?done=user" || h.whoami(withCookies(webOnly)).Kind != Anonymous {
		t.Fatalf("admin revoke-user of a web session: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	iv := h.whoami(withCookies(ivan))
	if rec := h.do("POST", "/tokens/revoke-user", "user="+iv.ID, withCookies(alice), origin); rec.Code != http.StatusSeeOther {
		t.Fatalf("admin revoke-user: %d", rec.Code)
	}
	for _, g := range []granted{g1, g2} {
		if h.whoami(bearer(g.AccessToken)).Kind != Anonymous {
			t.Fatal("ivan's token survived the admin's revoke")
		}
	}
	if h.whoami(withCookies(ivan)).Kind != Anonymous {
		t.Fatal("ivan's web session survived the admin's revoke")
	}
	if h.whoami(withCookies(alice)).Kind == Anonymous {
		t.Fatal("alice's own web session went too")
	}
	if h.whoami(bearer(ga.AccessToken)).Kind != Bearer {
		t.Fatal("alice's own token went too")
	}

	// revoke all of one's own
	if rec := h.do("POST", "/tokens/revoke", "all=1", withCookies(alice), origin); rec.Code != http.StatusSeeOther ||
		h.whoami(bearer(ga.AccessToken)).Kind != Anonymous {
		t.Fatalf("revoke all: %d", rec.Code)
	}
	// a token cannot use admin powers: alice's fm (admin) is a bearer request, refused on the page
	ga = h.signInFm(alice)
	if rec := h.do("POST", "/tokens/revoke-user", "user="+iv.ID, bearer(ga.AccessToken)); rec.Code != http.StatusForbidden {
		t.Fatalf("bearer admin: %d", rec.Code)
	}
}

func TestDeviceAPIBodies(t *testing.T) {
	h := newHub(t, newIdP(t), nil)
	cases := []struct {
		path, ctype, body string
		status            int
		code              string
	}{
		{"/api/v1/device/code", "text/plain", "{}", 415, "unsupported_media_type"},
		{"/api/v1/device/code", "application/json; charset=latin1", "{}", 415, "unsupported_media_type"},
		{"/api/v1/device/code", "application/json", "[]", 400, "bad_json"},
		{"/api/v1/device/code", "application/json", "{} {}", 400, "bad_json"},
		{"/api/v1/device/code", "application/json", `{"x":1}`, 400, "unknown_field"},
		{"/api/v1/device/code", "application/json", "{\"a\":\"\xff\"}", 400, "bad_json"},
		{"/api/v1/token", "application/json", `{"grant_type":"refresh_token","refresh_token":"\ud800"}`, 400, "bad_json"},
		{"/api/v1/token", "application/json", `{}`, 400, "invalid"},
		{"/api/v1/token", "application/json", `{"grant_type":5}`, 400, "invalid"},
		{"/api/v1/token", "application/json", `{"grant_type":"password"}`, 400, "unsupported_grant_type"},
		{"/api/v1/token", "application/json", `{"grant_type":"refresh_token"}`, 400, "invalid"},
		{"/api/v1/token", "application/json", `{"grant_type":"refresh_token","refresh_token":"x","device_code":"y"}`, 400, "unknown_field"},
		{"/api/v1/token", "application/json", `{"grant_type":"` + deviceGrant + `"}`, 400, "invalid"},
		{"/api/v1/token", "application/json", `{"grant_type":"refresh_token","refresh_token":"fmh_rt_x"}`, 400, "invalid_grant"},
		{"/api/v1/token/revoke", "application/json", `{}`, 400, "invalid"},
		{"/api/v1/token/revoke", "application/json", `{"token":"a","client_id":"b"}`, 400, "unknown_field"},
		{"/api/v1/token/revoke", "application/json", `{"token":"` + strings.Repeat("a", 70000) + `"}`, 413, "too_large"},
	}
	for _, c := range cases {
		rec := h.apiCall("POST", c.path, c.body, withHeader("Content-Type", c.ctype))
		if rec.Code != c.status || errCode(t, rec) != c.code {
			t.Errorf("%s %s %.40q: %d %s", c.path, c.ctype, c.body, rec.Code, rec.Body)
		}
	}
	// a valid surrogate pair is fine
	rec := h.apiCall("POST", "/api/v1/token", `{"grant_type":"refresh_token","refresh_token":"\ud83d\ude00"}`)
	if errCode(t, rec) != "invalid_grant" {
		t.Fatalf("surrogate pair: %s", rec.Body)
	}
	if rec := h.apiCall("POST", "/api/v1/device/code", "{}", withHeader("Content-Type", "application/json; charset=UTF-8")); rec.Code != 200 {
		t.Fatalf("charset=UTF-8: %d", rec.Code)
	}
}

func TestDeviceFlowNeedsSSO(t *testing.T) {
	// the emergency admin alone: nobody can confirm a code
	h := newHub(t, nil, func(c *Config) { c.EmergencyPassword = "correct horse battery staple" })
	if rec := h.apiCall("POST", "/api/v1/device/code", "{}"); rec.Code != 404 || errCode(t, rec) != "not_found" {
		t.Fatalf("without SSO: %d %s", rec.Code, rec.Body)
	}
	// no base URL: no web sign-in at all
	h = newHub(t, nil, func(c *Config) { c.BaseURL = "" })
	if rec := h.apiCall("POST", "/api/v1/device/code", "{}"); rec.Code != 404 {
		t.Fatalf("without base URL: %d", rec.Code)
	}
}

func TestDeviceEmergencyAdminRefused(t *testing.T) {
	const pw = "correct horse battery staple"
	h := newHub(t, newIdP(t), func(c *Config) { c.EmergencyPassword = pw })
	rec := h.do("POST", "/auth/emergency", url.Values{"password": {pw}}.Encode(), withHeader("Origin", base))
	admin := cookie(rec, "__Host-flagman_session")
	if admin == nil {
		t.Fatal("emergency sign-in")
	}
	s := h.startDevice()
	if rec := h.do("GET", "/device", "", withCookies(admin)); !strings.Contains(rec.Body.String(), "emergency admin cannot") ||
		strings.Contains(rec.Body.String(), `name="code"`) {
		t.Fatalf("page: %s", rec.Body)
	}
	if rec := h.confirm(admin, s.UserCode, "approve"); rec.Code != http.StatusForbidden {
		t.Fatalf("emergency approve: %d", rec.Code)
	}
	if rec, _ := h.poll(s.DeviceCode); errCode(t, rec) != "authorization_pending" {
		t.Fatal("the emergency admin signed fm in")
	}
}

func TestDeviceRateLimits(t *testing.T) {
	h := newHub(t, newIdP(t), nil)
	for i := 0; i < maxCodeRequests; i++ {
		h.startDevice()
	}
	rec := h.apiCall("POST", "/api/v1/device/code", "{}")
	if rec.Code != 429 || errCode(t, rec) != "rate_limited" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("code requests: %d %s", rec.Code, rec.Body)
	}
	// another address is not affected
	if rec := h.apiCall("POST", "/api/v1/device/code", "{}", from("192.0.2.11:1")); rec.Code != 200 {
		t.Fatalf("other address: %d", rec.Code)
	}
	h.clock.add(codeRequestSpan)
	h.startDevice()

	// guessing codes on the page
	session := h.mustSignIn(nil)
	form := url.Values{"action": {"check"}, "code": {"BBBB-BBBB"}}.Encode()
	for i := 0; i < maxCodeEntries; i++ {
		if rec := h.do("POST", "/device", form, withCookies(session), withHeader("Origin", base)); rec.Code != http.StatusNotFound {
			t.Fatalf("guess %d: %d", i, rec.Code)
		}
	}
	if rec := h.do("POST", "/device", form, withCookies(session), withHeader("Origin", base)); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("too many guesses: %d", rec.Code)
	}
	// the limit is per person: someone else from the same address (one proxy for a whole
	// office) still enters their code
	other := h.mustSignIn(map[string]any{"sub": "sub-2", "preferred_username": "olga"})
	if rec := h.do("POST", "/device", form, withCookies(other), withHeader("Origin", base)); rec.Code != http.StatusNotFound {
		t.Fatalf("another person from the same address: %d", rec.Code)
	}
}

func TestDeviceAddressBehindProxy(t *testing.T) {
	h := newHub(t, newIdP(t), func(c *Config) { c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")} })
	// from the trusted proxy: the address it appended
	rec := h.apiCall("POST", "/api/v1/device/code", "{}", from("10.0.0.1:1"),
		withHeader("X-Forwarded-For", "203.0.113.9, 198.51.100.7"))
	var s started
	_ = json.Unmarshal(rec.Body.Bytes(), &s)
	session := h.mustSignIn(nil)
	page := h.do("POST", "/device", url.Values{"action": {"check"}, "code": {s.UserCode}}.Encode(),
		withCookies(session), withHeader("Origin", base)).Body.String()
	if !strings.Contains(page, "198.51.100.7") || strings.Contains(page, "203.0.113.9") {
		t.Fatalf("behind the proxy: %s", page)
	}
	// from anyone else X-Forwarded-For is ignored
	rec = h.apiCall("POST", "/api/v1/device/code", "{}", withHeader("X-Forwarded-For", "198.51.100.8"))
	_ = json.Unmarshal(rec.Body.Bytes(), &s)
	page = h.do("POST", "/device", url.Values{"action": {"check"}, "code": {s.UserCode}}.Encode(),
		withCookies(session), withHeader("Origin", base)).Body.String()
	if !strings.Contains(page, "192.0.2.10") || strings.Contains(page, "198.51.100.8") {
		t.Fatalf("direct: %s", page)
	}
}

func TestDevicePageEscapes(t *testing.T) {
	h := newHub(t, newIdP(t), nil)
	rec := h.apiCall("POST", "/api/v1/device/code", "{}", withHeader("User-Agent", "<script>alert(1)</script>\u202e"))
	var s started
	_ = json.Unmarshal(rec.Body.Bytes(), &s)
	session := h.mustSignIn(nil)
	page := h.do("POST", "/device", url.Values{"action": {"check"}, "code": {s.UserCode}}.Encode(),
		withCookies(session), withHeader("Origin", base)).Body.String()
	if strings.Contains(page, "<script>") || strings.Contains(page, "\u202e") || !strings.Contains(page, "&lt;script&gt;") {
		t.Fatalf("client not escaped: %s", page)
	}
	if rec := h.do("GET", "/device?code=%3Cb%3E", "", withCookies(session)); strings.Contains(rec.Body.String(), "<b>") {
		t.Fatal("typed code not escaped")
	}
}

func TestNormalizeUserCode(t *testing.T) {
	for in, want := range map[string]string{
		"WDJB-MJHT": "WDJBMJHT", "wdjbmjht": "WDJBMJHT", " wdjb mjht ": "WDJBMJHT",
		"WDJB-MJHA": "", "WDJB": "", "WDJB-MJHTX": "", "": "",
	} {
		if got := normalizeUserCode(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter(2, time.Minute)
	now := time.Now()
	var got []bool
	for _, key := range []string{"a", "a", "a", "b"} {
		got = append(got, l.allow(key, now))
	}
	if !slices.Equal(got, []bool{true, true, false, true}) {
		t.Fatalf("counts: %v", got)
	}
	if !l.allow("a", now.Add(time.Minute)) {
		t.Fatal("window")
	}
	l = newLimiter(1, time.Minute)
	l.maxKeys = 2
	l.allow("a", now)
	l.allow("b", now)
	if l.allow("c", now) {
		t.Fatal("full")
	}
	if !l.allow("c", now.Add(time.Minute)) {
		t.Fatal("old keys are not forgotten")
	}
}

func TestClientAddr(t *testing.T) {
	h := newHub(t, newIdP(t), func(c *Config) {
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")}
		c.ReverseProxies = []netip.Prefix{netip.MustParsePrefix("10.0.1.0/24")}
	})
	for _, c := range []struct{ peer, xff, want string }{
		{"192.0.2.1:1", "203.0.113.5", "192.0.2.1"},                          // not a proxy: XFF ignored
		{"10.0.1.7:1", "203.0.113.5", "203.0.113.5"},                         // reverse proxy
		{"10.0.1.7:1", "198.51.100.1, 203.0.113.5", "203.0.113.5"},           // the client's own XFF is not believed
		{"10.0.0.1:1", "198.51.100.1, 203.0.113.5, 10.0.1.7", "203.0.113.5"}, // sign-in proxy behind nginx
		{"10.0.1.7:1", "", "10.0.1.7"},                                       // no header
		{"10.0.1.7:1", "junk", "10.0.1.7"},                                   // garbage stops the walk
		{"10.0.1.7:1", "[2001:db8::1]:443", "2001:db8::1"},
		{"10.0.1.7:1", "[2001:db8::2]", "2001:db8::2"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := h.svc.clientAddr(r); got != c.want {
			t.Errorf("%s %q: %s, want %s", c.peer, c.xff, got, c.want)
		}
	}
	// reverse proxies are not trusted for sign-in
	if w := h.whoami(from("10.0.1.7:1"), withHeader("X-Forwarded-User", "mallory")); w.Kind != Anonymous {
		t.Fatalf("a reverse proxy passed a user: %+v", w)
	}
}

func TestRateKey(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.1": "192.0.2.1", "2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64", "::ffff:192.0.2.1": "::ffff:192.0.2.1",
	} {
		if got := rateKey(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
	// a host walking through its /64 is one key
	h := newHub(t, newIdP(t), nil)
	for i := 0; i < maxCodeRequests; i++ {
		h.apiCall("POST", "/api/v1/device/code", "{}", from("[2001:db8::"+strconv.Itoa(i+1)+"]:1"))
	}
	if rec := h.apiCall("POST", "/api/v1/device/code", "{}", from("[2001:db8::ff]:1")); rec.Code != 429 {
		t.Fatalf("same /64: %d", rec.Code)
	}
}

func TestRevokeNotices(t *testing.T) {
	h := newHub(t, newIdP(t), func(c *Config) { c.Admins = []string{"ivan"} })
	s := h.mustSignIn(nil)
	rec := h.do("POST", "/tokens/revoke", "id=t_nothing", withCookies(s), withHeader("Origin", base))
	if rec.Header().Get("Location") != "/tokens?done=none" {
		t.Fatalf("unknown id: %q", rec.Header().Get("Location"))
	}
	rec = h.do("POST", "/tokens/revoke-user", "user=u_nobody", withCookies(s), withHeader("Origin", base))
	if rec.Header().Get("Location") != "/tokens?done=none" {
		t.Fatalf("unknown user: %q", rec.Header().Get("Location"))
	}
	if !strings.Contains(h.do("GET", "/tokens?done=none", "", withCookies(s)).Body.String(), "Nothing to revoke") {
		t.Fatal("notice")
	}
}
