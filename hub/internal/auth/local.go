package auth

// The local mode: a hub for one person on their own machine (hub/README.md, "Local mode").
//
// The hub has one owner and no identity provider. The owner proves who they are with a key
// that the hub keeps in a file in its data directory, readable only by the person's user of
// the operating system; fm reads it there. With the key fm gets its tokens, a one-time link
// that signs the browser in, and a clean stop of the hub. The settings make sure the hub
// listens on a loopback address only (config.localMode), and Middleware refuses requests
// addressed to any other host.
//
// The button on the sign-in page needs no key. Everyone on the machine can reach the hub, and
// a connection does not tell who made it, so the button signs in nobody: the hub opens a
// one-time link in the default browser of the person it runs as, and says nothing of the link
// to whoever pressed. The opened page asks before it signs that browser in: its cookie goes to
// every port of 127.0.0.1, so a press the person knows nothing of must not put one there.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/makspost5/Flagman/hub/internal/api"
	"github.com/makspost5/Flagman/hub/internal/fsperm"
)

// LocalConfig turns the local mode on.
type LocalConfig struct {
	KeyFile  string // the owner's key; made at the first start
	Owner    string // the person's user name on this machine: the owner's login and name
	Shutdown func() // stops the hub as SIGTERM does; nil = POST /api/v1/local/shutdown answers 501

	// Open opens a sign-in link in the person's default browser: the button on the sign-in page.
	Open func(link string) error
}

const (
	issuerOwner  = "flagman-local"
	subjectOwner = "owner"

	// LocalLinkTTL is how long a sign-in link works, of fm hub open or of the button.
	LocalLinkTTL = 2 * time.Minute

	keyBytes = 32
	keyChars = 43 // keyBytes in base64url without padding
	maxLinks = 20

	// how often the button opens the browser; fm hub open always has links left
	maxOpens     = 5  // a minute
	maxOpensHour = 20 // an hour
	localBodyMax = 1024
)

// localState is what the local mode keeps while the hub runs.
type localState struct {
	host    string // host:port of the base URL, the only Host the hub answers
	key     string
	ownerID string

	mu    sync.Mutex
	links map[string]localLink // by the one-time code

	opens, opensHour *limiter
}

type localLink struct {
	expires time.Time
	next    string // where the browser goes when it is signed in
	ask     bool   // the button made it, not the key: ask before signing in
}

// startLocal reads or makes the owner's key and adds the owner. It runs after startCheck,
// which sets roles from FLAGMAN_HUB_ADMINS: the owner is always an admin. A key made now
// (the first start, or the person removed the file to replace the key) ends every sign-in
// the owner had with the old one.
func (s *Service) startLocal(ctx context.Context) error {
	u, _ := url.Parse(s.cfg.BaseURL) // checked in New
	s.local.host = u.Host
	s.local.links = map[string]localLink{}
	s.local.opens = newLimiter(maxOpens, time.Minute)
	s.local.opensHour = newLimiter(maxOpensHour, time.Hour)
	key, made, err := ownerKey(s.cfg.Local.KeyFile)
	if err != nil {
		return err
	}
	s.local.key = key
	// The key is the owner's password; on Windows the file's mode does not keep others out.
	if err := fsperm.PrivateFile(s.cfg.Local.KeyFile); err != nil {
		s.log.Warn("the owner key may be readable by other users of this machine", "err", err)
	}
	name := strings.TrimSpace(s.cfg.Local.Owner)
	if name == "" {
		name = "owner"
	}
	owner, err := s.users.upsert(ctx, identity{
		Issuer: issuerOwner, Subject: subjectOwner, Login: makeLogin(name, ""), Name: name, Role: Admin,
	})
	if err != nil {
		return err
	}
	s.local.ownerID = owner.ID
	if made {
		e, err := endSignIns(ctx, s.users.db, owner.ID)
		if err != nil {
			return err
		}
		if e.any() {
			s.audit("access_removed", "user", owner.ID, "login", owner.Login, "reason", "new_key",
				"sessions", e.Sessions, "tokens", e.Tokens)
		}
	}
	return nil
}

// ownerKey reads the key file, or makes it (mode 0600; on Windows startLocal narrows its
// ACL) when there is none. made: it is new.
func ownerKey(path string) (key string, made bool, err error) {
	b, err := os.ReadFile(path)
	if err == nil {
		key = strings.TrimSpace(string(b))
		if len(key) < keyChars {
			return "", false, fmt.Errorf("%s is too short to be a key; remove it and start the hub again to make a new one", path)
		}
		return key, false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", false, fmt.Errorf("read the owner key: %w", err)
	}
	raw := make([]byte, keyBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", false, err
	}
	key = base64.RawURLEncoding.EncodeToString(raw)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", false, fmt.Errorf("make the owner key: %w", err)
	}
	if _, err := f.WriteString(key + "\n"); err != nil {
		f.Close()
		os.Remove(path)
		return "", false, fmt.Errorf("write the owner key: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", false, fmt.Errorf("write the owner key: %w", err)
	}
	return key, true, nil
}

