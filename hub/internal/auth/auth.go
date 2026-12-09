// Package auth signs people in to the hub's web pages and tells every request who sent it.
//
// Ways to sign in (see hub/README.md, "Sign-in"):
//   - OIDC Authorization Code with PKCE against the company's identity provider;
//   - a trusted proxy (oauth2-proxy) in front of the hub that passes the person in headers,
//     believed only when the request comes from the proxy's address;
//   - the emergency admin, a password from the settings, for when SSO is not working yet.
//
// A browser that signed in through OIDC or as the emergency admin holds a session cookie.
// Bearer tokens of fm are issue #58; until then a request with a bearer token is anonymous.
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/makspost5/Flagman/hub/internal/api"
)

// Config is what the sign-in needs from the hub settings.
type Config struct {
	BaseURL           string      // public URL of the hub; required for any web sign-in
	OIDC              *OIDCConfig // nil = no OIDC
	TrustedProxies    []netip.Prefix
	Admins            []string // IdP user names or e-mails that get the admin role
	AdminGroups       []string // groups whose members get the admin role
	EmergencyPassword string   // empty = no emergency admin
	SessionTTL        time.Duration
	Log               *slog.Logger
	HTTPClient        *http.Client     // for the identity provider; nil = a default with timeouts
	Now               func() time.Time // nil = time.Now
}

// DefaultSessionTTL is how long a browser stays signed in. Signing in again through SSO is
// usually one redirect, so sessions are short and an admin's demotion takes effect soon.
const DefaultSessionTTL = 12 * time.Hour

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
}

// SignedIn reports whether the request comes from a known person.
func (i Identity) SignedIn() bool { return i.Kind != Anonymous }

type ctxKey struct{}

// FromContext returns the identity the middleware found for the request.
func FromContext(ctx context.Context) Identity {
	id, _ := ctx.Value(ctxKey{}).(Identity)
	return id
}

// Service signs people in and identifies requests.
type Service struct {
	cfg         Config
	log         *slog.Logger
	now         func() time.Time
	users       *users
	oidc        *provider
	origin      string // scheme://host[:port] of BaseURL, what browsers send as Origin
	secure      bool   // BaseURL is https: cookies get Secure and the __Host- prefix
	redirectURI string

	// Bearer checks an fm access token (issue #58). nil: every bearer token is refused.
	Bearer func(ctx context.Context, token string) (User, bool, error)

	pendingMu sync.Mutex
	pending   map[string]pendingSignIn // by state

	failMu   sync.Mutex
	failures []time.Time // failed emergency passwords

	proxyMu    sync.Mutex
	proxyCache map[string]proxyEntry
}

type pendingSignIn struct {
	verifier, nonce, next string
	expires               time.Time
}

type proxyEntry struct {
	user    User
	expires time.Time
}

const (
	signInTimeout   = 10 * time.Minute
	maxPending      = 10000
	maxFailures     = 5
	failureWindow   = 15 * time.Minute
	proxyCacheTTL   = time.Minute
	maxProxyEntries = 1000
)

