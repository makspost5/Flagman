// Package auth signs people in to the hub's web pages and tells every request who sent it.
//
// Ways to sign in (see hub/README.md, "Sign-in"):
//   - OIDC Authorization Code with PKCE against the company's identity provider;
//   - a trusted proxy (oauth2-proxy) in front of the hub that passes the person in headers,
//     believed only when the request comes from the proxy's address;
//   - the emergency admin, a password from the settings, for when SSO is not working yet.
//
// A browser that signed in through OIDC or as the emergency admin holds a session cookie.
// fm signs in with the device flow and then sends the hub's own bearer tokens (tokens.go,
// device.go).
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/makspost5/Flagman/hub/internal/api"
	"github.com/makspost5/Flagman/hub/internal/store"
)

// Config is what the sign-in needs from the hub settings.
type Config struct {
	BaseURL           string         // public URL of the hub; required for any web sign-in
	OIDC              *OIDCConfig    // nil = no OIDC
	TrustedProxies    []netip.Prefix // the sign-in proxy: user headers and X-Forwarded-For
	ReverseProxies    []netip.Prefix // other proxies in front of the hub: X-Forwarded-For only
	Admins            []string       // IdP user names or e-mails that get the admin role
	AdminGroups       []string       // groups whose members get the admin role
	AllowedEmails     []string       // verified e-mails that may sign in; with AllowedDomains empty, anyone
	AllowedDomains    []string       // e-mail domains whose verified addresses may sign in
	EmergencyPassword string         // empty = no emergency admin
	Local             *LocalConfig   // nil = not the local mode (local.go)
	SessionTTL        time.Duration
	Log               *slog.Logger
	HTTPClient        *http.Client     // for the identity provider; nil = a default with timeouts
	Now               func() time.Time // nil = time.Now
}

// DefaultSessionTTL is how long a browser stays signed in. Signing in again through SSO is
// usually one redirect, so sessions are short and an admin's demotion takes effect soon.
const DefaultSessionTTL = 12 * time.Hour

// LocalSessionTTL is how long a browser stays signed in to the local hub after its last use
// (local.go). There is no SSO to sign in again with one redirect, and the one person's role
// never changes.
const LocalSessionTTL = 90 * 24 * time.Hour

// Kind is how a request is authenticated.
type Kind int

const (
	Anonymous Kind = iota
	Web            // session cookie or trusted proxy
	Bearer         // fm's access token
)

// Identity is who sent a request.
type Identity struct {
	Kind Kind
	User User   // zero for Anonymous
	Via  string // "session", "proxy" or "token"
	// Refused: an anonymous request from someone the trusted proxy signed in but the
	// allowlist keeps out. The sign-in page tells them so.
	Refused bool

	expires time.Time // when a web session ends
}

// SignedIn reports whether the request comes from a known person.
func (i Identity) SignedIn() bool { return i.Kind != Anonymous }

// Admin reports whether the request may use admin powers: an admin, from the web. A bearer
// token acts for its person but never as an admin (protocol "Authentication").
// LocalIssuer is the issuer of people the hub signs in itself (the emergency admin): they
// have no SSO account and cannot sign fm in.
const LocalIssuer = "local"

func (i Identity) Admin() bool { return i.Kind == Web && i.User.Role == Admin }

type ctxKey struct{}

// FromContext returns the identity the middleware found for the request.
func FromContext(ctx context.Context) Identity {
	id, _ := ctx.Value(ctxKey{}).(Identity)
	return id
}

// Service signs people in and identifies requests.
type Service struct {
	cfg         Config
	access      access // roles and the allowlist (access_rules.go)
	log         *slog.Logger
	auditLog    *store.Audit
	now         func() time.Time
	users       *users
	oidc        *provider
	origin      string // scheme://host[:port] of BaseURL, what browsers send as Origin
	secure      bool   // BaseURL is https: cookies get Secure and the __Host- prefix
	redirectURI string

	// Bearer checks an fm access token. nil: every bearer token is refused.
	Bearer func(ctx context.Context, token string) (User, bool, error)

	sealer *sealer // seals the sign-in in progress into a cookie
	tokens *tokens

	codeRequests *limiter // device codes asked for, by address
	codeEntries  *limiter // codes entered on /device, by person (people behind one proxy do not share it)
	refusals     *limiter // sign_in_refused records stored in the audit table

	failMu   sync.Mutex
	failures map[string][]time.Time // failed emergency passwords by client address
	allFails []time.Time            // and all of them

	local localState // the local mode (local.go); zero when it is off

	proxyMu      sync.Mutex
	proxyCache   map[string]proxyEntry
	proxyRefused map[string]time.Time // people the allowlist keeps out, until when; apart, so
	// that many of them cannot push the people let in out of proxyCache
}