// renewLocal keeps the owner's browser signed in while they use the hub: the session starts
// over when a day or more of it has passed, so that not every request writes to the database.
// Only on GET, and not where a sign-in or a sign-out sets the cookie itself.
func (s *Service) renewLocal(w http.ResponseWriter, r *http.Request, id Identity) {
	if s.cfg.Local == nil || id.Via != "session" || r.Method != http.MethodGet ||
		strings.HasPrefix(r.URL.Path, "/auth/") || id.expires.Sub(s.now()) > s.cfg.SessionTTL-24*time.Hour {
		return
	}
	c, err := r.Cookie(s.cookieName("flagman_session"))
	if err != nil {
		return
	}
	if err := s.users.extendSession(r.Context(), c.Value, s.cfg.SessionTTL); err != nil {
		s.log.Warn("the session was not renewed", "err", err) // it still works until its end
		return
	}
	s.setSessionCookie(w, c.Value)
}

// localKeyOK answers the request itself unless it is in the local mode and carries the owner's
// key in "Authorization: Local KEY".
func (s *Service) localKeyOK(w http.ResponseWriter, r *http.Request) bool {
	if s.cfg.Local == nil {
		http.NotFound(w, r)
		return false
	}
	remote := s.clientAddr(r)
	given, found := strings.CutPrefix(r.Header.Get("Authorization"), "Local ")
	if !found { // no guess to count
		api.Error(w, http.StatusUnauthorized, "unauthorized", "this needs the local owner's key")
		return false
	}
	ok, locked := s.checkSecret(rateKey(remote), s.local.key, strings.TrimSpace(given))
	switch {
	case locked:
		s.audit("sign_in_failed", "method", "local", "reason", "locked", "remote", remote)
		api.Error(w, http.StatusTooManyRequests, "too_many_requests", "too many wrong keys; wait 15 minutes")
		return false
	case !ok:
		s.audit("sign_in_failed", "method", "local", "reason", "key", "remote", remote)
		api.Error(w, http.StatusUnauthorized, "unauthorized", "this needs the local owner's key")
		return false
	}
	// These requests have no body; read what came anyway, so that closing the connection
	// with unread bytes does not reset it before the client reads the answer (Windows).
	_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, localBodyMax))
	return true
}

// LocalToken serves POST /api/v1/local/token: signs fm in as the owner.
func (s *Service) LocalToken(w http.ResponseWriter, r *http.Request) {
	if !s.localKeyOK(w, r) {
		return
	}
	g, err := s.tokens.issue(r.Context(), s.local.ownerID, cleanClient(r.UserAgent()), s.clientAddr(r))
	if err != nil {
		s.log.Error("local sign-in: issue tokens", "err", err)
		api.Error(w, http.StatusServiceUnavailable, "unavailable", "the hub could not save the sign-in")
		return
	}
	s.audit("sign_in", "method", "local", "via", "token", "user", g.User.ID, "login", g.User.Login,
		"remote", s.clientAddr(r))
	s.writeGrant(w, g)
}

// LocalLink serves POST /api/v1/local/signin-link: a link that signs a browser in as the owner
// once, within LocalLinkTTL.
func (s *Service) LocalLink(w http.ResponseWriter, r *http.Request) {
	if !s.localKeyOK(w, r) {
		return
	}
	code := s.newLocalLink("/", false)
	if code == "" {
		api.Error(w, http.StatusTooManyRequests, "too_many_requests", "too many sign-in links waiting; use one or wait")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, http.StatusOK, map[string]any{
		"url":        s.localLinkURL(code),
		"expires_in": int(LocalLinkTTL / time.Second),
	})
}

// newLocalLink makes a one-time code; "" when too many wait to be used.
func (s *Service) newLocalLink(next string, ask bool) string {
	now := s.now()
	s.local.mu.Lock()
	defer s.local.mu.Unlock()
	for c, l := range s.local.links {
		if !now.Before(l.expires) {
			delete(s.local.links, c)
		}
	}
	if len(s.local.links) >= maxLinks {
		return ""
	}
	code := randomToken()
	s.local.links[code] = localLink{expires: now.Add(LocalLinkTTL), next: next, ask: ask}
	return code
}

// takeLocalLink uses a code up. A link that has to ask first is neither used up nor good until
// asked is true. An expired one still tells where it led.
func (s *Service) takeLocalLink(code string, asked bool) (localLink, bool) {
	s.local.mu.Lock()
	defer s.local.mu.Unlock()
	l, found := s.local.links[code]
	if l.ask && !asked {
		return l, false
	}
	delete(s.local.links, code)
	return l, found && s.now().Before(l.expires)
}

func (s *Service) localLinkURL(code string) string {
	return s.cfg.BaseURL + "/auth/local?" + url.Values{"code": {code}}.Encode()
}