// New prepares the sign-in. When the emergency admin is off, it ends the sessions the
// emergency admin may still have from before.
func New(ctx context.Context, db *sql.DB, cfg Config) (*Service, error) {
	s := &Service{
		cfg:        cfg,
		log:        cfg.Log,
		now:        cfg.Now,
		pending:    map[string]pendingSignIn{},
		proxyCache: map[string]proxyEntry{},
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.cfg.SessionTTL <= 0 {
		s.cfg.SessionTTL = DefaultSessionTTL
	}
	s.users = &users{db: db, now: s.now}
	if cfg.BaseURL != "" {
		u, err := url.Parse(cfg.BaseURL)
		if err != nil || u.Host == "" {
			return nil, errors.New("auth: bad base URL")
		}
		s.origin = origin(u)
		s.secure = u.Scheme == "https"
		s.redirectURI = strings.TrimRight(cfg.BaseURL, "/") + "/auth/callback"
	} else if cfg.OIDC != nil || len(cfg.TrustedProxies) > 0 || cfg.EmergencyPassword != "" {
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
	if cfg.EmergencyPassword == "" {
		n, err := s.users.endLocalSessions(ctx)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			s.audit("emergency_sessions_ended", "sessions", n)
		}
	}
	return s, nil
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
	return base
}

func (s *Service) audit(event string, args ...any) {
	s.log.Info("audit", append([]any{"event", event}, args...)...)
}

// Middleware puts the request's identity into its context and refuses web requests that
// change something unless they come from the hub's own pages (Origin check).
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

func safeMethod(m string) bool { return m == http.MethodGet || m == http.MethodHead }

func (s *Service) sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	return s.origin != "" && o != "" && strings.EqualFold(o, s.origin)
}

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
		user, issuer, ok, err := s.users.session(r.Context(), c.Value)
		if err != nil {
			return Identity{}, err
		}
		if ok && (issuer != issuerLocal || s.cfg.EmergencyPassword != "") {
			return Identity{Kind: Web, User: user, Via: "session"}, nil
		}
	}
	if s.fromProxy(r) {
		user, ok, err := s.proxyUser(r)
		if err != nil || ok {
			return Identity{Kind: Web, User: user, Via: "proxy"}, err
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
	addr = addr.Unmap().WithZone("")
	for _, p := range s.cfg.TrustedProxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// proxyUser turns the proxy's headers into a person. The result is cached for a minute, so
// the hub does not write the database on every request.
func (s *Service) proxyUser(r *http.Request) (User, bool, error) {
	subject := strings.TrimSpace(r.Header.Get(headerUser))
	if subject == "" || len(subject) > 255 {
		return User{}, false, nil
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
		return e.user, true, nil
	}
	s.proxyMu.Unlock()

	if username == "" && strings.Contains(subject, "@") && email == "" {
		email = subject
	}
	login := username
	if login == "" && email == "" {
		login = subject
	}
	user, err := s.users.upsert(r.Context(), identity{
		Issuer:  issuerProxy,
		Subject: subject,
		Login:   makeLogin(login, email),
		Name:    cleanName(username),
		Role:    s.role([]string{subject, username, email}, groups),
	})
	if err != nil {
		return User{}, false, err
	}
	s.proxyMu.Lock()
	if len(s.proxyCache) >= maxProxyEntries {
		s.proxyCache = map[string]proxyEntry{}
	}
	s.proxyCache[key] = proxyEntry{user: user, expires: now.Add(proxyCacheTTL)}
	s.proxyMu.Unlock()
	return user, true, nil
}

// role gives admin to the names in FLAGMAN_HUB_ADMINS (compared without case) and to the
// members of FLAGMAN_HUB_ADMIN_GROUPS. Group paths from Keycloak ("/admins") match the
// group name with or without the leading slash.
func (s *Service) role(names []string, groups []string) Role {
	for _, a := range s.cfg.Admins {
		for _, n := range names {
			if n != "" && strings.EqualFold(a, n) {
				return Admin
			}
		}
	}
	for _, a := range s.cfg.AdminGroups {
		for _, g := range groups {
			if strings.TrimPrefix(a, "/") == strings.TrimPrefix(g, "/") {
				return Admin
			}
		}
	}
	return Member
}

// checkEmergency compares the password in constant time and counts failures: after
// maxFailures within failureWindow it refuses every attempt until the window passes.
func (s *Service) checkEmergency(password string) (ok, locked bool) {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	now := s.now()
	recent := s.failures[:0]
	for _, t := range s.failures {
		if now.Sub(t) < failureWindow {
			recent = append(recent, t)
		}
	}
	s.failures = recent
	if len(s.failures) >= maxFailures {
		return false, true
	}
	want := sha256.Sum256([]byte(s.cfg.EmergencyPassword))
	got := sha256.Sum256([]byte(password))
	if subtle.ConstantTimeCompare(want[:], got[:]) == 1 {
		return true, false
	}
	s.failures = append(s.failures, now)
	return false, false
}
