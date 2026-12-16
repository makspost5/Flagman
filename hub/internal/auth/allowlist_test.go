package auth

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/store"
)

func TestAllowedRule(t *testing.T) {
	list := access{
		Admins:         []string{"boss", "Chief@Example.com"},
		AdminGroups:    []string{"/ops"},
		AllowedEmails:  []string{"ivan@example.com", "maria@example.org"},
		AllowedDomains: []string{"corp.example"},
	}
	const kc, google = "https://sso.example/realms/main", "https://accounts.google.com"
	for _, c := range []struct {
		name   string
		a      access
		issuer string
		f      facts
		want   bool
	}{
		{"list off: anyone", access{}, kc, facts{}, true},
		{"list off: admins setting alone does not turn it on", access{Admins: []string{"boss"}}, kc, facts{Names: []string{"x"}}, true},
		{"listed e-mail", list, kc, facts{Email: "ivan@example.com"}, true},
		{"listed e-mail, other case and spaces", list, kc, facts{Email: " Maria@Example.ORG "}, true},
		{"e-mail not listed", list, kc, facts{Email: "petr@example.com"}, false},
		{"domain", list, kc, facts{Email: "anna@corp.example"}, true},
		{"domain, other case", list, kc, facts{Email: "anna@CORP.example"}, true},
		{"subdomain is not the domain", list, kc, facts{Email: "anna@dev.corp.example"}, false},
		{"domain as a suffix of another", list, kc, facts{Email: "anna@evilcorp.example"}, false},
		{"no e-mail (unverified)", list, kc, facts{Names: []string{"ivan"}}, false},
		{"a user name that looks like a listed e-mail", list, kc, facts{Names: []string{"ivan@example.com"}}, false},
		{"admin by user name alone is not let in", list, kc, facts{Names: []string{"Boss"}}, false},
		{"admin by user name with a listed e-mail", list, kc, facts{Names: []string{"boss"}, Email: "ivan@example.com"}, true},
		{"admin by verified e-mail", list, kc, facts{Email: "chief@example.com"}, true},
		{"a user name equal to an admin e-mail", list, kc, facts{Names: []string{"chief@example.com"}}, false},
		{"admin by group path", list, kc, facts{Groups: []string{"ops"}}, true},
		{"other group", list, kc, facts{Groups: []string{"dev"}}, false},
		{"broken e-mail", list, kc, facts{Email: "@corp.example"}, false},
		{"e-mail without domain", list, kc, facts{Email: "anna@"}, false},
		{"two @", list, kc, facts{Email: "x@ivan@example.com"}, false},
		{"non-ASCII e-mail", list, kc, facts{Email: "\u0130van@example.com"}, false},
		{"non-ASCII lookalike of a listed domain", list, kc, facts{Email: "anna@corp.exampl\u0435"}, false},
		// Google: a domain matches the Workspace domain (hd), not the e-mail's domain
		{"Google, Workspace account of the domain", list, google, facts{Email: "anna@corp.example", HD: "corp.example"}, true},
		{"Google, personal account with a company address", list, google, facts{Email: "anna@corp.example"}, false},
		{"Google, account of another Workspace", list, google, facts{Email: "anna@corp.example", HD: "other.example"}, false},
		{"Google, Workspace without a verified e-mail", list, google, facts{HD: "corp.example"}, false},
		{"Google, listed e-mail needs no hd", list, google + "/", facts{Email: "maria@example.org"}, true},
		{"hd counts only with Google", list, kc, facts{Email: "anna@other.example", HD: "corp.example"}, false},
	} {
		if got := c.a.allowed(c.issuer, c.f); got != c.want {
			t.Errorf("%s: allowed = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRoleRule(t *testing.T) {
	a := access{Admins: []string{"boss", "Chief@Example.com"}, AdminGroups: []string{"/ops"}}
	for _, c := range []struct {
		name string
		f    facts
		want Role
	}{
		{"by user name", facts{Names: []string{"Boss"}}, Admin},
		{"by verified e-mail", facts{Email: "chief@example.com"}, Admin},
		{"an @ entry never matches a user name", facts{Names: []string{"chief@example.com"}}, Member},
		{"a name entry never matches an e-mail", facts{Email: "boss"}, Member},
		{"by group", facts{Groups: []string{"ops"}}, Admin},
		{"nobody", facts{Names: []string{"x"}, Email: "x@example.com"}, Member},
	} {
		if got := a.role(c.f); got != c.want {
			t.Errorf("%s: role = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPublicIssuer(t *testing.T) {
	for issuer, want := range map[string]bool{
		"https://accounts.google.com":  true,
		"https://accounts.google.com/": true,
		"https://Accounts.Google.com":  true,
		"https://gitlab.com":           true,
		"https://login.microsoftonline.com/9188040d-6c67-4c5b-b112-36a304b66dad/v2.0": true,
		"https://login.microsoftonline.com/0b1e2c3d-company-tenant/v2.0":              false,
		"https://gitlab.example.com":      false,
		"https://sso.example/realms/main": false,
		"http://localhost:8180/realms/t":  false,
	} {
		if publicIssuer(issuer) != want {
			t.Errorf("publicIssuer(%q) = %v", issuer, !want)
		}
	}
}

// A public identity provider without an allowlist: the hub does not start.
func TestPublicIssuerFailsClosed(t *testing.T) {
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	start := func(issuer string, emails, domains []string) error {
		_, err := New(context.Background(), st.DB, Config{BaseURL: base,
			OIDC:          &OIDCConfig{Issuer: issuer, ClientID: "c", Scopes: []string{"openid"}},
			AllowedEmails: emails, AllowedDomains: domains})
		return err
	}
	for _, issuer := range publicIssuers {
		err := start(issuer, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "FLAGMAN_HUB_ALLOWED_EMAILS") ||
			!strings.Contains(err.Error(), "FLAGMAN_HUB_ALLOWED_DOMAINS") || !strings.Contains(err.Error(), issuer) {
			t.Errorf("%s without a list: %v", issuer, err)
		}
		if err := start(issuer, []string{"ivan@example.org"}, nil); err != nil {
			t.Errorf("%s with e-mails: %v", issuer, err)
		}
		if err := start(issuer, nil, []string{"corp.example"}); err != nil {
			t.Errorf("%s with domains: %v", issuer, err)
		}
	}
	// a company's identity provider without a list: as before
	if err := start("https://sso.example/realms/main", nil, nil); err != nil {
		t.Fatalf("company IdP: %v", err)
	}
}

// syncLog is a log buffer that the hub may write from several goroutines.
type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *syncLog) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func withList(logs *syncLog) func(*Config) {
	return func(c *Config) {
		c.AllowedEmails = []string{"ivan@example.com"}
		c.AllowedDomains = []string{"corp.example"}
		c.Admins = []string{"boss", "chief@example.net"}
		c.AdminGroups = []string{"ops"}
		if logs != nil {
			c.Log = slog.New(slog.NewJSONHandler(logs, nil))
		}
	}
}

func (h *hub) count(query string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.svc.users.db.QueryRow(query, args...).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

// refused checks the answer to a sign-in the allowlist turned away: 403, the hub's page with
// the refusal and nothing about the list, no session.
func refused(t *testing.T, rec interface {
	Result() *http.Response
}, body string, code int, session *http.Cookie) {
	t.Helper()
	if code != http.StatusForbidden || (session != nil && session.MaxAge >= 0) ||
		!strings.Contains(body, "not allowed to sign in to this hub") || !strings.Contains(body, `href="/hub.css"`) ||
		!strings.Contains(body, `data-ru="`+notAllowedRu+`"`) ||
		strings.Contains(body, "example.com") || strings.Contains(body, "corp.example") {
		t.Fatalf("refusal: %d %v\n%s", code, session, body)
	}
}

func TestAllowlistOIDC(t *testing.T) {
	idp := newIdP(t)
	logs := &syncLog{}
	h := newHub(t, idp, withList(logs))

	allowed := []map[string]any{
		{"sub": "a1", "email": "ivan@example.com", "email_verified": true},
		{"sub": "a2", "preferred_username": "anna", "email": "Anna@Corp.Example", "email_verified": "true"},
		{"sub": "a3", "preferred_username": "c", "email": "Chief@Example.net", "email_verified": true}, // admin by e-mail
		{"sub": "a4", "preferred_username": "olga", "email": nil, "groups": []string{"/ops"}},          // admin by group
	}
	for _, c := range allowed {
		if w := h.whoami(withCookies(h.mustSignIn(c))); w.Kind != Web {
			t.Fatalf("%v: %+v", c, w)
		}
	}
	notAllowed := []map[string]any{
		{"sub": "r1", "email": "ivan@example.com"},                                           // not verified
		{"sub": "r2", "email": "ivan@example.com", "email_verified": false},                  // not verified
		{"sub": "r3", "email": "petr@example.com", "email_verified": true},                   // not listed
		{"sub": "r4", "email": "anna@dev.corp.example", "email_verified": true},              // a subdomain
		{"sub": "r5", "preferred_username": "ivan@example.com", "email": nil},                // a name is not an e-mail
		{"sub": "r6", "preferred_username": "x", "email": nil, "groups": []string{"/staff"}}, // another group
		{"sub": "r7", "preferred_username": "boss", "email": nil},                            // admin by user name only
		{"sub": "r8", "preferred_username": "chief@example.net", "email": nil},               // a name equal to an admin e-mail
		{"sub": "r9", "preferred_username": "x", "email": "chief@example.net"},               // an admin e-mail, not verified
	}
	for _, c := range notAllowed {
		session, rec := h.signIn(c)
		refused(t, rec, rec.Body.String(), rec.Code, session)
		// nobody new on the hub
		if n := h.count("SELECT count(*) FROM users WHERE subject = ?", c["sub"]); n != 0 {
			t.Fatalf("%v: a user row was added", c)
		}
	}
	// the refusals are in the audit, with the e-mail and the client address, without a user
	if n := h.count("SELECT count(*) FROM audit WHERE event = 'sign_in_refused' AND user_id IS NULL"); n != len(notAllowed) {
		t.Fatalf("%d refusals in the audit table", n)
	}
	out := logs.String()
	// an e-mail the IdP did not verify is logged by its domain only
	if strings.Contains(out, `"email":"ivan@example.com"`) || !strings.Contains(out, `"email":"@example.com"`) {
		t.Fatalf("unverified e-mail in the log:\n%s", out)
	}
	if n := h.count(`SELECT count(*) FROM audit WHERE details LIKE '%ivan@example.com%' OR details LIKE '%chief@example.net%'`); n != 0 {
		t.Fatalf("unverified e-mails in the audit table: %d", n)
	}
	// admin by user name gets the role, but only once the list lets them in
	if w := h.whoami(withCookies(h.mustSignIn(map[string]any{"sub": "a5", "preferred_username": "boss",
		"email": "boss@corp.example", "email_verified": true}))); w.Role != Admin {
		t.Fatalf("admin by name on the list: %+v", w)
	}
	if !strings.Contains(out, `"event":"sign_in_refused"`) || !strings.Contains(out, `"email":"petr@example.com"`) ||
		!strings.Contains(out, `"remote":"192.0.2.1"`) || !strings.Contains(out, `"email_verified":false`) {
		t.Fatalf("log:\n%s", out)
	}

	// someone the hub knows, with sign-ins from a hub without the list on the same database:
	// kept, but their sign-ins end
	st := &store.Store{DB: h.svc.users.db}
	listed := newHubOn(t, st, idp, withList(nil))
	open := newHubOn(t, st, idp, nil)
	petr := map[string]any{"sub": "p1", "preferred_username": "petr", "email": "petr@example.com", "email_verified": true}
	s := open.mustSignIn(petr)
	g := open.signInFm(s)
	session, rec := listed.signIn(petr)
	refused(t, rec, rec.Body.String(), rec.Code, session)
	if w := listed.whoami(withCookies(s)); w.Kind != Anonymous {
		t.Fatalf("old session after a refused sign-in: %+v", w)
	}
	if w := listed.whoami(bearer(g.AccessToken)); w.Kind != Anonymous {
		t.Fatalf("fm token after a refused sign-in: %+v", w)
	}
	if rec, _ := listed.refreshWith(g.RefreshToken); errCode(t, rec) != "invalid_grant" {
		t.Fatalf("refresh after a refused sign-in: %s", rec.Body)
	}
	if n := listed.count("SELECT count(*) FROM users WHERE subject = 'p1'"); n != 1 {
		t.Fatal("the known person's row is gone")
	}
	if n := listed.count(`SELECT count(*) FROM audit WHERE event = 'sign_in_refused' AND user_id IS NOT NULL
		AND details LIKE '%"sessions":1%' AND details LIKE '%"tokens":1%'`); n != 1 {
		t.Fatalf("refusal of a known person: %d records", n)
	}

	// a refused sign-in in a browser that holds a session ends it and clears the cookie
	ivan := listed.mustSignIn(allowed[0])
	sc, q := listed.start("/")
	code := listed.approve(q, notAllowed[2])
	rec = listed.do("GET", "/auth/callback?code="+code+"&state="+q.Get("state"), "", withCookies(sc, ivan))
	refused(t, rec, rec.Body.String(), rec.Code, cookie(rec, "__Host-flagman_session"))
	if c := cookie(rec, "__Host-flagman_session"); c == nil || c.MaxAge >= 0 || strings.Contains(rec.Body.String(), "Signed in as") {
		t.Fatalf("browser session after a refused sign-in: %v", c)
	}
}

// Someone the allowlist keeps out cannot sign fm in: /device needs a web session, and they get
// none; a session from before the list ended at start.
func TestAllowlistDevice(t *testing.T) {
	idp := newIdP(t)
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mallory := map[string]any{"sub": "m1", "preferred_username": "mallory", "email": "mallory@example.org", "email_verified": true}
	before := newHubOn(t, st, idp, nil).mustSignIn(mallory)

	h := newHubOn(t, st, idp, withList(nil))
	d := h.startDevice()
	session, _ := h.signIn(mallory)
	for _, c := range []*http.Cookie{session, before, nil} {
		rec := h.confirm(c, d.UserCode, "approve")
		if rec.Code == http.StatusOK {
			t.Fatalf("approve with %v: %d %s", c, rec.Code, rec.Body)
		}
	}
	if rec := h.do("GET", "/device?code="+d.UserCode, "", withCookies(before)); rec.Code != http.StatusSeeOther {
		t.Fatalf("/device with the old session: %d", rec.Code)
	}
	if rec, _ := h.poll(d.DeviceCode); errCode(t, rec) != "authorization_pending" {
		t.Fatalf("poll: %s", rec.Body)
	}
}

func TestAllowlistProxy(t *testing.T) {
	logs := &syncLog{}
	h := newHub(t, nil, func(c *Config) {
		withList(logs)(c)
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}
	})
	person := func(user, email, groups string) []reqOpt {
		return []reqOpt{from("10.0.0.7:5000"), withHeader("X-Forwarded-For", "203.0.113.9"),
			withHeader("X-Forwarded-User", user), withHeader("X-Forwarded-Preferred-Username", user),
			withHeader("X-Forwarded-Email", email), withHeader("X-Forwarded-Groups", groups)}
	}
	if w := h.whoami(person("ivan", "ivan@example.com", "")...); w.Kind != Web || w.Role != Member {
		t.Fatalf("listed: %+v", w)
	}
	// X-Forwarded-Email is taken as verified, as for FLAGMAN_HUB_ADMINS
	if w := h.whoami(person("anna", "anna@corp.example", "")...); w.Kind != Web {
		t.Fatalf("listed domain: %+v", w)
	}
	// a user header that is an e-mail, with no e-mail header, is taken as the e-mail (as for the admins)
	if w := h.whoami(withHeader("X-Forwarded-User", "ivan@example.com"), from("10.0.0.7:1")); w.Kind != Web {
		t.Fatalf("a user header that is an e-mail (taken as the e-mail, as before): %+v", w)
	}
	mallory := person("mallory", "mallory@example.org", "")
	if w := h.whoami(mallory...); w.Kind != Anonymous {
		t.Fatalf("not listed: %+v", w)
	}
	if n := h.count("SELECT count(*) FROM users WHERE subject = 'mallory'"); n != 0 {
		t.Fatal("a refused person was added")
	}
	// the sign-in page says so; graph pages send them there
	rec := h.do("GET", "/signin", "", mallory...)
	refused(t, rec, rec.Body.String(), rec.Code, nil)
	const hint = "Open it by the hub's usual address"
	if strings.Contains(rec.Body.String(), hint) || !strings.Contains(h.do("GET", "/signin", "").Body.String(), hint) {
		t.Fatal("the hint to come through the proxy is for people who did not, not for a refused one")
	}
	if rec := h.do("GET", "/device", "", mallory...); rec.Code != http.StatusSeeOther {
		t.Fatalf("/device: %d", rec.Code)
	}
	// the refusal is cached with the rest: one record a minute, not one per request
	for i := 0; i < 5; i++ {
		h.whoami(mallory...)
	}
	if n := h.count("SELECT count(*) FROM audit WHERE event = 'sign_in_refused'"); n != 1 {
		t.Fatalf("%d refusal records", n)
	}
	if !strings.Contains(logs.String(), `"remote":"203.0.113.9"`) {
		t.Fatalf("the refusal does not name the client address:\n%s", logs.String())
	}
	h.clock.add(proxyCacheTTL + time.Second)
	h.whoami(mallory...)
	if n := h.count("SELECT count(*) FROM audit WHERE event = 'sign_in_refused'"); n != 2 {
		t.Fatalf("%d refusal records after a minute", n)
	}

	// an admin by group needs no list entry; out of the group, they are out at once, and so
	// are their fm tokens
	olga := person("olga", "olga@example.org", "ops")
	if w := h.whoami(olga...); w.Kind != Web || w.Role != Admin {
		t.Fatalf("admin by group: %+v", w)
	}
	d := h.startDevice()
	approve := func(opts []reqOpt, action string) int {
		o := append([]reqOpt{withHeader("Origin", base)}, opts...)
		return h.do("POST", "/device", url.Values{"action": {action}, "code": {d.UserCode}}.Encode(), o...).Code
	}
	if approve(olga, "check") != 200 || approve(olga, "approve") != 200 {
		t.Fatal("approve through the proxy")
	}
	rec, g := h.poll(d.DeviceCode)
	if rec.Code != 200 {
		t.Fatalf("poll: %d %s", rec.Code, rec.Body)
	}
	if w := h.whoami(bearer(g.AccessToken)); w.Kind != Bearer {
		t.Fatalf("token: %+v", w)
	}
	olgaOut := person("olga", "olga@example.org", "dev")
	if w := h.whoami(olgaOut...); w.Kind != Anonymous {
		t.Fatalf("out of the group: %+v", w)
	}
	if w := h.whoami(bearer(g.AccessToken)); w.Kind != Anonymous {
		t.Fatalf("token after leaving the group: %+v", w)
	}
	// a person let in is decided again when the cached entry runs out, within a minute (the
	// list changes only with a restart; here the test changes it in place)
	ivan := person("ivan", "ivan@example.com", "")
	h.whoami(ivan...)
	h.svc.access.AllowedEmails = []string{"maria@example.com"}
	if w := h.whoami(ivan...); w.Kind != Web {
		t.Fatalf("cached: %+v", w)
	}
	h.clock.add(proxyCacheTTL + time.Second)
	if w := h.whoami(ivan...); w.Kind != Anonymous {
		t.Fatalf("after a minute: %+v", w)
	}

	// FLAGMAN_HUB_ADMINS: an entry with an @ matches only X-Forwarded-Email, never a user
	// header; an admin by user name gets in only by the list
	for name, c := range map[string]struct {
		opts []reqOpt
		kind Kind
		role Role
	}{
		"user header equal to an admin e-mail": {person("chief@example.net", "x@example.org", ""), Anonymous, ""},
		"admin by user name, not listed":       {person("boss", "boss@example.org", ""), Anonymous, ""},
		"admin by user name, listed":           {person("boss", "boss@corp.example", ""), Web, Admin},
		"admin by e-mail":                      {person("c", "Chief@example.net", ""), Web, Admin},
	} {
		if w := h.whoami(c.opts...); w.Kind != c.kind || (c.kind == Web && w.Role != c.role) {
			t.Errorf("%s: %+v", name, w)
		}
	}

	// many refused people do not push the people let in out of the cache
	h.svc.proxyMu.Lock()
	before := len(h.svc.proxyCache)
	h.svc.proxyMu.Unlock()
	for i := 0; i <= maxProxyEntries; i++ {
		h.whoami(person(fmt.Sprintf("stranger%d", i), fmt.Sprintf("s%d@example.org", i), "")...)
	}
	h.svc.proxyMu.Lock()
	cached, refusedCached := len(h.svc.proxyCache), len(h.svc.proxyRefused)
	h.svc.proxyMu.Unlock()
	if before == 0 || cached != before || refusedCached > maxProxyEntries {
		t.Fatalf("cache: %d let in, %d refused", cached, refusedCached)
	}
}

// When the list is on, the start ends the sign-ins of everyone it keeps out, decided by the
// facts of their last sign-in.
func TestAllowlistStartSweep(t *testing.T) {
	idp := newIdP(t)
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const pw = "correct horse battery staple"
	open := newHubOn(t, st, idp, func(c *Config) { c.EmergencyPassword = pw })
	type person struct {
		session *http.Cookie
		fm      granted
	}
	signIn := func(claims map[string]any) person {
		s := open.mustSignIn(claims)
		return person{s, open.signInFm(s)}
	}
	ivan := signIn(map[string]any{"sub": "i", "email": "ivan@example.com", "email_verified": true})
	boss := signIn(map[string]any{"sub": "b", "preferred_username": "b", "email": "chief@example.net", "email_verified": true})
	bossByName := signIn(map[string]any{"sub": "n", "preferred_username": "boss", "email": nil})
	olga := signIn(map[string]any{"sub": "o", "preferred_username": "olga", "groups": []string{"ops"}})
	mallory := signIn(map[string]any{"sub": "m", "preferred_username": "mallory", "email": "mallory@example.org", "email_verified": true})
	unverified := signIn(map[string]any{"sub": "u", "preferred_username": "u", "email": "ivan@example.com"})
	legacy := signIn(map[string]any{"sub": "l", "email": "anna@corp.example", "email_verified": true})
	// someone who last signed in before the hub stored the facts: it cannot tell, so they are out
	if _, err := st.DB.Exec("UPDATE users SET facts = NULL WHERE subject = 'l'"); err != nil {
		t.Fatal(err)
	}
	// a person with no sign-ins left gets no record
	open.mustSignIn(map[string]any{"sub": "gone", "preferred_username": "gone"})
	st.DB.Exec("DELETE FROM web_sessions WHERE user_id IN (SELECT id FROM users WHERE subject = 'gone')")
	// an approved device code that fm has not collected yet
	d := open.startDevice()
	if rec := open.confirm(mallory.session, d.UserCode, "approve"); rec.Code != 200 {
		t.Fatalf("approve: %d", rec.Code)
	}

	logs := &syncLog{}
	h := newHubOn(t, st, idp, func(c *Config) { withList(logs)(c); c.EmergencyPassword = pw })
	for name, p := range map[string]person{"ivan": ivan, "boss": boss, "olga": olga} {
		if w := h.whoami(withCookies(p.session)); w.Kind != Web {
			t.Errorf("%s's session: %+v", name, w)
		}
		if w := h.whoami(bearer(p.fm.AccessToken)); w.Kind != Bearer {
			t.Errorf("%s's token: %+v", name, w)
		}
	}
	for name, p := range map[string]person{"mallory": mallory, "unverified": unverified, "legacy": legacy,
		"admin by user name": bossByName} {
		if w := h.whoami(withCookies(p.session)); w.Kind != Anonymous {
			t.Errorf("%s's session: %+v", name, w)
		}
		if w := h.whoami(bearer(p.fm.AccessToken)); w.Kind != Anonymous {
			t.Errorf("%s's token: %+v", name, w)
		}
		if rec, _ := h.refreshWith(p.fm.RefreshToken); errCode(t, rec) != "invalid_grant" {
			t.Errorf("%s's refresh token: %s", name, rec.Body)
		}
	}
	if rec, _ := h.poll(d.DeviceCode); errCode(t, rec) != "invalid_grant" {
		t.Fatalf("approved device code of someone kept out: %s", rec.Body)
	}
	// one record per person whose sign-ins ended, and a log line
	if n := h.count("SELECT count(*) FROM audit WHERE event = 'access_removed'"); n != 4 {
		t.Fatalf("%d access_removed records", n)
	}
	if n := h.count(`SELECT count(*) FROM audit WHERE event = 'access_removed' AND details LIKE '%"reason":"unknown"%'
		AND user_id = (SELECT id FROM users WHERE subject = 'l')`); n != 1 {
		t.Fatal("no record for the person without facts")
	}
	if out := logs.String(); !strings.Contains(out, `"msg":"allowlist on"`) || !strings.Contains(out, `"sign_ins_ended":4`) ||
		strings.Count(out, `"event":"access_removed"`) != 4 {
		t.Fatalf("log:\n%s", out)
	}
	// the people stay on the hub; the one without facts signs in again and is let in
	if n := h.count("SELECT count(*) FROM users WHERE subject IN ('m', 'u', 'l')"); n != 3 {
		t.Fatal("people were deleted")
	}
	h.mustSignIn(map[string]any{"sub": "l", "email": "anna@corp.example", "email_verified": true})
	// the emergency admin is not affected by the list
	rec := h.do("POST", "/auth/emergency", url.Values{"password": {pw}}.Encode(), withHeader("Origin", base))
	if s := cookie(rec, "__Host-flagman_session"); s == nil || h.whoami(withCookies(s)).Role != Admin {
		t.Fatalf("emergency admin with the list on: %d", rec.Code)
	}
	// a second start finds nobody to remove
	h2 := newHubOn(t, st, idp, withList(nil))
	if n := h2.count("SELECT count(*) FROM audit WHERE event = 'access_removed'"); n != 4 {
		t.Fatalf("second start: %d records", n)
	}
}

// Google's hd claim is read from the ID token and kept with the person, for the start check.
func TestHostedDomainClaim(t *testing.T) {
	idp := newIdP(t)
	h := newHub(t, idp, nil)
	h.mustSignIn(map[string]any{"sub": "w", "email": "anna@corp.example", "email_verified": true, "hd": "corp.example"})
	h.mustSignIn(map[string]any{"sub": "p", "email": "bob@corp.example", "email_verified": true, "hd": 7})
	var w, p string
	h.svc.users.db.QueryRow("SELECT facts FROM users WHERE subject = 'w'").Scan(&w)
	h.svc.users.db.QueryRow("SELECT facts FROM users WHERE subject = 'p'").Scan(&p)
	if !strings.Contains(w, `"hd":"corp.example"`) || strings.Contains(p, `"hd"`) {
		t.Fatalf("facts: %s, %s", w, p)
	}
}

// The start check applies the Google rule too: a personal Google account with a company
// address is out when the list has the company's domain.
func TestStartCheckGoogleDomain(t *testing.T) {
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	for _, u := range []struct{ id, issuer, facts string }{
		{"u_w", googleIssuer, `{"email":"anna@corp.example","hd":"corp.example"}`},
		{"u_p", googleIssuer, `{"email":"bob@corp.example"}`},
		{"u_k", "https://sso.example/realms/main", `{"email":"carl@corp.example"}`},
	} {
		if _, err := st.DB.Exec(`INSERT INTO users (id, issuer, subject, login, role, facts, created_at, last_seen_at)
			VALUES (?, ?, ?, ?, 'member', ?, ?, ?)`, u.id, u.issuer, u.id, u.id, u.facts, store.Stamp(now), store.Stamp(now)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec(`INSERT INTO web_sessions (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
			hashToken(u.id), u.id, store.Stamp(now), store.Stamp(now.Add(time.Hour))); err != nil {
			t.Fatal(err)
		}
	}
	h := newHubOn(t, st, nil, func(c *Config) { c.AllowedDomains = []string{"corp.example"} })
	for id, want := range map[string]int{"u_w": 1, "u_p": 0, "u_k": 1} {
		if n := h.count("SELECT count(*) FROM web_sessions WHERE user_id = ?", id); n != want {
			t.Errorf("%s: %d sessions, want %d", id, n, want)
		}
	}
}

// Every start sets the role from the admins of that start, from the facts of the last sign-in.
func TestStartSetsRoles(t *testing.T) {
	idp := newIdP(t)
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	admins := func(a ...string) func(*Config) { return func(c *Config) { c.Admins = a } }
	s := newHubOn(t, st, idp, admins("boss")).mustSignIn(map[string]any{"sub": "b", "preferred_username": "boss"})
	h := newHubOn(t, st, idp, nil)
	if w := h.whoami(withCookies(s)); w.Kind != Web || w.Role != Member {
		t.Fatalf("after removing the admin: %+v", w)
	}
	h = newHubOn(t, st, idp, admins("Boss"))
	if w := h.whoami(withCookies(s)); w.Role != Admin {
		t.Fatalf("after adding the admin back: %+v", w)
	}
	if n := h.count(`SELECT count(*) FROM audit WHERE event = 'role_changed'`); n != 2 {
		t.Fatalf("%d role_changed records", n)
	}
}

// An admin named by a UPN (a user name with an @, as Entra ID and ADFS send) is no longer
// admin by that name: the start log says which entry, and that nobody is admin.
func TestStartWarnsAboutAdminsByUPN(t *testing.T) {
	idp := newIdP(t)
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	newHubOn(t, st, idp, nil).mustSignIn(map[string]any{"sub": "u", "preferred_username": "Root@Corp.Example",
		"email": "root@corp.example"}) // no email_verified, as Entra ID v2
	start := func(admins ...string) string {
		logs := &syncLog{}
		newHubOn(t, st, idp, func(c *Config) {
			c.Admins = admins
			c.Log = slog.New(slog.NewJSONHandler(logs, nil))
		})
		return logs.String()
	}
	out := start("root@corp.example", "nobody@corp.example")
	if !strings.Contains(out, `"entry":"root@corp.example"`) || strings.Contains(out, `"entry":"nobody@corp.example"`) ||
		!strings.Contains(out, "nobody known to the hub has the admin role") || strings.Contains(out, "Root@Corp.Example") {
		t.Fatalf("log:\n%s", out)
	}
	// once the IdP verifies the e-mail, the entry matches and nothing is said
	newHubOn(t, st, idp, nil).mustSignIn(map[string]any{"sub": "u", "preferred_username": "Root@Corp.Example",
		"email": "root@corp.example", "email_verified": true})
	if out := start("root@corp.example"); strings.Contains(out, `"level":"WARN"`) {
		t.Fatalf("log:\n%s", out)
	}
	// without admin settings there is nothing to warn about
	if out := start(); strings.Contains(out, `"level":"WARN"`) {
		t.Fatalf("log:\n%s", out)
	}
}

// After an upgrade the hub knows nobody's e-mail yet, so the warning comes when the person
// signs in, not only at the next start.
func TestSignInWarnsAboutAdminsByUPN(t *testing.T) {
	logs := &syncLog{}
	h := newHub(t, newIdP(t), func(c *Config) {
		c.Admins = []string{"root@corp.example", "nobody@corp.example"}
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}
		c.Log = slog.New(slog.NewJSONHandler(logs, nil))
	})
	const warned = `"entry":"root@corp.example"`
	count := func() int { return strings.Count(logs.String(), warned) }

	// OIDC: a UPN without email_verified, as Entra ID v2
	upn := map[string]any{"sub": "u", "preferred_username": "Root@Corp.Example", "email": "root@corp.example"}
	h.mustSignIn(upn)
	if n := count(); n != 1 {
		t.Fatalf("%d warnings at an OIDC sign-in:\n%s", n, logs.String())
	}
	upn["email_verified"] = true
	h.mustSignIn(upn)
	if n := count(); n != 1 {
		t.Fatalf("a verified e-mail still warns:\n%s", logs.String())
	}

	// proxy: the user name is a UPN, the e-mail is another one; once a minute, not per request
	proxied := []reqOpt{from("10.0.0.7:5000"), withHeader("X-Forwarded-User", "7"),
		withHeader("X-Forwarded-Preferred-Username", "root@corp.example"),
		withHeader("X-Forwarded-Email", "r.oot@corp.example")}
	for i := 0; i < 5; i++ {
		if w := h.whoami(proxied...); w.Kind != Web || w.Role != Member {
			t.Fatalf("proxy: %+v", w)
		}
	}
	if n := count(); n != 2 {
		t.Fatalf("%d warnings after five proxy requests, want one more:\n%s", n, logs.String())
	}
	h.clock.add(proxyCacheTTL + time.Second)
	h.whoami(proxied...)
	if n := count(); n != 3 {
		t.Fatalf("%d warnings after a minute", n)
	}
	if strings.Contains(logs.String(), `"entry":"nobody@corp.example"`) {
		t.Fatalf("an entry that matches nobody warns:\n%s", logs.String())
	}
}
