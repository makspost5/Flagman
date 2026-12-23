package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

type pageData struct {
	Error     string
	User      *User
	Via       string
	OIDC      bool
	Proxy     bool
	Emergency bool
	Local     bool
	Opened    bool   // the local hub has just opened the default browser
	Confirm   string // the code of the link it opened: ask before signing this browser in
	Next      string
}

func (d pageData) None() bool { return !d.OIDC && !d.Proxy && !d.Emergency && !d.Local }

// Refused: the page turns away someone the allowlist keeps out. They did come through the
// proxy, so the page does not send them there again.
func (d pageData) Refused() bool { return d.Error == notAllowed }

// ErrorRu is the Russian text of Error for the page's script, when there is one.
func (d pageData) ErrorRu() string {
	switch d.Error {
	case notAllowed:
		return notAllowedRu
	case openTooOften:
		return openTooOftenRu
	case openFailed:
		return openFailedRu
	case linkUsed:
		return linkUsedRu
	}
	return ""
}

var page = template.Must(template.New("signin").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="same-origin">
<title>Sign in - Flagman hub</title>
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<link rel="stylesheet" href="/hub.css">
<link rel="stylesheet" href="/profile.css">
<script src="/profile.js" defer></script>
</head>
<body>
<main class="signin">
  <header class="mast">
    <a href="/"><strong><img src="/favicon.svg" alt="">Flagman</strong></a>
    <button id="profile" type="button" aria-haspopup="dialog" hidden></button>
  </header>
  <h1 data-ru="{{if .User}}Ваш профиль{{else}}Вход в хаб{{end}}">{{if .User}}Your profile{{else}}Sign in to Flagman hub{{end}}</h1>
{{- if .Error}}
  <p class="error" role="alert"{{with .ErrorRu}} data-ru="{{.}}"{{end}}>{{.Error}}</p>
{{- end}}
{{- if .User}}
  <p><span data-ru="Вы вошли как">Signed in as</span> <strong>@{{.User.Login}}</strong>{{if .User.Name}} ({{.User.Name}}){{end}}, <span data-ru="роль">role</span> <strong>{{.User.Role}}</strong>.</p>
  <p><a href="{{.Next}}" class="button" data-ru="Продолжить">Continue</a> <a href="/tokens" data-ru="Подключения fm">Sign-ins of fm</a></p>
  {{- if eq .Via "session"}}
  <form method="post" action="/auth/signout"><button type="submit" data-ru="Выйти">Sign out</button></form>
  {{- else if eq .Via "proxy"}}
  <p class="hint" data-ru="Вы вошли через прокси вашей компании. Для выхода используйте его настройки.">You are signed in by the company's sign-in proxy; sign out there.</p>
  {{- end}}
{{- else}}
  {{- if .OIDC}}
  <p><a class="button" href="/auth/oidc?next={{.Next}}" data-ru="Войти через SSO">Sign in with SSO</a></p>
  {{- end}}
  {{- if and .Proxy (not .Refused)}}
  <p class="hint" data-ru="Для входа откройте хаб по обычному адресу вашей компании.">This hub signs people in through the company's sign-in proxy. Open it by the hub's usual address.</p>
  {{- end}}
  {{- if .Confirm}}
  <p data-ru="Войти в локальный хаб в этом браузере? Продолжайте, только если вы сами только что нажали «Войти» на странице хаба.">Sign this browser in to your local hub? Continue only if you have just pressed Sign in on the hub's page.</p>
  <form method="post" action="/auth/local">
    <input type="hidden" name="code" value="{{.Confirm}}">
    <button type="submit" data-ru="Войти в этом браузере">Sign this browser in</button>
  </form>
  {{- else if .Local}}
  {{- if .Opened}}
  <p role="status" data-ru="Продолжите в новой вкладке браузера по умолчанию, эту можно закрыть.">Continue in the new tab of your default browser; you can close this one.</p>
  {{- end}}
  <form method="post" action="/auth/local">
    <input type="hidden" name="next" value="{{.Next}}">
    <button type="submit" data-ru="{{if .Opened}}Открыть ещё раз{{else}}Войти{{end}}">{{if .Opened}}Open again{{else}}Sign in{{end}}</button>
  </form>
  {{- if .Opened}}
  <p class="hint" data-ru="Ничего не открылось? Выполните в терминале fm hub open.">Nothing opened? Run <code>fm hub open</code> in a terminal.</p>
  {{- else}}
  <p class="hint" data-ru="Вход откроется в браузере по умолчанию. Если он не открылся, выполните в терминале fm hub open.">The sign-in opens in your default browser. If it does not, run <code>fm hub open</code> in a terminal.</p>
  {{- end}}
  {{- end}}
  {{- if .Emergency}}
  <form method="post" action="/auth/emergency" class="emergency">
    <input type="hidden" name="next" value="{{.Next}}">
    <label><span data-ru="Пароль аварийного доступа">Emergency admin password</span>
      <input type="password" name="password" autocomplete="current-password" required></label>
    <button type="submit" data-ru="Войти как администратор">Sign in as admin</button>
  </form>
  {{- end}}
  {{- if .None}}
  <p data-ru="Вход в хаб не настроен. Обратитесь к администратору.">Sign-in is not set up on this hub. The administrator configures it with the FLAGMAN_HUB_OIDC_*,
  FLAGMAN_HUB_TRUSTED_PROXIES or FLAGMAN_HUB_EMERGENCY_PASSWORD settings.</p>
  {{- end}}
{{- end}}
</main>
</body>
</html>
`))

func (s *Service) render(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	s.write(w, status, s.pageData(r, errMsg))
}

func (s *Service) pageData(r *http.Request, errMsg string) pageData {
	d := pageData{
		Error:     errMsg,
		OIDC:      s.oidc != nil,
		Proxy:     len(s.cfg.TrustedProxies) > 0,
		Emergency: s.cfg.EmergencyPassword != "",
		Local:     s.cfg.Local != nil,
		Opened:    errMsg == "" && r.URL.Query().Get("opened") == "1",
		Next:      safeNext(r.URL.Query().Get("next")),
	}
	if id := FromContext(r.Context()); id.Kind == Web {
		d.User, d.Via = &id.User, id.Via
	}
	return d
}

func (s *Service) write(w http.ResponseWriter, status int, d pageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = page.Execute(w, d)
}

// notAllowed is the refusal page's text for someone the allowlist keeps out. It says nothing
// about who is on the list.
const (
	notAllowed = "Your account is not allowed to sign in to this hub. If you should have access, " +
		"ask the hub's administrator to add you."
	notAllowedRu = "Вашей учётной записи вход в этот хаб не разрешён. Если доступ вам нужен, " +
		"попросите администратора хаба добавить вас."
)

// SignInPage serves GET /signin: the sign-in page; shows who is signed in. On the local hub a
// link of its own pages with go=1 signs in without another click.
func (s *Service) SignInPage(w http.ResponseWriter, r *http.Request) {
	if FromContext(r.Context()).Refused {
		s.render(w, r, http.StatusForbidden, notAllowed)
		return
	}
	if s.cfg.Local != nil && localGo(r) {
		s.openLocal(w, r, safeNext(r.URL.Query().Get("next")))
		return
	}
	s.render(w, r, http.StatusOK, "")
}

// StartOIDC serves GET /auth/oidc: starts the OIDC sign-in.
func (s *Service) StartOIDC(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		s.render(w, r, http.StatusNotFound, "Sign-in through SSO is not set up on this hub.")
		return
	}
	m, err := s.oidc.metadata(r.Context())
	if err != nil {
		s.log.Warn("sign-in: identity provider", "err", err)
		s.render(w, r, http.StatusBadGateway, "The identity provider did not answer. Try again in a minute; "+
			"if it keeps failing, tell the hub's administrator.")
		return
	}
	p := pendingSignIn{
		State:    randomToken(),
		Verifier: randomToken(),
		Nonce:    randomToken(),
		Next:     safeNext(r.URL.Query().Get("next")),
		Expires:  s.now().Add(signInTimeout).Unix(),
	}
	// The sign-in in progress lives in a sealed cookie of this browser, not on the hub: a
	// callback started in another browser (someone sends you their link) is refused, and
	// nobody can fill the hub's memory by starting sign-ins.
	http.SetCookie(w, &http.Cookie{
		Name:     s.cookieName("flagman_signin"),
		Value:    s.sealer.seal(p),
		Path:     "/",
		MaxAge:   int(signInTimeout / time.Second),
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.oidc.authURL(m, s.redirectURI, p.State, p.Nonce, p.Verifier), http.StatusFound)
}

// FinishOIDC serves GET /auth/callback: the identity provider sends the browser back here.
func (s *Service) FinishOIDC(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	state := q.Get("state")
	cookie, err := r.Cookie(s.cookieName("flagman_signin"))
	s.clearCookie(w, "flagman_signin")
	var p pendingSignIn

	switch {
	case state == "" || err != nil || !s.sealer.open(cookie.Value, &p) ||
		subtle.ConstantTimeCompare([]byte(p.State), []byte(state)) != 1:
		s.audit("sign_in_failed", "method", "oidc", "reason", "state")
		s.render(w, r, http.StatusBadRequest, "This sign-in link is not from this browser or has been used. Sign in again.")
		return
	case s.now().Unix() > p.Expires:
		s.audit("sign_in_failed", "method", "oidc", "reason", "timeout")
		s.render(w, r, http.StatusBadRequest, "The sign-in took too long. Sign in again.")
		return
	case q.Get("error") != "":
		s.audit("sign_in_failed", "method", "oidc", "reason", "idp", "error", clip(q.Get("error"), 64))
		s.render(w, r, http.StatusForbidden, "The identity provider did not sign you in ("+clip(q.Get("error"), 64)+").")
		return
	case q.Get("code") == "":
		s.render(w, r, http.StatusBadRequest, "The identity provider sent no code. Sign in again.")
		return
	}

	c, err := s.oidc.exchange(r.Context(), q.Get("code"), s.redirectURI, p.Verifier, p.Nonce)
	if err != nil {
		var idp errIdP
		s.audit("sign_in_failed", "method", "oidc", "reason", "token", "err", err.Error())
		if errors.As(err, &idp) {
			s.render(w, r, http.StatusBadGateway, "The identity provider did not complete the sign-in. Try again; "+
				"if it keeps failing, tell the hub's administrator.")
		} else {
			s.render(w, r, http.StatusForbidden, "The hub could not check the identity provider's answer. "+
				"Tell the hub's administrator.")
		}
		return
	}
	f := c.facts()
	s.warnNameOnly(s.access.nameOnlyAdmins([]facts{f}))
	if !s.access.allowed(s.oidc.cfg.Issuer, f) {
		// No session and no new person; sign-ins the hub still holds for them end.
		if err := s.refuse(r, "oidc", s.oidc.cfg.Issuer, c.Subject, c.Email, c.EmailVerified); err != nil {
			s.log.Error("sign-in: refuse", "err", err)
			s.render(w, r, http.StatusInternalServerError, "The hub could not save the sign-in. Try again.")
			return
		}
		// A sign-in replaces the browser's old session, a refused one too.
		if old, err := r.Cookie(s.cookieName("flagman_session")); err == nil && old.Value != "" {
			if err := s.users.endSession(r.Context(), old.Value); err != nil {
				s.log.Error("sign-in: end old session", "err", err)
			}
			s.clearCookie(w, "flagman_session")
		}
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, Identity{}))
		s.render(w, r, http.StatusForbidden, notAllowed)
		return
	}
	user, err := s.users.upsert(r.Context(), identity{
		Issuer:  s.oidc.cfg.Issuer,
		Subject: c.Subject,
		Login:   makeLogin(c.Username, c.Email),
		Name:    cleanName(c.Name),
		Role:    s.access.role(f),
		Facts:   &f,
	})
	if err != nil {
		s.log.Error("sign-in: store user", "err", err)
		s.render(w, r, http.StatusInternalServerError, "The hub could not save the sign-in. Try again.")
		return
	}
	s.startSession(w, r, user, "oidc", p.Next)
}

// Emergency serves POST /auth/emergency: sign-in as the emergency admin.
func (s *Service) Emergency(w http.ResponseWriter, r *http.Request) {
	if s.cfg.EmergencyPassword == "" {
		s.render(w, r, http.StatusNotFound, "The emergency admin is switched off on this hub.")
		return
	}
	// Signing a browser in is a change too: a form on another site must not sign the
	// visitor in as someone (login CSRF).
	if !s.sameOrigin(r) {
		http.Error(w, "the request did not come from the hub's own pages", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		s.render(w, r, http.StatusBadRequest, "The form could not be read.")
		return
	}
	next := safeNext(r.PostForm.Get("next"))
	r.URL.RawQuery = url.Values{"next": {next}}.Encode() // the page shown after a failure keeps it
	remote := s.clientAddr(r)
	ok, locked := s.checkEmergency(rateKey(remote), r.PostForm.Get("password"))
	if locked {
		s.audit("sign_in_failed", "method", "emergency", "reason", "locked", "remote", remote)
		s.render(w, r, http.StatusTooManyRequests, "Too many wrong passwords. Wait 15 minutes and try again.")
		return
	}
	if !ok {
		s.audit("sign_in_failed", "method", "emergency", "reason", "password", "remote", remote)
		s.render(w, r, http.StatusForbidden, "Wrong password.")
		return
	}
	user, err := s.users.upsert(r.Context(), identity{
		Issuer: issuerLocal, Subject: subjectAdmin, Login: "admin", Name: "Emergency admin", Role: Admin,
	})
	if err != nil {
		s.log.Error("sign-in: store user", "err", err)
		s.render(w, r, http.StatusInternalServerError, "The hub could not save the sign-in. Try again.")
		return
	}
	s.startSession(w, r, user, "emergency", next)
}

func (s *Service) startSession(w http.ResponseWriter, r *http.Request, user User, method, next string) {
	// A new sign-in replaces the browser's old session instead of leaving it valid.
	if old, err := r.Cookie(s.cookieName("flagman_session")); err == nil && old.Value != "" {
		if err := s.users.endSession(r.Context(), old.Value); err != nil {
			s.log.Error("sign-in: end old session", "err", err)
		}
	}
	token, err := s.users.newSession(r.Context(), user.ID, s.cfg.SessionTTL)
	if err != nil {
		s.log.Error("sign-in: store session", "err", err)
		s.render(w, r, http.StatusInternalServerError, "The hub could not save the sign-in. Try again.")
		return
	}
	s.setSessionCookie(w, token)
	s.audit("sign_in", "method", method, "user", user.ID, "login", user.Login, "role", string(user.Role),
		"remote", s.clientAddr(r))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Service) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.cookieName("flagman_session"),
		Value:    token,
		Path:     "/",
		MaxAge:   int(s.cfg.SessionTTL / time.Second),
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// SignOut serves POST /auth/signout: ends the browser's session.
func (s *Service) SignOut(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		http.Error(w, "the request did not come from the hub's own pages", http.StatusForbidden)
		return
	}
	if c, err := r.Cookie(s.cookieName("flagman_session")); err == nil && c.Value != "" {
		if err := s.users.endSession(r.Context(), c.Value); err != nil {
			s.log.Error("sign-out", "err", err)
			http.Error(w, "the hub could not end the session", http.StatusInternalServerError)
			return
		}
		if id := FromContext(r.Context()); id.Via == "session" {
			s.audit("sign_out", "user", id.User.ID, "login", id.User.Login)
		}
	}
	s.clearCookie(w, "flagman_session")
	http.Redirect(w, r, "/signin", http.StatusSeeOther)
}

func (s *Service) clearCookie(w http.ResponseWriter, base string) {
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(base), Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode,
	})
}

// safeNext keeps a return path on this hub: it must start with one slash and may not lead
// back into the sign-in. Anything else becomes "/".
func safeNext(next string) string {
	if next == "" || len(next) > 1024 || next[0] != '/' || strings.HasPrefix(next, "//") ||
		strings.HasPrefix(next, "/\\") {
		return "/"
	}
	for _, r := range next {
		if r == '\\' || unicode.IsControl(r) || unicode.IsSpace(r) {
			return "/"
		}
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/"
	}
	if u.Path == "/signin" || strings.HasPrefix(u.Path, "/auth/") {
		return "/"
	}
	return next
}
