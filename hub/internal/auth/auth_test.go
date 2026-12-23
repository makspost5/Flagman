package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/store"
)

// ---- a fake identity provider ----

var (
	rsaKeyOnce sync.Once
	rsaKeys    [2]*rsa.PrivateKey
)

func testRSAKeys(t *testing.T) [2]*rsa.PrivateKey {
	rsaKeyOnce.Do(func() {
		for i := range rsaKeys {
			k, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				panic(err)
			}
			rsaKeys[i] = k
		}
	})
	return rsaKeys
}

type signer struct {
	kid string
	alg string
	rsa *rsa.PrivateKey
	ec  *ecdsa.PrivateKey
}

func (s signer) jwk() map[string]string {
	if s.rsa != nil {
		return map[string]string{
			"kty": "RSA", "kid": s.kid, "use": "sig", "alg": s.alg,
			"n": b64(s.rsa.N.Bytes()), "e": b64(big.NewInt(int64(s.rsa.E)).Bytes()),
		}
	}
	size := (s.ec.Curve.Params().BitSize + 7) / 8
	x, y := make([]byte, size), make([]byte, size)
	s.ec.X.FillBytes(x)
	s.ec.Y.FillBytes(y)
	return map[string]string{"kty": "EC", "kid": s.kid, "crv": s.ec.Curve.Params().Name, "x": b64(x), "y": b64(y)}
}

func (s signer) sign(t *testing.T, header map[string]any, payload map[string]any) string {
	t.Helper()
	if header == nil {
		header = map[string]any{"alg": s.alg, "kid": s.kid, "typ": "JWT"}
	}
	hb, _ := json.Marshal(header)
	pb, _ := json.Marshal(payload)
	signed := b64(hb) + "." + b64(pb)
	var sig []byte
	var err error
	switch {
	case s.rsa != nil:
		d := sha256.Sum256([]byte(signed))
		sig, err = rsa.SignPKCS1v15(rand.Reader, s.rsa, crypto.SHA256, d[:])
	default:
		d := sha256.Sum256([]byte(signed))
		var r, ss *big.Int
		r, ss, err = ecdsa.Sign(rand.Reader, s.ec, d[:])
		sig = make([]byte, 64)
		r.FillBytes(sig[:32])
		ss.FillBytes(sig[32:])
	}
	if err != nil {
		t.Fatal(err)
	}
	return signed + "." + b64(sig)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

type grant struct {
	challenge, redirect string
	claims              map[string]any
}

type fakeIdP struct {
	t        *testing.T
	srv      *httptest.Server
	issuer   string // what the metadata and tokens say; defaults to srv.URL
	clientID string
	secret   string

	mu       sync.Mutex
	signer   signer   // signs ID tokens
	keys     []signer // published in the JWKS
	jwksHits int
	codes    map[string]grant
	// tamper changes the ID token claims just before signing; tokenFor replaces the token.
	tamper   func(c map[string]any)
	tokenFor func(c map[string]any) string
}

func newIdP(t *testing.T) *fakeIdP {
	k := testRSAKeys(t)
	idp := &fakeIdP{t: t, clientID: "flagman-hub", codes: map[string]grant{}}
	idp.signer = signer{kid: "k1", alg: "RS256", rsa: k[0]}
	idp.keys = []signer{idp.signer}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 idp.issuerURL(),
			"authorization_endpoint": idp.srv.URL + "/auth",
			"token_endpoint":         idp.srv.URL + "/token",
			"jwks_uri":               idp.srv.URL + "/jwks",
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		idp.mu.Lock()
		defer idp.mu.Unlock()
		idp.jwksHits++
		var keys []map[string]string
		for _, k := range idp.keys {
			keys = append(keys, k.jwk())
		}
		json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	})
	mux.HandleFunc("POST /token", idp.token)
	idp.srv = httptest.NewServer(mux)
	t.Cleanup(idp.srv.Close)
	return idp
}

func (idp *fakeIdP) issuerURL() string {
	if idp.issuer != "" {
		return idp.issuer
	}
	return idp.srv.URL
}

func (idp *fakeIdP) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", 400)
		return
	}
	fail := func(code string) {
		w.WriteHeader(400)
		json.NewEncoder(w).Encode(map[string]string{"error": code})
	}
	if idp.secret != "" {
		id, secret, ok := r.BasicAuth()
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
		if !ok || id != idp.clientID || secret != idp.secret {
			fail("invalid_client")
			return
		}
	} else if r.PostForm.Get("client_id") != idp.clientID {
		fail("invalid_client")
		return
	}
	idp.mu.Lock()
	g, ok := idp.codes[r.PostForm.Get("code")]
	delete(idp.codes, r.PostForm.Get("code"))
	tamper, tokenFor, sg := idp.tamper, idp.tokenFor, idp.signer
	idp.mu.Unlock()
	if !ok || r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("redirect_uri") != g.redirect {
		fail("invalid_grant")
		return
	}
	if pkceChallenge(r.PostForm.Get("code_verifier")) != g.challenge {
		fail("invalid_grant") // PKCE
		return
	}
	c := g.claims
	if tamper != nil {
		tamper(c)
	}
	tok := ""
	if tokenFor != nil {
		tok = tokenFor(c)
	} else {
		tok = sg.sign(idp.t, nil, c)
	}
	json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": tok})
}

