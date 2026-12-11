package auth

// The web pages of fm's sign-in: /device to confirm a device code, /tokens to see and
// revoke sign-ins.

import (
	"html/template"
	"net/http"
	"net/url"
	"time"
)

var tokenPages = template.Must(template.New("pages").Funcs(template.FuncMap{
	"when": func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") },
}).Parse(`
{{define "head"}}<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="same-origin">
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

// DevicePage serves GET /device: the person confirms a device sign-in.
func (s *Service) DevicePage(w http.ResponseWriter, r *http.Request) {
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
	if local, err := s.users.isLocal(r.Context(), user.ID); err != nil || local {
		d.Error, d.Blocked = "The emergency admin cannot sign in fm. Sign in through SSO.", true
		if err != nil {
			s.log.Error("device page", "err", err)
			d.Error = "The hub could not read its database. Try again."
		}
	}
	s.renderPage(w, http.StatusOK, "device", d)
}

// DeviceForm serves POST /device: approves or declines a device sign-in.
func (s *Service) DeviceForm(w http.ResponseWriter, r *http.Request) {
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
	if local, err := s.users.isLocal(r.Context(), user.ID); err != nil || local {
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
	switch action := r.PostForm.Get("action"); action {
	case "check":
		s.checkCode(w, r, d, code)
	case "approve", "deny":
		s.decideCode(w, r, d, code, action == "approve", addr)
	default:
		d.Error = "The form could not be read."
		s.renderPage(w, http.StatusBadRequest, "device", d)
	}
}

const notWaiting = "No sign-in is waiting for this code. It may have expired or been used: run fm hub login again."

// checkCode shows the person which fm, from where, waits for the code, before they approve.
func (s *Service) checkCode(w http.ResponseWriter, r *http.Request, d devicePageData, code string) {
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
}

// decideCode approves or declines the device sign-in waiting for code.
func (s *Service) decideCode(w http.ResponseWriter, r *http.Request, d devicePageData, code string, approve bool, addr string) {
	user := d.User
	ok, err := s.tokens.decideDevice(r.Context(), code, user.ID, approve)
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
	if approve {
		s.audit("device_approved", "user", user.ID, "login", user.Login, "remote", addr)
		d.Done = "Confirmed. fm in your terminal is signing in as @" + user.Login + "."
	} else {
		s.audit("device_denied", "user", user.ID, "login", user.Login, "remote", addr)
		d.Done = "Declined. Nobody was signed in with this code."
	}
	s.renderPage(w, http.StatusOK, "device", d)
}

type tokensPageData struct {
	Error   string
	Notice  string
	User    User
	Tokens  []tokenInfo
	Admin   bool
	Holders []holder
}

// TokensPage serves GET /tokens: the person's sign-ins of fm; admins also see everyone's.
func (s *Service) TokensPage(w http.ResponseWriter, r *http.Request) {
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

// TokensRevoke serves POST /tokens/revoke: revokes one or all of one's own sign-ins.
func (s *Service) TokensRevoke(w http.ResponseWriter, r *http.Request) {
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

// TokensRevokeUser serves POST /tokens/revoke-user: an admin revokes every sign-in of a person.
func (s *Service) TokensRevokeUser(w http.ResponseWriter, r *http.Request) {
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