// pendingSignIn is an OIDC sign-in in progress, kept sealed in the browser's cookie.
type pendingSignIn struct {
	State    string `json:"s"`
	Verifier string `json:"v"`
	Nonce    string `json:"n"`
	Next     string `json:"x"`
	Expires  int64  `json:"e"`
}

type proxyEntry struct {
	user    User
	expires time.Time
}

const (
	signInTimeout   = 10 * time.Minute
	maxFailures     = 5   // wrong emergency passwords from one address within failureWindow
	maxAllFailures  = 100 // from all addresses together
	maxFailAddrs    = 10000
	failureWindow   = 15 * time.Minute
	proxyCacheTTL   = time.Minute
	maxProxyEntries = 1000

	// At most this many refusals an hour go to the audit table; more go to stdout only.
	// Anyone with an account at a public identity provider can cause them.
	maxStoredRefusals = 100
)

// New prepares the sign-in. It ends every session of the emergency admin left from before
// the start: when the emergency admin is switched off or its password changed, nobody stays
// signed in with the old one. It sets everyone's role again for the admins of this start, and
// when the allowlist is on, it ends every sign-in, web and fm, of the people the list keeps
// out: the settings change only with a restart.
//
// It refuses to start with a public identity provider and no allowlist: anyone on the
// internet could sign in.
func New(ctx context.Context, db *sql.DB, cfg Config) (*Service, error) {
	s := &Service{
		cfg: cfg,
		access: access{Admins: cfg.Admins, AdminGroups: cfg.AdminGroups,
			AllowedEmails: lower(cfg.AllowedEmails, ""), AllowedDomains: lower(cfg.AllowedDomains, ".")},
		log:          cfg.Log,
		now:          cfg.Now,
		sealer:       newSealer(),
		failures:     map[string][]time.Time{},
		proxyCache:   map[string]proxyEntry{},
		proxyRefused: map[string]time.Time{},
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.cfg.SessionTTL <= 0 {
		s.cfg.SessionTTL = DefaultSessionTTL
		if cfg.Local != nil {
			s.cfg.SessionTTL = LocalSessionTTL
		}
	}
	s.auditLog = store.NewAudit(db, s.log, s.now)
	s.users = &users{db: db, now: s.now, audit: s.auditLog}
	s.tokens = &tokens{db: db, now: s.now}
	s.Bearer = s.tokens.accessUser
	s.codeRequests = newLimiter(maxCodeRequests, codeRequestSpan)
	s.codeEntries = newLimiter(maxCodeEntries, codeEntrySpan)
	s.refusals = newLimiter(maxStoredRefusals, time.Hour)
	if cfg.OIDC != nil && publicIssuer(cfg.OIDC.Issuer) && !s.access.listOn() {
		return nil, fmt.Errorf("FLAGMAN_HUB_OIDC_ISSUER is %s, where anyone can make an account; set "+
			"FLAGMAN_HUB_ALLOWED_EMAILS or FLAGMAN_HUB_ALLOWED_DOMAINS to the people who may sign in", cfg.OIDC.Issuer)
	}
	if cfg.BaseURL != "" {
		u, err := url.Parse(cfg.BaseURL)
		if err != nil || u.Host == "" {
			return nil, errors.New("auth: bad base URL")
		}
		s.origin = origin(u)
		s.secure = u.Scheme == "https"
		s.redirectURI = strings.TrimRight(cfg.BaseURL, "/") + "/auth/callback"
	} else if cfg.OIDC != nil || len(cfg.TrustedProxies) > 0 || cfg.EmergencyPassword != "" || cfg.Local != nil {
		return nil, errors.New("auth: web sign-in needs the base URL")
	}
	if cfg.OIDC != nil {
		client := cfg.HTTPClient
		if client == nil {
			client = &http.Client{Timeout: 15 * time.Second}
		}
		// Never follow redirects from the identity provider's API: a redirect could take
		// the code and the client secret somewhere else.
		c := *client
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		s.oidc = newProvider(*cfg.OIDC, &c, s.now)
	}
	n, err := s.users.endLocalSessions(ctx)
	if err != nil {
		return nil, err
	}
	if n > 0 {
		s.audit("emergency_sessions_ended", "sessions", n)
	}
	res, err := s.users.startCheck(ctx, s.access)
	if err != nil {
		return nil, err
	}
	if s.access.listOn() {
		s.log.Info("allowlist on", "emails", len(s.access.AllowedEmails), "domains", len(s.access.AllowedDomains),
			"sign_ins_ended", res.Ended)
	}
	s.warnNameOnly(res.NameOnlyAdmins)
	if res.Admins == 0 && (len(cfg.Admins) > 0 || len(cfg.AdminGroups) > 0) {
		s.log.Warn("nobody known to the hub has the admin role by FLAGMAN_HUB_ADMINS or FLAGMAN_HUB_ADMIN_GROUPS; " +
			"an admin gets it at their next sign-in if they match, otherwise check these settings")
	}
	if cfg.Local != nil {
		if err := s.startLocal(ctx); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// lower lowers the entries (ASCII only, as the settings are) and drops a trailing cut.
func lower(list []string, cut string) []string {
	var out []string
	for _, v := range list {
		v = asciiLower(strings.TrimSpace(v))
		if cut != "" {
			v = strings.TrimSuffix(v, cut)
		}
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// warnNameOnly warns about FLAGMAN_HUB_ADMINS entries with an @ that match a user name but no
// verified e-mail (access.nameOnlyAdmins): they make nobody admin. It names the entry only.
func (s *Service) warnNameOnly(entries []string) {
	for _, entry := range entries {
		s.log.Warn("a FLAGMAN_HUB_ADMINS entry with an @ matches only verified e-mails, and this one matches "+
			"a user name, not a verified e-mail; give admin by FLAGMAN_HUB_ADMIN_GROUPS, or have the identity "+
			"provider send a verified email claim", "entry", entry)
	}
}

// origin is what a browser puts in the Origin header for pages of u: no default port.
func origin(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return u.Scheme + "://" + host
}

func (s *Service) cookieName(base string) string {
	if s.secure {
		return "__Host-" + base
	}
	if s.cfg.Local != nil {
		// Cookies are not kept apart by port: on http://127.0.0.1 the local hub's session
		// would meet those of other hubs and dev servers on the same machine.
		if _, port, err := net.SplitHostPort(s.local.host); err == nil {
			return base + "_" + port
		}
	}
	return base
}

// audit records an action in the audit log (store.Audit). Failed sign-ins go to stdout only:
// anyone can cause them, and the table must not grow with them. Refusals by the allowlist need
// an account at the identity provider: the table keeps up to maxStoredRefusals of them an hour.
func (s *Service) audit(event string, args ...any) {
	r := store.AuditRecord{Event: event, Attrs: args}
	if event == "sign_in_failed" || (event == "sign_in_refused" && !s.refusals.allow("", s.now())) {
		s.auditLog.Emit(r)
		return
	}
	s.auditLog.Write(context.Background(), r)
}

// refuse turns away a person the allowlist keeps out: it ends the sign-ins the hub may still
// hold for them and records the refusal with the e-mail and the client address. It adds no
// person to the hub.
func (s *Service) refuse(r *http.Request, method, issuer, subject, email string, verified bool) error {
	user, e, err := s.users.refuse(r.Context(), issuer, subject)
	if err != nil {
		return err
	}
	// An e-mail the IdP did not verify may be anyone's: only its domain goes into the log.
	shown := clip(email, 320)
	if !verified {
		shown = ""
		if at := strings.LastIndexByte(email, '@'); at >= 0 {
			shown = clip(email[at:], 256)
		}
	}
	args := []any{"method", method, "email", shown, "email_verified", verified, "remote", s.clientAddr(r)}
	if user.ID != "" {
		args = append(args, "user", user.ID, "login", user.Login, "sessions", e.Sessions, "tokens", e.Tokens)
	}
	s.audit("sign_in_refused", args...)
	return nil
}

// Middleware puts the request's identity into its context and refuses web requests that
// change something unless they come from the hub's own pages (Origin check).
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The local hub answers only requests addressed to itself by its own address: a page
		// on another site that makes its name resolve to 127.0.0.1 (DNS rebinding) sends its
		// own name as Host and gets nothing, not even the health checks.
		if s.cfg.Local != nil && r.Host != s.local.host {
			http.Error(w, "misdirected request: this hub answers only at "+s.cfg.BaseURL, http.StatusMisdirectedRequest)
			return
		}
		// Health checks never touch the database, whatever cookies or headers they carry.
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			next.ServeHTTP(w, r)
			return
		}
		id, err := s.identify(r)
		if err != nil {
			s.log.Error("identify request", "err", err)
			if strings.HasPrefix(r.URL.Path, "/api/") {
				api.Error(w, http.StatusServiceUnavailable, "unavailable", "the hub cannot read its database")
			} else {
				http.Error(w, "the hub cannot read its database", http.StatusServiceUnavailable)
			}
			return
		}
		if id.Kind == Web && !safeMethod(r.Method) && !s.sameOrigin(r) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				api.Error(w, http.StatusForbidden, "bad_origin", "the request did not come from the hub's own pages")
			} else {
				http.Error(w, "the request did not come from the hub's own pages", http.StatusForbidden)
			}
			return
		}
		s.renewLocal(w, r, id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

func safeMethod(m string) bool { return m == http.MethodGet || m == http.MethodHead }

// sameOrigin tells whether a web request came from the hub's own pages. The Origin decides when
// the browser sends a real one. A browser sends "null" or none under a no-referrer policy (an
// extension can set one; the hub's own pages use same-origin, #98); then Sec-Fetch-Site must
// say "same-origin". Browsers set that header themselves and pages cannot, so a form on another
// site still fails; browsers send it only to HTTPS and localhost. Close to Go's
// http.CrossOriginProtection, but stricter: no Origin and no Sec-Fetch-Site, or "none", fail.
func (s *Service) sameOrigin(r *http.Request) bool {
	if s.origin == "" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && o != "null" {
		return strings.EqualFold(o, s.origin)
	}
	return r.Header.Get("Sec-Fetch-Site") == "same-origin"
}

// Identify finds who sent r, as the middleware does. A long response (the live stream) calls
// it again to learn whether the credentials it started with are still good.
func (s *Service) Identify(r *http.Request) (Identity, error) { return s.identify(r) }

// identify finds who sent the request. A bearer token decides alone: if it is not valid the
// request is anonymous even when it also carries a session cookie.
func (s *Service) identify(r *http.Request) (Identity, error) {
	if h := r.Header.Get("Authorization"); h != "" {
		scheme, token, _ := strings.Cut(h, " ")
		if s.Bearer == nil || !strings.EqualFold(scheme, "Bearer") || token == "" {
			return Identity{}, nil
		}
		user, ok, err := s.Bearer(r.Context(), strings.TrimSpace(token))
		if err != nil || !ok {
			return Identity{}, err
		}
		return Identity{Kind: Bearer, User: user, Via: "token"}, nil
	}
	if c, err := r.Cookie(s.cookieName("flagman_session")); err == nil && c.Value != "" {
		user, issuer, expires, ok, err := s.users.session(r.Context(), c.Value)
		if err != nil {
			return Identity{}, err
		}
		if ok && (issuer != issuerLocal || s.cfg.EmergencyPassword != "") {
			return Identity{Kind: Web, User: user, Via: "session", expires: expires}, nil
		}
	}
	if s.fromProxy(r) {
		user, ok, refused, err := s.proxyUser(r)
		if err != nil || ok {
			return Identity{Kind: Web, User: user, Via: "proxy"}, err
		}
		if refused {
			return Identity{Refused: true}, nil
		}
	}
	return Identity{}, nil
}

// Headers oauth2-proxy sets on the requests it passes on (--pass-user-headers, on by default).
const (
	headerUser     = "X-Forwarded-User"
	headerUsername = "X-Forwarded-Preferred-Username"
	headerEmail    = "X-Forwarded-Email"
	headerGroups   = "X-Forwarded-Groups"
)

// fromProxy reports whether the request's peer is a trusted proxy. The peer is the TCP
// address, never X-Forwarded-For, which anyone can send.
func (s *Service) fromProxy(r *http.Request) bool {
	if len(s.cfg.TrustedProxies) == 0 {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return inPrefixes(s.cfg.TrustedProxies, addr)
}

func inPrefixes(list []netip.Prefix, addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	for _, p := range list {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// proxyUser turns the proxy's headers into a person. The result is cached for a minute, so
// the hub does not write the database on every request; the role and the allowlist are
// decided again when it runs out. refused: the allowlist keeps the person out.
func (s *Service) proxyUser(r *http.Request) (user User, ok, refused bool, err error) {
	subject := strings.TrimSpace(r.Header.Get(headerUser))
	if subject == "" || len(subject) > 255 {
		return User{}, false, false, nil
	}
	username := strings.TrimSpace(r.Header.Get(headerUsername))
	email := strings.TrimSpace(r.Header.Get(headerEmail))
	var groups []string
	for _, h := range r.Header.Values(headerGroups) {
		for _, g := range strings.Split(h, ",") {
			if g = strings.TrimSpace(g); g != "" {
				groups = append(groups, g)
			}
		}
	}
	key := strings.Join(append([]string{subject, username, email}, groups...), "\x00")
	now := s.now()
	s.proxyMu.Lock()
	if e, ok := s.proxyCache[key]; ok && now.Before(e.expires) {
		s.proxyMu.Unlock()
		return e.user, true, false, nil
	}
	if until, ok := s.proxyRefused[key]; ok && now.Before(until) {
		s.proxyMu.Unlock()
		return User{}, false, true, nil
	}
	s.proxyMu.Unlock()

	if username == "" && strings.Contains(subject, "@") && email == "" {
		email = subject
	}
	login := username
	if login == "" && email == "" {
		login = subject
	}
	// oauth2-proxy passes only e-mails the IdP verified (unless told otherwise with
	// --insecure-oidc-allow-unverified-email), so the hub takes X-Forwarded-Email as verified,
	// for the admins and for the allowlist alike.
	f := facts{Email: email, Groups: groups}
	// The user headers are names: they match FLAGMAN_HUB_ADMINS entries without an @ only.
	for _, n := range []string{subject, username} {
		if n != "" {
			f.Names = append(f.Names, n)
		}
	}
	s.warnNameOnly(s.access.nameOnlyAdmins([]facts{f})) // once a minute at most: the result is cached
	if !s.access.allowed(issuerProxy, f) {
		if err := s.refuse(r, "proxy", issuerProxy, subject, email, email != ""); err != nil {
			return User{}, false, false, err
		}
		s.proxyMu.Lock()
		if len(s.proxyRefused) >= maxProxyEntries {
			s.proxyRefused = map[string]time.Time{}
		}
		s.proxyRefused[key] = now.Add(proxyCacheTTL)
		s.proxyMu.Unlock()
		return User{}, false, true, nil
	}
	user, err = s.users.upsert(r.Context(), identity{
		Issuer:  issuerProxy,
		Subject: subject,
		Login:   makeLogin(login, email),
		Name:    cleanName(username),
		Role:    s.access.role(f),
		Facts:   &f,
	})
	if err != nil {
		return User{}, false, false, err
	}
	s.proxyMu.Lock()
	if len(s.proxyCache) >= maxProxyEntries {
		s.proxyCache = map[string]proxyEntry{}
	}
	s.proxyCache[key] = proxyEntry{user: user, expires: now.Add(proxyCacheTTL)}
	s.proxyMu.Unlock()
	return user, true, false, nil
}

// checkEmergency compares the password in constant time and counts failures. An address
// with maxFailures wrong passwords within failureWindow is refused until they age out, so one
// client guessing does not lock the admin out for everyone else; maxAllFailures from all
// addresses together lock the form for everyone, which bounds guessing from many addresses.
func (s *Service) checkEmergency(remote, password string) (ok, locked bool) {
	return s.checkSecret(remote, s.cfg.EmergencyPassword, password)
}

// checkSecret is checkEmergency for any secret: the emergency password or the local owner's
// key. Both count failures in the same place, so the limits hold across them.
func (s *Service) checkSecret(remote, secret, given string) (ok, locked bool) {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	now := s.now()
	recent := func(ts []time.Time) []time.Time {
		out := ts[:0]
		for _, t := range ts {
			if now.Sub(t) < failureWindow {
				out = append(out, t)
			}
		}
		return out
	}
	s.allFails = recent(s.allFails)
	mine := recent(s.failures[remote])
	if len(mine) == 0 {
		delete(s.failures, remote)
	} else {
		s.failures[remote] = mine
	}
	if len(mine) >= maxFailures || len(s.allFails) >= maxAllFailures {
		return false, true
	}
	want := sha256.Sum256([]byte(secret))
	got := sha256.Sum256([]byte(given))
	if subtle.ConstantTimeCompare(want[:], got[:]) == 1 {
		return true, false
	}
	if len(s.failures) >= maxFailAddrs {
		for k, ts := range s.failures {
			if r := recent(ts); len(r) == 0 {
				delete(s.failures, k)
			} else {
				s.failures[k] = r
			}
		}
	}
	if _, ok := s.failures[remote]; ok || len(s.failures) < maxFailAddrs {
		s.failures[remote] = append(mine, now)
	}
	s.allFails = append(s.allFails, now)
	return false, false
}

// peer is the TCP address of the client (the proxy's, behind a reverse proxy).
func peer(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