// ---- the hub side ----

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type hub struct {
	t     *testing.T
	svc   *Service
	h     http.Handler
	clock *clock
	idp   *fakeIdP
	base  string
}

const base = "https://hub.example"

func newHub(t *testing.T, idp *fakeIdP, mod func(*Config)) *hub {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return newHubOn(t, st, idp, mod)
}

func newHubOn(t *testing.T, st *store.Store, idp *fakeIdP, mod func(*Config)) *hub {
	t.Helper()
	clk := &clock{t: time.Now()}
	cfg := Config{BaseURL: base, Now: clk.now}
	if idp != nil {
		cfg.OIDC = &OIDCConfig{
			Issuer: idp.issuerURL(), ClientID: idp.clientID, ClientSecret: idp.secret,
			Scopes: []string{"openid", "profile", "email"}, GroupsClaim: "groups",
		}
		cfg.HTTPClient = idp.srv.Client()
	}
	if mod != nil {
		mod(&cfg)
	}
	svc, err := New(context.Background(), st.DB, cfg)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	// The auth routes of internal/server/routes.go; the server's tests check that they are there.
	for pattern, h := range map[string]http.HandlerFunc{
		"GET /signin": svc.SignInPage, "GET /auth/oidc": svc.StartOIDC, "GET /auth/callback": svc.FinishOIDC,
		"POST /auth/emergency": svc.Emergency, "POST /auth/signout": svc.SignOut,
		"POST /api/v1/device/code": svc.DeviceCode, "POST /api/v1/token": svc.Token, "POST /api/v1/token/revoke": svc.Revoke,
		"GET /device": svc.DevicePage, "POST /device": svc.DeviceForm, "GET /tokens": svc.TokensPage,
		"POST /tokens/revoke": svc.TokensRevoke, "POST /tokens/revoke-user": svc.TokensRevokeUser,
		"POST /api/v1/local/token": svc.LocalToken, "POST /api/v1/local/signin-link": svc.LocalLink,
		"POST /api/v1/local/shutdown": svc.LocalShutdown, "GET /auth/local": svc.LocalSignIn,
		"POST /auth/local": svc.LocalOpen,
	} {
		mux.HandleFunc(pattern, h)
	}
	mux.HandleFunc("/whoami", func(w http.ResponseWriter, r *http.Request) {
		id := FromContext(r.Context())
		json.NewEncoder(w).Encode(map[string]any{
			"kind": id.Kind, "via": id.Via, "id": id.User.ID, "login": id.User.Login,
			"name": id.User.Name, "role": id.User.Role,
		})
	})
	return &hub{t: t, svc: svc, h: svc.Middleware(mux), clock: clk, idp: idp, base: cfg.BaseURL}
}

type reqOpt func(*http.Request)

func withCookies(cs ...*http.Cookie) reqOpt {
	return func(r *http.Request) {
		for _, c := range cs {
			if c != nil {
				r.AddCookie(c)
			}
		}
	}
}

func withHeader(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }

func from(addr string) reqOpt { return func(r *http.Request) { r.RemoteAddr = addr } }

func (h *hub) do(method, target string, body string, opts ...reqOpt) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	for _, o := range opts {
		o(r)
	}
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, r)
	return rec
}

func cookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

type who struct {
	Kind  Kind   `json:"kind"`
	Via   string `json:"via"`
	ID    string `json:"id"`
	Login string `json:"login"`
	Name  string `json:"name"`
	Role  Role   `json:"role"`
}

func (h *hub) whoami(opts ...reqOpt) who {
	h.t.Helper()
	rec := h.do("GET", "/whoami", "", opts...)
	var w who
	if err := json.Unmarshal(rec.Body.Bytes(), &w); err != nil {
		h.t.Fatalf("whoami: %d %s", rec.Code, rec.Body)
	}
	return w
}