// LocalOpen serves POST /auth/local: the button on the sign-in page, and with code the button
// on the page that the opened link shows.
func (s *Service) LocalOpen(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Local == nil {
		http.NotFound(w, r)
		return
	}
	// Read before the refusal, as in localKeyOK: on Windows unread bytes reset the connection.
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	formErr := r.ParseForm()
	if !s.sameOrigin(r) { // another site must not open windows on this machine
		http.Error(w, "the request did not come from the hub's own pages", http.StatusForbidden)
		return
	}
	if formErr != nil {
		s.render(w, r, http.StatusBadRequest, "The form could not be read.")
		return
	}
	if code := r.PostForm.Get("code"); code != "" {
		s.finishLocal(w, r, code, "local_button")
		return
	}
	s.openLocal(w, r, safeNext(r.PostForm.Get("next")))
}

// localGo tells a click on a "Sign in" link of the hub's own pages (/signin?go=1), which opens
// the browser at once, from every other way to that address. Browsers set these headers
// themselves and pages cannot.
func localGo(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Query().Get("go") == "1" &&
		r.Header.Get("Sec-Fetch-Site") == "same-origin" && r.Header.Get("Sec-Fetch-Mode") == "navigate" &&
		r.Header.Get("Sec-Purpose") == ""
}

const (
	openTooOften   = "The hub has just opened your browser several times. Try again later, or run fm hub open in a terminal."
	openTooOftenRu = "Хаб только что несколько раз открывал браузер. Попробуйте позже или выполните в терминале fm hub open."
	openFailed     = "The hub could not open your browser. To sign in, run fm hub open in a terminal."
	openFailedRu   = "Хаб не смог открыть браузер. Чтобы войти, выполните в терминале fm hub open."
)

// openLocal opens a one-time link in the owner's default browser. The answer is a redirect, so
// that a reload or Back does not open the browser again.
func (s *Service) openLocal(w http.ResponseWriter, r *http.Request, next string) {
	w.Header().Set("Cache-Control", "no-store")
	if FromContext(r.Context()).Kind == Web {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	r.URL.RawQuery = url.Values{"next": {next}}.Encode() // the page shown after a failure keeps it
	code := ""
	if now := s.now(); s.local.opens.allow("", now) && s.local.opensHour.allow("", now) {
		code = s.newLocalLink(next, true)
	}
	if code == "" {
		s.render(w, r, http.StatusTooManyRequests, openTooOften)
		return
	}
	err := errors.New("this hub does not open browsers")
	if s.cfg.Local.Open != nil {
		err = s.cfg.Local.Open(s.localLinkURL(code))
	}
	if err != nil {
		s.takeLocalLink(code, true)
		s.log.Warn("local sign-in: open the browser", "err", err)
		s.render(w, r, http.StatusInternalServerError, openFailed)
		return
	}
	http.Redirect(w, r, "/signin?"+url.Values{"next": {next}, "opened": {"1"}}.Encode(), http.StatusSeeOther)
}

// LocalSignIn serves GET /auth/local?code=: a one-time link. The link of fm hub open signs in
// at once; the one the button opened asks.
func (s *Service) LocalSignIn(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Local == nil {
		http.NotFound(w, r)
		return
	}
	code := r.URL.Query().Get("code")
	s.local.mu.Lock()
	link, ok := s.local.links[code]
	s.local.mu.Unlock()
	switch {
	case !ok || !link.ask || !s.now().Before(link.expires):
		s.finishLocal(w, r, code, "local")
	case FromContext(r.Context()).Kind == Web:
		s.takeLocalLink(code, true)
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, link.next, http.StatusSeeOther)
	default:
		d := s.pageData(r, "")
		d.Confirm = code
		s.write(w, http.StatusOK, d)
	}
}

// finishLocal signs the browser in as the owner with a one-time code.
func (s *Service) finishLocal(w http.ResponseWriter, r *http.Request, code, method string) {
	link, ok := s.takeLocalLink(code, method == "local_button")
	if !ok {
		r.URL.RawQuery = url.Values{"next": {safeNext(link.next)}}.Encode() // for the button on the page
		s.render(w, r, http.StatusForbidden, linkUsed)
		return
	}
	owner, ok, err := userByID(r.Context(), s.users.db, s.local.ownerID)
	if err != nil || !ok {
		s.log.Error("local sign-in: read the owner", "err", err)
		s.render(w, r, http.StatusInternalServerError, "The hub could not read its owner. Try again.")
		return
	}
	s.startSession(w, r, owner, method, link.next)
}

const (
	linkUsed   = "This sign-in link is used or expired. Sign in again."
	linkUsedRu = "Эта ссылка для входа уже использована или устарела. Войдите ещё раз."
)

// LocalShutdown serves POST /api/v1/local/shutdown: stops the hub cleanly. fm uses it because
// on Windows it cannot send a running hub a signal that lets it finish.
func (s *Service) LocalShutdown(w http.ResponseWriter, r *http.Request) {
	if !s.localKeyOK(w, r) {
		return
	}
	if s.cfg.Local.Shutdown == nil {
		api.Error(w, http.StatusNotImplemented, "not_implemented", "this hub cannot stop itself")
		return
	}
	s.audit("local_shutdown", "remote", s.clientAddr(r))
	api.JSON(w, http.StatusAccepted, map[string]bool{"stopping": true})
	go s.cfg.Local.Shutdown()
}
