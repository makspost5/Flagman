package auth

import (
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/makspost5/Flagman/hub/internal/api"
)

// How often, per address, fm may ask for device codes, and how often a person may enter
// codes on the /device page (protocol "Device flow").
const (
	maxCodeRequests = 10
	codeRequestSpan = 10 * time.Minute
	maxCodeEntries  = 20
	codeEntrySpan   = 15 * time.Minute
)

const deviceGrant = "urn:ietf:params:oauth:grant-type:device_code"

// tokenRoutes adds fm's sign-in to mux:
//
//	POST /api/v1/device/code    start a device sign-in (no credentials)
//	POST /api/v1/token          poll with the device code, or refresh (no credentials)
//	POST /api/v1/token/revoke   revoke a token (no credentials but the token)
//	GET  /device, POST /device  the person confirms a device sign-in
//	GET  /tokens                the person's sign-ins of fm; admins also see everyone's
//	POST /tokens/revoke         revoke one or all of one's own sign-ins
//	POST /tokens/revoke-user    an admin revokes every sign-in of a person
func (s *Service) tokenRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/device/code", s.deviceCodeAPI)
	mux.HandleFunc("POST /api/v1/token", s.tokenAPI)
	mux.HandleFunc("POST /api/v1/token/revoke", s.revokeAPI)
	mux.HandleFunc("GET /device", s.devicePage)
	mux.HandleFunc("POST /device", s.deviceForm)
	mux.HandleFunc("GET /tokens", s.tokensPage)
	mux.HandleFunc("POST /tokens/revoke", s.tokensRevoke)
	mux.HandleFunc("POST /tokens/revoke-user", s.tokensRevokeUser)
}

// deviceSignIn reports whether a person can confirm a device code: the hub needs its base
// URL for the page and a way to sign people in through SSO.
func (s *Service) deviceSignIn() bool {
	return s.origin != "" && (s.oidc != nil || len(s.cfg.TrustedProxies) > 0)
}

// ---- the API ----

type deviceCodeRequest struct{}

type deviceCodeAnswer struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

func (s *Service) deviceCodeAPI(w http.ResponseWriter, r *http.Request) {
	if !s.deviceSignIn() {
		api.Error(w, http.StatusNotFound, "not_found",
			"sign-in for fm is not set up on this hub: it needs FLAGMAN_HUB_BASE_URL and sign-in through SSO")
		return
	}
	if !api.ReadJSON(w, r, api.SmallBody, &deviceCodeRequest{}) {
		return
	}
	addr := s.clientAddr(r)
	if !s.codeRequests.allow(rateKey(addr), s.now()) {
		w.Header().Set("Retry-After", strconv.Itoa(int(codeRequestSpan/time.Second)))
		api.Error(w, http.StatusTooManyRequests, "rate_limited", "too many sign-ins from this address; wait a few minutes")
		return
	}
	device, user, err := s.tokens.newDevice(r.Context(), addr, r.UserAgent())
	if errors.Is(err, errTooManyCodes) {
		s.log.Warn("device sign-in: too many codes waiting", "remote", addr)
		w.Header().Set("Retry-After", "60")
		api.Error(w, http.StatusTooManyRequests, "rate_limited", "too many sign-ins are waiting; try again in a minute")
		return
	}
	if err != nil {
		s.log.Error("device sign-in: store code", "err", err)
		api.Error(w, http.StatusInternalServerError, "internal", "the hub could not start the sign-in")
		return
	}
	page := strings.TrimRight(s.cfg.BaseURL, "/") + "/device"
	api.JSON(w, http.StatusOK, deviceCodeAnswer{
		DeviceCode:              device,
		UserCode:                formatUserCode(user),
		VerificationURI:         page,
		VerificationURIComplete: page + "?code=" + formatUserCode(user),
		ExpiresIn:               int(DeviceCodeTTL / time.Second),
		Interval:                int(DeviceInterval / time.Second),
	})
}

type tokenRequest struct {
	GrantType    *string `json:"grant_type"`
	DeviceCode   *string `json:"device_code"`
	RefreshToken *string `json:"refresh_token"`
}

type tokenUser struct {
	ID    string  `json:"id"`
	Login string  `json:"login"`
	Name  *string `json:"name"`
}