// start begins an OIDC sign-in and returns the sign-in cookie and the query sent to the IdP.
func (h *hub) start(next string) (*http.Cookie, url.Values) {
	h.t.Helper()
	rec := h.do("GET", "/auth/oidc?next="+url.QueryEscape(next), "")
	if rec.Code != http.StatusFound {
		h.t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || !strings.HasPrefix(loc.String(), h.idp.srv.URL+"/auth?") {
		h.t.Fatalf("start redirects to %q", rec.Header().Get("Location"))
	}
	c := cookie(rec, "__Host-flagman_signin")
	if c == nil {
		h.t.Fatal("no sign-in cookie")
	}
	return c, loc.Query()
}

// approve plays the IdP's login page: it issues a code for these claims.
func (h *hub) approve(q url.Values, claims map[string]any) string {
	now := h.clock.now()
	c := map[string]any{
		"iss": h.idp.issuerURL(), "aud": h.idp.clientID, "sub": "sub-1",
		"exp": now.Add(5 * time.Minute).Unix(), "iat": now.Unix(), "nonce": q.Get("nonce"),
		"preferred_username": "ivan", "name": "Ivan Petrov", "email": "ivan@example.com",
	}
	for k, v := range claims {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	code := randomToken()
	h.idp.mu.Lock()
	h.idp.codes[code] = grant{challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), claims: c}
	h.idp.mu.Unlock()
	return code
}

// signIn runs the whole OIDC sign-in and returns the session cookie (nil when refused) and
// the callback's answer.
func (h *hub) signIn(claims map[string]any) (*http.Cookie, *httptest.ResponseRecorder) {
	h.t.Helper()
	sc, q := h.start("/g/abc")
	code := h.approve(q, claims)
	rec := h.do("GET", "/auth/callback?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(q.Get("state")), "",
		withCookies(sc))
	return cookie(rec, "__Host-flagman_session"), rec
}

func (h *hub) mustSignIn(claims map[string]any) *http.Cookie {
	h.t.Helper()
	c, rec := h.signIn(claims)
	if c == nil || rec.Code != http.StatusSeeOther {
		h.t.Fatalf("sign-in refused: %d %s", rec.Code, rec.Body)
	}
	return c
}

// ---- tests ----

func TestOIDCSignIn(t *testing.T) {
	idp := newIdP(t)
	h := newHub(t, idp, nil)

	sc, q := h.start("/g/abc")
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("client_id") != "flagman-hub" ||
		q.Get("redirect_uri") != base+"/auth/callback" || q.Get("scope") != "openid profile email" ||
		q.Get("response_type") != "code" || q.Get("nonce") == "" || q.Get("state") == "" || strings.Contains(sc.Value, q.Get("state")) {
		t.Fatalf("authorization request: %v", q)
	}
	if !sc.HttpOnly || !sc.Secure || sc.SameSite != http.SameSiteLaxMode || sc.Path != "/" {
		t.Fatalf("sign-in cookie attributes: %+v", sc)
	}
	code := h.approve(q, nil)
	rec := h.do("GET", "/auth/callback?code="+code+"&state="+q.Get("state"), "", withCookies(sc))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/g/abc" {
		t.Fatalf("callback: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	session := cookie(rec, "__Host-flagman_session")
	if session == nil || !session.HttpOnly || !session.Secure || session.SameSite != http.SameSiteLaxMode ||
		session.Path != "/" || session.MaxAge != int(DefaultSessionTTL/time.Second) {
		t.Fatalf("session cookie: %+v", session)
	}
	if c := cookie(rec, "__Host-flagman_signin"); c == nil || c.MaxAge >= 0 {
		t.Fatal("the sign-in cookie is not cleared")
	}
	w := h.whoami(withCookies(session))
	if w.Kind != Web || w.Via != "session" || w.Login != "ivan" || w.Name != "Ivan Petrov" || w.Role != Member ||
		!strings.HasPrefix(w.ID, "u_") {
		t.Fatalf("whoami: %+v", w)
	}
	// the page shows who is signed in
	page := h.do("GET", "/signin", "", withCookies(session)).Body.String()
	if !strings.Contains(page, "@ivan") || !strings.Contains(page, "member") || !strings.Contains(page, "Sign out") {
		t.Fatalf("sign-in page for a signed-in person:\n%s", page)
	}
	// the database keeps only the hash of the session token
	var n int
	h.svc.users.db.QueryRow("SELECT count(*) FROM web_sessions WHERE token_hash = ?", []byte(session.Value)).Scan(&n)
	if n != 0 {
		t.Fatal("session token stored in clear")
	}
}

func TestOIDCClientSecretAndES256(t *testing.T) {
	idp := newIdP(t)
	idp.secret = "s3cret with spaces&symbols"
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	idp.signer = signer{kid: "ec1", alg: "ES256", ec: ec}
	idp.keys = []signer{{kid: "k1", alg: "RS256", rsa: testRSAKeys(t)[0]}, idp.signer}
	h := newHub(t, idp, nil)
	if h.whoami(withCookies(h.mustSignIn(nil))).Login != "ivan" {
		t.Fatal("not signed in")
	}
}

func TestRoles(t *testing.T) {
	idp := newIdP(t)
	h := newHub(t, idp, func(c *Config) {
		c.AdminGroups = []string{"flagman-admins"}
		c.Admins = []string{"Boss@Example.com"}
	})
	// Keycloak sends group paths
	s := h.mustSignIn(map[string]any{"groups": []string{"/staff", "/flagman-admins"}})
	if w := h.whoami(withCookies(s)); w.Role != Admin {
		t.Fatalf("group member: %+v", w)
	}
	// out of the group: member again at the next sign-in, same person
	s2 := h.mustSignIn(map[string]any{"groups": []string{"/staff"}})
	w1, w2 := h.whoami(withCookies(s)), h.whoami(withCookies(s2))
	if w2.Role != Member || w1.ID != w2.ID {
		t.Fatalf("after leaving the group: %+v %+v", w1, w2)
	}
	// both sign-ins and the change of role are in the audit table
	var signIns int
	var change string
	db := h.svc.users.db
	_ = db.QueryRow("SELECT count(*) FROM audit WHERE event = 'sign_in' AND user_id = ?", w1.ID).Scan(&signIns)
	_ = db.QueryRow("SELECT details FROM audit WHERE event = 'role_changed' AND user_id = ?", w1.ID).Scan(&change)
	if signIns != 2 || !strings.Contains(change, `"from":"admin"`) || !strings.Contains(change, `"to":"member"`) {
		t.Fatalf("audit: %d sign-ins, role change %q", signIns, change)
	}
	// by a verified e-mail, without case
	s3 := h.mustSignIn(map[string]any{"sub": "sub-2", "preferred_username": "boss", "email": "boss@example.com",
		"email_verified": true})
	if w := h.whoami(withCookies(s3)); w.Role != Admin || w.Login != "boss" {
		t.Fatalf("admin by e-mail: %+v", w)
	}
	// an e-mail the provider did not verify gives nothing: people can type any address
	for _, v := range []any{false, "false", nil} {
		s := h.mustSignIn(map[string]any{"sub": "sub-4", "preferred_username": "mallory",
			"email": "boss@example.com", "email_verified": v})
		if w := h.whoami(withCookies(s)); w.Role != Member {
			t.Fatalf("unverified e-mail %v: %+v", v, w)
		}
	}
	// a groups claim of the wrong type gives no groups
	s4 := h.mustSignIn(map[string]any{"sub": "sub-3", "preferred_username": "x", "groups": 7})
	if w := h.whoami(withCookies(s4)); w.Role != Member {
		t.Fatalf("bad groups claim: %+v", w)
	}
}

func TestLogins(t *testing.T) {
	idp := newIdP(t)
	h := newHub(t, idp, nil)
	a := h.whoami(withCookies(h.mustSignIn(map[string]any{"sub": "a", "preferred_username": "Ivan"})))
	b := h.whoami(withCookies(h.mustSignIn(map[string]any{"sub": "b", "preferred_username": "ivan"})))
	if a.Login != "ivan" || b.Login != "ivan2" || a.ID == b.ID {
		t.Fatalf("logins: %+v %+v", a, b)
	}
	// the login is kept when the IdP user name changes; the name follows the IdP
	a2 := h.whoami(withCookies(h.mustSignIn(map[string]any{"sub": "a", "preferred_username": "ivan.p", "name": "I. P."})))
	if a2.ID != a.ID || a2.Login != "ivan" || a2.Name != "I. P." {
		t.Fatalf("after rename: %+v", a2)
	}
	// no user name: the e-mail's local part; nothing usable: "user"
	c := h.whoami(withCookies(h.mustSignIn(map[string]any{"sub": "c", "preferred_username": nil, "email": "Maria.I@corp.example"})))
	d := h.whoami(withCookies(h.mustSignIn(map[string]any{"sub": "d", "preferred_username": "\u0418\u0432\u0430\u043d", "email": nil,
		"name": "Ivan\u202e evil\x07"})))
	if c.Login != "maria.i" || d.Login != "user" || d.Name != "Ivan evil" {
		t.Fatalf("derived logins: %+v %+v", c, d)
	}
}

func TestOIDCRefusals(t *testing.T) {
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	cases := []struct {
		name   string
		claims map[string]any
		setup  func(idp *fakeIdP)
	}{
		{"wrong nonce", map[string]any{"nonce": "other"}, nil},
		{"no nonce", map[string]any{"nonce": nil}, nil},
		{"other audience", map[string]any{"aud": "someone-else"}, nil},
		{"audience list without azp", map[string]any{"aud": []string{"flagman-hub", "other"}}, nil},
		{"azp of another client", map[string]any{"azp": "other"}, nil},
		{"other issuer", map[string]any{"iss": "https://evil.example"}, nil},
		{"expired", map[string]any{"exp": time.Now().Add(-10 * time.Minute).Unix()}, nil},
		{"no expiry", map[string]any{"exp": nil}, nil},
		{"issued in the future", map[string]any{"iat": time.Now().Add(time.Hour).Unix()}, nil},
		{"no subject", map[string]any{"sub": nil}, nil},
		{"unsigned", nil, func(idp *fakeIdP) {
			idp.tokenFor = func(c map[string]any) string {
				hb, _ := json.Marshal(map[string]string{"alg": "none"})
				pb, _ := json.Marshal(c)
				return b64(hb) + "." + b64(pb) + "."
			}
		}},
		{"HMAC with the public key", nil, func(idp *fakeIdP) {
			idp.tokenFor = func(c map[string]any) string {
				t := idp.signer.sign(idp.t, nil, c)
				parts := strings.Split(t, ".")
				hb, _ := json.Marshal(map[string]string{"alg": "HS256", "kid": "k1"})
				return b64(hb) + "." + parts[1] + "." + parts[2]
			}
		}},
		{"signed by an unknown key", nil, func(idp *fakeIdP) {
			idp.signer = signer{kid: "k1", alg: "RS256", rsa: other}
		}},
		{"payload changed after signing", nil, func(idp *fakeIdP) {
			idp.tokenFor = func(c map[string]any) string {
				t := idp.signer.sign(idp.t, nil, c)
				c["sub"] = "someone-else"
				pb, _ := json.Marshal(c)
				parts := strings.Split(t, ".")
				return parts[0] + "." + b64(pb) + "." + parts[2]
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idp := newIdP(t)
			if tc.setup != nil {
				tc.setup(idp)
			}
			h := newHub(t, idp, nil)
			c, rec := h.signIn(tc.claims)
			if c != nil || rec.Code < 400 {
				t.Fatalf("signed in: %d %s", rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), `class="error"`) {
				t.Fatalf("no error on the page: %s", rec.Body)
			}
		})
	}
}

func TestCallbackState(t *testing.T) {
	idp := newIdP(t)
	h := newHub(t, idp, nil)
	sc, q := h.start("/")
	code := h.approve(q, nil)
	cb := "/auth/callback?code=" + code + "&state=" + q.Get("state")

	// another browser: no sign-in cookie, or another one
	if rec := h.do("GET", cb, ""); rec.Code != http.StatusBadRequest || cookie(rec, "__Host-flagman_session") != nil {
		t.Fatalf("callback without the cookie: %d", rec.Code)
	}
	// a forged or changed sign-in cookie
	// change a character in the middle: the last one of base64 may carry only unused bits,
	// and a fixed replacement may equal what was there
	mid := len(sc.Value) / 2
	swap := map[bool]string{true: "B", false: "A"}[sc.Value[mid] == 'A']
	forged := &http.Cookie{Name: sc.Name, Value: sc.Value[:mid] + swap + sc.Value[mid+1:]}
	if rec := h.do("GET", cb, "", withCookies(forged)); rec.Code != http.StatusBadRequest {
		t.Fatalf("forged cookie: %d", rec.Code)
	}
	// the cookie of another sign-in of the same browser
	sc2, _ := h.start("/")
	if rec := h.do("GET", cb, "", withCookies(sc2)); rec.Code != http.StatusBadRequest {
		t.Fatalf("cookie of another sign-in: %d", rec.Code)
	}
	// the right one works once; replaying the callback finds the code used up at the IdP
	if rec := h.do("GET", cb, "", withCookies(sc)); rec.Code != http.StatusSeeOther {
		t.Fatalf("callback: %d %s", rec.Code, rec.Body)
	}
	if rec := h.do("GET", cb, "", withCookies(sc)); cookie(rec, "__Host-flagman_session") != nil {
		t.Fatalf("replayed callback signed in: %d", rec.Code)
	}

	// too slow
	sc, q = h.start("/")
	code = h.approve(q, nil)
	h.clock.add(signInTimeout + time.Second)
	rec := h.do("GET", "/auth/callback?code="+code+"&state="+q.Get("state"), "", withCookies(sc))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "too long") {
		t.Fatalf("late callback: %d %s", rec.Code, rec.Body)
	}

	// the IdP refused
	sc, q = h.start("/")
	rec = h.do("GET", "/auth/callback?error=access_denied&state="+q.Get("state"), "", withCookies(sc))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "access_denied") {
		t.Fatalf("IdP error: %d %s", rec.Code, rec.Body)
	}

	// the IdP does not know the code (or PKCE fails there)
	sc, q = h.start("/")
	rec = h.do("GET", "/auth/callback?code=forged&state="+q.Get("state"), "", withCookies(sc))
	if rec.Code != http.StatusBadGateway || cookie(rec, "__Host-flagman_session") != nil {
		t.Fatalf("forged code: %d", rec.Code)
	}
}

func TestPKCEVerifierMatters(t *testing.T) {
	idp := newIdP(t)
	h := newHub(t, idp, nil)
	sc, q := h.start("/")
	q.Set("code_challenge", pkceChallenge("not the verifier"))
	code := h.approve(q, nil)
	rec := h.do("GET", "/auth/callback?code="+code+"&state="+q.Get("state"), "", withCookies(sc))
	if cookie(rec, "__Host-flagman_session") != nil {
		t.Fatal("signed in although the verifier does not match the challenge")
	}
}

func TestKeyRotation(t *testing.T) {
	idp := newIdP(t)
	h := newHub(t, idp, nil)
	h.mustSignIn(nil)
	k := testRSAKeys(t)
	idp.mu.Lock()
	idp.signer = signer{kid: "k2", alg: "RS256", rsa: k[1]}
	idp.keys = []signer{idp.signer}
	idp.mu.Unlock()
	h.clock.add(keysMinReload + time.Second)
	h.mustSignIn(nil)
	if idp.jwksHits != 2 {
		t.Fatalf("JWKS fetched %d times", idp.jwksHits)
	}
	// an unknown kid does not make the hub fetch the keys on every try
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	idp.mu.Lock()
	idp.signer = signer{kid: "k3", alg: "RS256", rsa: other}
	idp.mu.Unlock()
	for i := 0; i < 3; i++ {
		if c, _ := h.signIn(nil); c != nil {
			t.Fatal("signed in with an unpublished key")
		}
	}
	if idp.jwksHits != 2 {
		t.Fatalf("JWKS fetched %d times for unknown keys", idp.jwksHits)
	}
}

func TestIssuerMismatch(t *testing.T) {
	idp := newIdP(t)
	idp.issuer = "https://sso.example/realms/main"
	h := newHub(t, idp, func(c *Config) { c.OIDC.Issuer = idp.srv.URL })
	rec := h.do("GET", "/auth/oidc", "")
	if rec.Code != http.StatusBadGateway || cookie(rec, "__Host-flagman_signin") != nil {
		t.Fatalf("metadata with another issuer: %d", rec.Code)
	}
	at := h.svc.oidc.metaErrAt
	if at.IsZero() || h.do("GET", "/auth/oidc", "").Code != http.StatusBadGateway || h.svc.oidc.metaErrAt != at {
		t.Fatal("a wrong issuer is not backed off")
	}
}

func TestSessions(t *testing.T) {
	idp := newIdP(t)
	h := newHub(t, idp, nil)
	s := h.mustSignIn(nil)

	// a bearer token decides alone; without the token checker (#58) it is anonymous
	if w := h.whoami(withCookies(s), withHeader("Authorization", "Bearer fmh_at_x")); w.Kind != Anonymous {
		t.Fatalf("bad bearer with a cookie: %+v", w)
	}
	h.svc.Bearer = func(_ context.Context, tok string) (User, bool, error) {
		return User{ID: "u_t", Login: "tok", Role: Admin}, tok == "good", nil
	}
	if w := h.whoami(withHeader("Authorization", "Bearer good")); w.Kind != Bearer || w.Via != "token" {
		t.Fatalf("good bearer: %+v", w)
	}

	// changes from the web need the hub's Origin; reading does not
	if rec := h.do("POST", "/whoami", "", withCookies(s)); rec.Code != http.StatusForbidden {
		t.Fatalf("POST without Origin: %d", rec.Code)
	}
	if rec := h.do("POST", "/whoami", "", withCookies(s), withHeader("Origin", "https://evil.example")); rec.Code != http.StatusForbidden {
		t.Fatalf("POST from another origin: %d", rec.Code)
	}
	if rec := h.do("POST", "/whoami", "", withCookies(s), withHeader("Origin", base)); rec.Code != http.StatusOK {
		t.Fatalf("POST from the hub: %d", rec.Code)
	}
	// a browser that sends Origin "null" or none (strict privacy, #98): Sec-Fetch-Site decides
	for _, c := range []struct {
		origin, site string
		want         int
	}{
		{"null", "same-origin", http.StatusOK},
		{"", "same-origin", http.StatusOK},
		{"null", "cross-site", http.StatusForbidden},
		{"null", "same-site", http.StatusForbidden},
		{"null", "none", http.StatusForbidden},
		{"null", "", http.StatusForbidden},
		{"", "cross-site", http.StatusForbidden},
		{"", "", http.StatusForbidden},
		{"null", "Same-Origin", http.StatusForbidden}, // browsers send it lower-case; match exactly
		// an Origin that is there decides alone, whatever Sec-Fetch-Site says
		{"https://evil.example", "same-origin", http.StatusForbidden},
	} {
		opts := []reqOpt{withCookies(s)}
		if c.origin != "" {
			opts = append(opts, withHeader("Origin", c.origin))
		}
		if c.site != "" {
			opts = append(opts, withHeader("Sec-Fetch-Site", c.site))
		}
		if rec := h.do("POST", "/whoami", "", opts...); rec.Code != c.want {
			t.Fatalf("POST with Origin %q and Sec-Fetch-Site %q: %d, want %d", c.origin, c.site, rec.Code, c.want)
		}
	}
	if rec := h.do("POST", "/api/v1/x", "", withCookies(s)); rec.Code != http.StatusForbidden ||
		!strings.Contains(rec.Body.String(), `"bad_origin"`) {
		t.Fatalf("API POST without Origin: %d %s", rec.Code, rec.Body)
	}
	// bearer and anonymous requests are not checked
	if rec := h.do("POST", "/whoami", "", withHeader("Authorization", "Bearer good")); rec.Code != http.StatusOK {
		t.Fatalf("bearer POST: %d", rec.Code)
	}

	// sign-out needs the Origin too, then the cookie is worthless
	if rec := h.do("POST", "/auth/signout", "", withCookies(s)); rec.Code != http.StatusForbidden {
		t.Fatalf("sign-out without Origin: %d", rec.Code)
	}
	if rec := h.do("POST", "/auth/signout", "", withCookies(s), withHeader("Origin", "null"),
		withHeader("Sec-Fetch-Site", "cross-site")); rec.Code != http.StatusForbidden {
		t.Fatalf("sign-out from another site with Origin null: %d", rec.Code)
	}
	rec := h.do("POST", "/auth/signout", "", withCookies(s), withHeader("Origin", base))
	if rec.Code != http.StatusSeeOther || cookie(rec, "__Host-flagman_session") == nil ||
		cookie(rec, "__Host-flagman_session").MaxAge >= 0 {
		t.Fatalf("sign-out: %d", rec.Code)
	}
	if w := h.whoami(withCookies(s)); w.Kind != Anonymous {
		t.Fatalf("after sign-out: %+v", w)
	}

	// a new sign-in in the same browser ends its old session
	s1 := h.mustSignIn(nil)
	sc, q := h.start("/")
	code := h.approve(q, nil)
	rec = h.do("GET", "/auth/callback?code="+code+"&state="+q.Get("state"), "", withCookies(sc, s1))
	if cookie(rec, "__Host-flagman_session") == nil || h.whoami(withCookies(s1)).Kind != Anonymous {
		t.Fatal("the old session survived a new sign-in")
	}

	// sessions end after their time
	s = h.mustSignIn(nil)
	h.clock.add(DefaultSessionTTL + time.Second)
	if w := h.whoami(withCookies(s)); w.Kind != Anonymous {
		t.Fatalf("expired session: %+v", w)
	}
}

func TestPlainHTTPCookies(t *testing.T) {
	idp := newIdP(t)
	h := newHub(t, idp, func(c *Config) { c.BaseURL = "http://127.0.0.1:8080" })
	rec := h.do("GET", "/auth/oidc", "")
	c := cookie(rec, "flagman_signin")
	if c == nil || c.Secure {
		t.Fatalf("sign-in cookie on http: %+v", rec.Result().Cookies())
	}
	if h.svc.origin != "http://127.0.0.1:8080" {
		t.Fatal(h.svc.origin)
	}
}

func TestTrustedProxy(t *testing.T) {
	h := newHub(t, nil, func(c *Config) {
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24"), netip.MustParsePrefix("::1/128")}
		c.AdminGroups = []string{"ops"}
	})
	headers := []reqOpt{
		withHeader("X-Forwarded-User", "8f1c-uuid"),
		withHeader("X-Forwarded-Preferred-Username", "maria"),
		withHeader("X-Forwarded-Email", "maria@example.com"),
		withHeader("X-Forwarded-Groups", "dev,ops"),
	}
	w := h.whoami(append(headers, from("10.0.0.7:5000"))...)
	if w.Kind != Web || w.Via != "proxy" || w.Login != "maria" || w.Role != Admin {
		t.Fatalf("from the proxy: %+v", w)
	}
	if w2 := h.whoami(append(headers, from("[::1]:5000"))...); w2.ID != w.ID {
		t.Fatalf("same person over IPv6: %+v", w2)
	}
	// anyone else sending the headers is nobody
	if w := h.whoami(append(headers, from("10.0.1.7:5000"))...); w.Kind != Anonymous {
		t.Fatalf("headers from outside: %+v", w)
	}
	// the proxy without a user header: anonymous
	if w := h.whoami(from("10.0.0.7:5000")); w.Kind != Anonymous {
		t.Fatalf("proxy without user: %+v", w)
	}
	// a web request from the proxy is checked for Origin
	if rec := h.do("POST", "/whoami", "", append(headers, from("10.0.0.7:5000"))...); rec.Code != http.StatusForbidden {
		t.Fatalf("proxy POST without Origin: %d", rec.Code)
	}
	// only the user header: the login comes from it
	w = h.whoami(withHeader("X-Forwarded-User", "Petr@Example.com"), from("10.0.0.7:1"))
	if w.Login != "petr" || w.Role != Member {
		t.Fatalf("user header only: %+v", w)
	}
}

func TestEmergencyAdmin(t *testing.T) {
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const pw = "correct horse battery staple"
	h := newHubOn(t, st, nil, func(c *Config) { c.EmergencyPassword = pw })
	origin := withHeader("Origin", base)
	form := func(p string) string { return url.Values{"password": {p}, "next": {"/g/x"}}.Encode() }

	if !strings.Contains(h.do("GET", "/signin", "").Body.String(), `name="password"`) {
		t.Fatal("no password form")
	}
	if rec := h.do("POST", "/auth/emergency", form(pw)); rec.Code != http.StatusForbidden {
		t.Fatalf("without Origin: %d", rec.Code)
	}
	// login CSRF from another site whose browser sends Origin null
	if rec := h.do("POST", "/auth/emergency", form(pw), withHeader("Origin", "null"),
		withHeader("Sec-Fetch-Site", "cross-site")); rec.Code != http.StatusForbidden || cookie(rec, "__Host-flagman_session") != nil {
		t.Fatalf("Origin null from another site: %d", rec.Code)
	}
	if rec := h.do("POST", "/auth/emergency", form("wrong"), origin); rec.Code != http.StatusForbidden ||
		cookie(rec, "__Host-flagman_session") != nil {
		t.Fatalf("wrong password: %d", rec.Code)
	}
	rec := h.do("POST", "/auth/emergency", form(pw), origin)
	s := cookie(rec, "__Host-flagman_session")
	if rec.Code != http.StatusSeeOther || s == nil || rec.Header().Get("Location") != "/g/x" {
		t.Fatalf("right password: %d %s", rec.Code, rec.Body)
	}
	if w := h.whoami(withCookies(s)); w.Role != Admin || w.Login != "admin" {
		t.Fatalf("emergency admin: %+v", w)
	}

	// four more wrong passwords lock this address, even for the right one, but not others
	for i := 0; i < maxFailures-1; i++ {
		h.do("POST", "/auth/emergency", form("wrong"), origin)
	}
	if rec := h.do("POST", "/auth/emergency", form(pw), origin); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("locked: %d", rec.Code)
	}
	if rec := h.do("POST", "/auth/emergency", form(pw), origin, from("198.51.100.9:1")); rec.Code != http.StatusSeeOther {
		t.Fatalf("another address: %d", rec.Code)
	}
	// the page after a wrong password keeps the return path
	if body := h.do("POST", "/auth/emergency", form("wrong"), origin, from("198.51.100.9:1")).Body.String(); !strings.Contains(body, `value="/g/x"`) {
		t.Fatalf("next lost: %s", body)
	}
	// many addresses together lock it for everyone
	for i := 0; h.do("POST", "/auth/emergency", form("wrong"), origin, from(netip.AddrFrom4([4]byte{10, 9, byte(i / 250), byte(i % 250)}).String()+":1")).Code != http.StatusTooManyRequests; i++ {
		if i > maxAllFailures {
			t.Fatal("no global lock")
		}
	}
	if rec := h.do("POST", "/auth/emergency", form(pw), origin, from("203.0.113.1:1")); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("global lock: %d", rec.Code)
	}
	h.clock.add(failureWindow + time.Second)
	if rec := h.do("POST", "/auth/emergency", form(pw), origin); rec.Code != http.StatusSeeOther {
		t.Fatalf("after the lock: %d", rec.Code)
	}

	// a restart ends the emergency sessions (a changed password must not keep them)
	h2 := newHubOn(t, st, nil, func(c *Config) { c.EmergencyPassword = pw })
	s = cookie(h2.do("POST", "/auth/emergency", form(pw), origin), "__Host-flagman_session")
	h3 := newHubOn(t, st, nil, func(c *Config) { c.EmergencyPassword = pw + "!" })
	if w := h3.whoami(withCookies(s)); w.Kind != Anonymous {
		t.Fatalf("session after the password changed: %+v", w)
	}
	s = cookie(h3.do("POST", "/auth/emergency", form(pw+"!"), origin), "__Host-flagman_session")

	// switched off: the form is gone and the old session no longer works
	off := newHubOn(t, st, nil, nil)
	if w := off.whoami(withCookies(s)); w.Kind != Anonymous {
		t.Fatalf("emergency session after switching off: %+v", w)
	}
	if rec := off.do("POST", "/auth/emergency", form(pw), origin); rec.Code != http.StatusNotFound {
		t.Fatalf("emergency sign-in when off: %d", rec.Code)
	}
	var n int
	st.DB.QueryRow("SELECT count(*) FROM web_sessions").Scan(&n)
	if n != 0 {
		t.Fatalf("%d emergency sessions left", n)
	}
}

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"":                              "/",
		"/g/abc":                        "/g/abc",
		"/g/abc?x=1#y":                  "/g/abc?x=1#y",
		"//evil.example":                "/",
		"/\\evil.example":               "/",
		"https://evil.example/":         "/",
		"g/abc":                         "/",
		"/auth/oidc":                    "/",
		"/signin":                       "/",
		"/signin?next=/":                "/",
		"/a b":                          "/",
		"/a\nb":                         "/",
		"/%2F%2Fevil.example":           "/%2F%2Fevil.example",
		"/" + strings.Repeat("a", 3000): "/",
	} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMakeLogin(t *testing.T) {
	for _, c := range []struct{ user, email, want string }{
		{"ivan", "", "ivan"},
		{"Ivan.Petrov", "", "ivan.petrov"},
		{"", "maria@example.com", "maria"},
		{"maria@example.com", "", "maria"},
		{"__x__", "", "x"},
		{"-", "", "user"},
		{"DOMAIN\\ivan", "", "domainivan"},
		{strings.Repeat("a", 50), "", strings.Repeat("a", 32)},
	} {
		if got := makeLogin(c.user, c.email); got != c.want {
			t.Errorf("makeLogin(%q, %q) = %q, want %q", c.user, c.email, got, c.want)
		}
	}
}

func TestNoSignInConfigured(t *testing.T) {
	h := newHub(t, nil, func(c *Config) { c.BaseURL = "" })
	page := h.do("GET", "/signin", "").Body.String()
	if !strings.Contains(page, "not set up") {
		t.Fatalf("page: %s", page)
	}
	if rec := h.do("GET", "/auth/oidc", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("/auth/oidc: %d", rec.Code)
	}
	if _, err := New(context.Background(), nil, Config{EmergencyPassword: strings.Repeat("x", 20)}); err == nil {
		t.Fatal("web sign-in without a base URL accepted")
	}
}

func TestSignInPageEscapes(t *testing.T) {
	h := newHub(t, newIdP(t), nil)
	page := h.do("GET", `/signin?next=/g/"><script>`, "").Body.String()
	if strings.Contains(page, "<script>") {
		t.Fatalf("next not escaped: %s", page)
	}
}

func TestIdPDownBackOff(t *testing.T) {
	idp := newIdP(t)
	h := newHub(t, idp, nil)
	idp.srv.Close()
	for i := 0; i < 3; i++ {
		if rec := h.do("GET", "/auth/oidc", ""); rec.Code != http.StatusBadGateway {
			t.Fatalf("IdP down: %d", rec.Code)
		}
	}
	if h.svc.oidc.metaErr == nil {
		t.Fatal("failure not remembered")
	}
	at := h.svc.oidc.metaErrAt
	h.do("GET", "/auth/oidc", "")
	if h.svc.oidc.metaErrAt != at {
		t.Fatal("the hub asked the provider again within the back-off")
	}
	h.clock.add(retryAfterFailure + time.Second)
	h.do("GET", "/auth/oidc", "")
	if !h.svc.oidc.metaErrAt.After(at) {
		t.Fatal("the hub did not try again after the back-off")
	}
}