type tokenAnswer struct {
	AccessToken  string    `json:"access_token"`
	TokenType    string    `json:"token_type"`
	ExpiresIn    int       `json:"expires_in"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	User         tokenUser `json:"user"`
}

var pollMessages = map[pollResult]string{
	pollPending:  "the code is not confirmed yet",
	pollSlowDown: "polling too often; wait 5 seconds longer between polls",
	pollDenied:   "the sign-in was declined",
	pollExpired:  "the code has expired; start the sign-in again",
	pollInvalid:  "the device code is not valid or has been used",
}

func (s *Service) tokenAPI(w http.ResponseWriter, r *http.Request) {
	var req tokenRequest
	if !api.ReadJSON(w, r, api.SmallBody, &req) {
		return
	}
	switch {
	case req.GrantType == nil:
		api.Invalid(w, "grant_type", "grant_type is required")
	case *req.GrantType == deviceGrant:
		if req.RefreshToken != nil {
			unknownField(w, "refresh_token")
			return
		}
		if req.DeviceCode == nil || *req.DeviceCode == "" {
			api.Invalid(w, "device_code", "device_code is required")
			return
		}
		g, res, err := s.tokens.poll(r.Context(), *req.DeviceCode)
		if err != nil {
			s.log.Error("device sign-in: poll", "err", err)
			api.Error(w, http.StatusInternalServerError, "internal", "the hub could not check the code")
			return
		}
		if res != "" {
			api.Error(w, http.StatusBadRequest, string(res), pollMessages[res])
			return
		}
		s.audit("token_issued", "user", g.User.ID, "login", g.User.Login, "token", g.RefreshID,
			"remote", s.clientAddr(r))
		s.writeGrant(w, g)
	case *req.GrantType == "refresh_token":
		if req.DeviceCode != nil {
			unknownField(w, "device_code")
			return
		}
		if req.RefreshToken == nil || *req.RefreshToken == "" {
			api.Invalid(w, "refresh_token", "refresh_token is required")
			return
		}
		g, ok, err := s.tokens.refresh(r.Context(), *req.RefreshToken)
		if err != nil {
			s.log.Error("refresh", "err", err)
			api.Error(w, http.StatusInternalServerError, "internal", "the hub could not check the token")
			return
		}
		if !ok {
			api.Error(w, http.StatusBadRequest, "invalid_grant", "the refresh token is revoked or expired; sign in again")
			return
		}
		s.writeGrant(w, g)
	default:
		api.Error(w, http.StatusBadRequest, "unsupported_grant_type", "the hub does not know this grant_type")
	}
}

func unknownField(w http.ResponseWriter, name string) {
	api.ErrorField(w, http.StatusBadRequest, "unknown_field", "this field does not belong to this grant_type", &name, nil)
}

func (s *Service) writeGrant(w http.ResponseWriter, g tokenGrant) {
	u := tokenUser{ID: g.User.ID, Login: g.User.Login}
	if g.User.Name != "" {
		u.Name = &g.User.Name
	}
	api.JSON(w, http.StatusOK, tokenAnswer{
		AccessToken:  g.Access,
		TokenType:    "Bearer",
		ExpiresIn:    int(AccessTokenTTL / time.Second),
		RefreshToken: g.Refresh,
		User:         u,
	})
}

type revokeRequest struct {
	Token *string `json:"token"`
}

// revokeAPI always answers 204, also for an unknown token (RFC 7009 2.2).
func (s *Service) revokeAPI(w http.ResponseWriter, r *http.Request) {
	var req revokeRequest
	if !api.ReadJSON(w, r, api.SmallBody, &req) {
		return
	}
	if req.Token == nil || *req.Token == "" {
		api.Invalid(w, "token", "token is required")
		return
	}
	userID, err := s.tokens.revokeToken(r.Context(), *req.Token)
	if err != nil {
		s.log.Error("revoke", "err", err)
		api.Error(w, http.StatusInternalServerError, "internal", "the hub could not revoke the token")
		return
	}
	if userID != "" {
		s.audit("token_revoked", "user", userID, "by", "client", "remote", s.clientAddr(r))
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// clientAddr is the address of the client. It starts at the TCP peer and, while that is one
// of the hub's proxies (FLAGMAN_HUB_TRUSTED_PROXIES or FLAGMAN_HUB_REVERSE_PROXIES), steps
// back through X-Forwarded-For from its end: each proxy appends the address it got the request
// from, and whatever comes before the first address no proxy of ours added, anyone can send.
func (s *Service) clientAddr(r *http.Request) string {
	host := peer(r)
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	addr = addr.Unmap().WithZone("")
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0 && s.isProxy(addr); i-- {
		h := strings.TrimSpace(hops[i])
		if hp, _, err := net.SplitHostPort(h); err == nil {
			h = hp
		} else {
			h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
		}
		next, err := netip.ParseAddr(h)
		if err != nil {
			break
		}
		addr = next.Unmap().WithZone("")
	}
	return addr.String()
}

func (s *Service) isProxy(addr netip.Addr) bool {
	return inPrefixes(s.cfg.TrustedProxies, addr) || inPrefixes(s.cfg.ReverseProxies, addr)
}

// rateKey is what per-address limits count by: the address, or for IPv6 its /64, since one
// host usually holds a whole /64.
func rateKey(addr string) string {
	a, err := netip.ParseAddr(addr)
	if err != nil || !a.Is6() || a.Is4In6() {
		return addr
	}
	p, _ := a.Prefix(64)
	return p.String()
}

// ---- the pages ----

var tokenPages = template.Must(template.New("pages").Funcs(template.FuncMap{
	"when": func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") },
}).Parse(`
{{define "head"}}<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>{{.}} - Flagman hub</title>
<link rel="stylesheet" href="/hub.css">
</head>
<body>
<main class="signin">
  <h1>{{.}}</h1>
{{end}}
{{define "foot"}}</main>
</body>
</html>
{{end}}

{{define "device"}}{{template "head" "Sign in fm"}}
{{- if .Error}}
  <p class="error" role="alert">{{.Error}}</p>
{{- end}}
{{- if .Done}}
  <p>{{.Done}}</p>
  <p class="hint">You can close this page.</p>
{{- else if .Blocked}}
{{- else if .Code}}
  <p>A terminal asks to sign in to this hub as <strong>@{{.User.Login}}</strong>{{if .User.Name}} ({{.User.Name}}){{end}}.
  Whoever holds this sign-in can read every graph on the hub and write as you.</p>
  <dl class="device">
    <dt>Code</dt><dd><strong>{{.CodeShown}}</strong></dd>
    <dt>Requested</dt><dd>{{when .Code.CreatedAt}}</dd>
    <dt>From address</dt><dd>{{.Code.ClientAddr}}</dd>
    <dt>Client</dt><dd>{{if .Code.Client}}{{.Code.Client}}{{else}}unknown{{end}}</dd>
  </dl>
  <p><strong>Confirm only a sign-in you have just started with <code>fm hub login</code> in your own
  terminal</strong>, and only if it shows the same code. If someone sent you this link, decline.</p>
  <form method="post" action="/device" class="actions">
    <input type="hidden" name="code" value="{{.CodeShown}}">
    <button type="submit" name="action" value="approve">Confirm</button>
    <button type="submit" name="action" value="deny">Decline</button>
  </form>
{{- else}}
  <p>Enter the code that <code>fm hub login</code> shows in your terminal.</p>
  <form method="post" action="/device" class="code">
    <input type="hidden" name="action" value="check">
    <label>Code
      <input type="text" name="code" value="{{.Typed}}" autocomplete="off" autocapitalize="characters"
        spellcheck="false" maxlength="32" required autofocus></label>
    <button type="submit">Continue</button>
  </form>
{{- end}}
  <p class="hint"><a href="/tokens">Your sign-ins of fm</a></p>
{{template "foot"}}{{end}}

{{define "tokens"}}{{template "head" "Sign-ins of fm"}}
{{- if .Error}}
  <p class="error" role="alert">{{.Error}}</p>
{{- end}}
{{- if .Notice}}
  <p class="notice" role="status">{{.Notice}}</p>
{{- end}}
  <p>Signed in as <strong>@{{.User.Login}}</strong>. Each line is a computer where <code>fm hub login</code>
  signed in as you. Revoke the ones you do not recognise or no longer use; fm there stops at once.</p>
{{- if .Tokens}}
  <table class="tokens">
    <thead><tr><th>Client</th><th>Address</th><th>Signed in</th><th>Last used</th><th>Ends</th><th></th></tr></thead>
    <tbody>
    {{- range .Tokens}}
    <tr>
      <td>{{if .Client}}{{.Client}}{{else}}unknown{{end}}</td>
      <td>{{.ClientAddr}}</td>
      <td>{{when .CreatedAt}}</td>
      <td>{{when .LastUsedAt}}</td>
      <td>{{when .ExpiresAt}}</td>
      <td><form method="post" action="/tokens/revoke"><input type="hidden" name="id" value="{{.ID}}"><button type="submit">Revoke</button></form></td>
    </tr>
    {{- end}}
    </tbody>
  </table>
  <form method="post" action="/tokens/revoke"><input type="hidden" name="all" value="1"><button type="submit">Revoke all</button></form>
{{- else}}
  <p class="hint">No sign-ins of fm.</p>
{{- end}}
{{- if .Admin}}
  <h2>Everyone</h2>
  {{- if .Holders}}
  <table class="tokens">
    <thead><tr><th>Person</th><th>Sign-ins</th><th></th></tr></thead>
    <tbody>
    {{- range .Holders}}
    <tr>
      <td>@{{.User.Login}}{{if .User.Name}} ({{.User.Name}}){{end}}</td>
      <td>{{.Tokens}}</td>
      <td><form method="post" action="/tokens/revoke-user"><input type="hidden" name="user" value="{{.User.ID}}"><button type="submit">Revoke all</button></form></td>
    </tr>
    {{- end}}
    </tbody>
  </table>
  {{- else}}
  <p class="hint">Nobody has signed in fm.</p>
  {{- end}}
{{- end}}
{{template "foot"}}{{end}}
`))

type devicePageData struct {
	Error     string
	Done      string
	Blocked   bool // the emergency admin: no form
	User      User
	Code      *deviceCode
	CodeShown string
	Typed     string
}

func (s *Service) renderPage(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := tokenPages.ExecuteTemplate(w, name, data); err != nil {
		s.log.Error("render page", "page", name, "err", err)
	}
}

// webUser returns the person of a web request, or sends the browser to sign in. Pages for
// fm's sign-ins are for people in a browser only: a bearer token cannot manage tokens.
func (s *Service) webUser(w http.ResponseWriter, r *http.Request, next string) (User, bool) {
	id := FromContext(r.Context())
	if id.Kind == Web {
		return id.User, true
	}
	if id.Kind == Bearer || r.Method != http.MethodGet {
		http.Error(w, "sign in on the hub's pages first", http.StatusForbidden)
		return User{}, false
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/signin?next="+url.QueryEscape(next), http.StatusSeeOther)
	return User{}, false
}

// isLocal reports whether the person is the emergency admin, who cannot sign fm in: its
// sessions end when the hub restarts, and a token would outlive them.
func (s *Service) isLocal(r *http.Request, user User) (bool, error) {
	var issuer string
	err := s.users.db.QueryRowContext(r.Context(), "SELECT issuer FROM users WHERE id = ?", user.ID).Scan(&issuer)
	return issuer == issuerLocal, err
}

func (s *Service) devicePage(w http.ResponseWriter, r *http.Request) {
	typed := normalizeUserCode(r.URL.Query().Get("code"))
	next := "/device"
	if typed != "" {
		next += "?code=" + formatUserCode(typed)
	}
	user, ok := s.webUser(w, r, next)
	if !ok {
		return
	}
	d := devicePageData{User: user, Typed: formatUserCode(typed)}
	if local, err := s.isLocal(r, user); err != nil || local {
		d.Error, d.Blocked = "The emergency admin cannot sign in fm. Sign in through SSO.", true
		if err != nil {
			s.log.Error("device page", "err", err)
			d.Error = "The hub could not read its database. Try again."
		}
	}
	s.renderPage(w, http.StatusOK, "device", d)
}

func (s *Service) deviceForm(w http.ResponseWriter, r *http.Request) {
	user, ok := s.webUser(w, r, "/device")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		s.renderPage(w, http.StatusBadRequest, "device", devicePageData{User: user, Error: "The form could not be read."})
		return
	}
	d := devicePageData{User: user, Typed: r.PostForm.Get("code")}
	if len(d.Typed) > 32 {
		d.Typed = ""
	}
	if local, err := s.isLocal(r, user); err != nil || local {
		if err != nil {
			s.log.Error("device page", "err", err)
		}
		d.Error, d.Blocked = "The emergency admin cannot sign in fm. Sign in through SSO.", true
		s.renderPage(w, http.StatusForbidden, "device", d)
		return
	}
	// Only people who signed in reach this form, so the limit is per person.
	addr := s.clientAddr(r)
	if !s.codeEntries.allow(user.ID, s.now()) {
		d.Error = "Too many codes entered. Wait 15 minutes and try again."
		s.renderPage(w, http.StatusTooManyRequests, "device", d)
		return
	}
	code := normalizeUserCode(r.PostForm.Get("code"))
	if code == "" {
		d.Error = "A code is 8 letters, like WDJB-MJHT. Check it in your terminal."
		s.renderPage(w, http.StatusBadRequest, "device", d)
		return
	}
	notWaiting := "No sign-in is waiting for this code. It may have expired or been used: run fm hub login again."
	action := r.PostForm.Get("action")
	switch action {
	case "check":
		dc, ok, err := s.tokens.pendingDevice(r.Context(), code)
		if err != nil {
			s.log.Error("device page: look up code", "err", err)
			d.Error = "The hub could not read its database. Try again."
			s.renderPage(w, http.StatusInternalServerError, "device", d)
			return
		}
		if !ok {
			d.Error = notWaiting
			s.renderPage(w, http.StatusNotFound, "device", d)
			return
		}
		d.Code, d.CodeShown = &dc, formatUserCode(code)
		s.renderPage(w, http.StatusOK, "device", d)
	case "approve", "deny":
		ok, err := s.tokens.decideDevice(r.Context(), code, user.ID, action == "approve")
		if err != nil {
			s.log.Error("device page: decide", "err", err)
			d.Error = "The hub could not save your answer. Try again."
			s.renderPage(w, http.StatusInternalServerError, "device", d)
			return
		}
		if !ok {
			d.Error = notWaiting
			s.renderPage(w, http.StatusNotFound, "device", d)
			return
		}
		if action == "approve" {
			s.audit("device_approved", "user", user.ID, "login", user.Login, "remote", addr)
			d.Done = "Confirmed. fm in your terminal is signing in as @" + user.Login + "."
		} else {
			s.audit("device_denied", "user", user.ID, "login", user.Login, "remote", addr)
			d.Done = "Declined. Nobody was signed in with this code."
		}
		s.renderPage(w, http.StatusOK, "device", d)
	default:
		d.Error = "The form could not be read."
		s.renderPage(w, http.StatusBadRequest, "device", d)
	}
}

type tokensPageData struct {
	Error   string
	Notice  string
	User    User
	Tokens  []tokenInfo
	Admin   bool
	Holders []holder
}

func (s *Service) tokensPage(w http.ResponseWriter, r *http.Request) {
	user, ok := s.webUser(w, r, "/tokens")
	if !ok {
		return
	}
	d := tokensPageData{User: user, Admin: FromContext(r.Context()).Admin()}
	switch r.URL.Query().Get("done") {
	case "one":
		d.Notice = "Revoked."
	case "all":
		d.Notice = "All your sign-ins of fm are revoked."
	case "user":
		d.Notice = "All sign-ins of that person are revoked."
	case "none":
		d.Notice = "Nothing to revoke: that sign-in has already ended."
	}
	var err error
	if d.Tokens, err = s.tokens.list(r.Context(), user.ID); err == nil && d.Admin {
		d.Holders, err = s.tokens.holders(r.Context())
	}
	if err != nil {
		s.log.Error("tokens page", "err", err)
		s.renderPage(w, http.StatusInternalServerError, "tokens", tokensPageData{User: user,
			Error: "The hub could not read its database. Try again."})
		return
	}
	s.renderPage(w, http.StatusOK, "tokens", d)
}

func (s *Service) tokensRevoke(w http.ResponseWriter, r *http.Request) {
	user, ok := s.webUser(w, r, "/tokens")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	done := "none"
	if r.PostForm.Get("all") == "1" {
		n, err := s.tokens.revokeAll(r.Context(), user.ID)
		if err != nil {
			s.log.Error("revoke all", "err", err)
			http.Error(w, "the hub could not revoke the sign-ins", http.StatusInternalServerError)
			return
		}
		s.audit("token_revoked", "user", user.ID, "by", user.ID, "count", n)
		done = "all"
	} else {
		id := r.PostForm.Get("id")
		ok, err := s.tokens.revokeID(r.Context(), user.ID, id)
		if err != nil {
			s.log.Error("revoke", "err", err)
			http.Error(w, "the hub could not revoke the sign-in", http.StatusInternalServerError)
			return
		}
		if ok {
			s.audit("token_revoked", "user", user.ID, "by", user.ID, "token", id)
			done = "one"
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/tokens?done="+done, http.StatusSeeOther)
}

func (s *Service) tokensRevokeUser(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.webUser(w, r, "/tokens")
	if !ok {
		return
	}
	if !FromContext(r.Context()).Admin() {
		http.Error(w, "only an admin may revoke someone else's sign-ins", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	target := r.PostForm.Get("user")
	n, err := s.tokens.revokeAll(r.Context(), target)
	if err != nil {
		s.log.Error("revoke user", "err", err)
		http.Error(w, "the hub could not revoke the sign-ins", http.StatusInternalServerError)
		return
	}
	done := "none"
	if n > 0 {
		s.audit("token_revoked", "user", target, "by", admin.ID, "by_login", admin.Login, "count", n)
		done = "user"
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/tokens?done="+done, http.StatusSeeOther)
}
