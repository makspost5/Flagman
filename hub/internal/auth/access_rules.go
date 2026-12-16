package auth

import (
	"strings"
)

// Who may sign in and who is admin: pure decisions, without I/O. The settings are
// FLAGMAN_HUB_ADMINS, FLAGMAN_HUB_ADMIN_GROUPS, FLAGMAN_HUB_ALLOWED_EMAILS and
// FLAGMAN_HUB_ALLOWED_DOMAINS (see hub/README.md, "Sign-in").

// facts is what a sign-in said about a person that decides their role and whether they may
// sign in. The hub stores it with the person (users.facts), so that at start it can decide
// again for the settings of this start, without the identity provider.
type facts struct {
	// Email is the person's e-mail if the identity provider verified it, else empty. Many
	// providers let people type any address into their profile.
	Email string `json:"email,omitempty"`
	// Names are the user names (the IdP user name; with the trusted proxy also the user
	// header). They match FLAGMAN_HUB_ADMINS entries without an @ only.
	Names []string `json:"names,omitempty"`
	// Groups are compared with FLAGMAN_HUB_ADMIN_GROUPS.
	Groups []string `json:"groups,omitempty"`
	// HD is Google's hosted domain claim: the Google Workspace domain the account belongs
	// to. Empty for personal Google accounts, even when their e-mail is at a company domain.
	HD string `json:"hd,omitempty"`
}

// access is the part of the settings these decisions need.
type access struct {
	Admins         []string
	AdminGroups    []string
	AllowedEmails  []string // lower case (ASCII)
	AllowedDomains []string // lower case (ASCII)
}

// listOn reports whether the allowlist is on: either setting has an entry.
func (a access) listOn() bool { return len(a.AllowedEmails) > 0 || len(a.AllowedDomains) > 0 }

// How a person is admin.
const (
	adminNone  = ""
	adminEmail = "email" // a FLAGMAN_HUB_ADMINS entry with an @, by the verified e-mail
	adminName  = "name"  // a FLAGMAN_HUB_ADMINS entry without an @, by a user name
	adminGroup = "group" // FLAGMAN_HUB_ADMIN_GROUPS
)

// adminBy tells how the person is admin, if at all. An entry of FLAGMAN_HUB_ADMINS with an @
// matches only the verified e-mail, never a user name: on many providers people pick their
// user names, and some free them for others to take. An entry without an @ matches a user
// name, without case. Group paths from Keycloak ("/admins") match the group name with or
// without the leading slash.
func (a access) adminBy(f facts) string {
	email := normalEmail(f.Email)
	by := adminNone
	for _, admin := range a.Admins {
		if strings.Contains(admin, "@") {
			if email != "" && asciiLower(strings.TrimSpace(admin)) == email {
				return adminEmail
			}
			continue
		}
		want := asciiLower(strings.TrimSpace(admin))
		for _, n := range f.Names {
			if n != "" && asciiLower(n) == want {
				by = adminName
			}
		}
	}
	for _, admin := range a.AdminGroups {
		for _, g := range f.Groups {
			if strings.TrimPrefix(admin, "/") == strings.TrimPrefix(g, "/") {
				return adminGroup
			}
		}
	}
	return by
}

// nameOnlyAdmins are the FLAGMAN_HUB_ADMINS entries with an @ that match no verified e-mail
// of these people but equal one of their user names: before 2.0.0 such an entry matched the
// user name (a UPN of Entra ID or ADFS), and now it makes nobody admin.
func (a access) nameOnlyAdmins(people []facts) []string {
	var out []string
	for _, admin := range a.Admins {
		if !strings.Contains(admin, "@") {
			continue
		}
		want := asciiLower(strings.TrimSpace(admin))
		byEmail, byName := false, false
		for _, f := range people {
			if normalEmail(f.Email) == want {
				byEmail = true
			}
			for _, n := range f.Names {
				if asciiLower(n) == want {
					byName = true
				}
			}
		}
		if byName && !byEmail {
			out = append(out, admin)
		}
	}
	return out
}

// role is admin for the admins of the settings, member for everyone else.
func (a access) role(f facts) Role {
	if a.adminBy(f) != adminNone {
		return Admin
	}
	return Member
}

// allowed reports whether a person who signed in at issuer may get in. With the list off,
// everyone the identity provider signs in may. With it on: admins by verified e-mail or by
// group always; then a verified e-mail on FLAGMAN_HUB_ALLOWED_EMAILS or in a domain of
// FLAGMAN_HUB_ALLOWED_DOMAINS. User names never let anyone in, an admin's included: on a
// public provider people choose their names. With Google a domain matches only the account's
// Workspace domain (the hd claim): a personal Google account can be made with any address
// its owner can receive mail at, and Google marks that address verified.
func (a access) allowed(issuer string, f facts) bool {
	if !a.listOn() {
		return true
	}
	if by := a.adminBy(f); by == adminEmail || by == adminGroup {
		return true
	}
	email := normalEmail(f.Email)
	if email == "" {
		return false
	}
	for _, e := range a.AllowedEmails {
		if e == email {
			return true
		}
	}
	domain := email[strings.LastIndexByte(email, '@')+1:]
	if isGoogle(issuer) {
		domain = asciiLower(strings.TrimSpace(f.HD))
		if domain == "" || !isASCII(domain) {
			return false
		}
	}
	for _, d := range a.AllowedDomains {
		if d == domain {
			return true
		}
	}
	return false
}

// normalEmail is the e-mail in lower case, or "" when it cannot match any entry: not ASCII,
// or not one @ between a local part and a domain.
func normalEmail(s string) string {
	s = strings.TrimSpace(s)
	if !isASCII(s) || strings.Count(s, "@") != 1 || strings.ContainsAny(s, " \t,") {
		return ""
	}
	at := strings.IndexByte(s, '@')
	if at == 0 || at == len(s)-1 {
		return ""
	}
	return asciiLower(s)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// asciiLower lowers A-Z only, so that no Unicode case rule makes two addresses equal.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// googleIssuer is Google's issuer, whose ID tokens carry the hd claim.
const googleIssuer = "https://accounts.google.com"

// publicIssuers are identity providers where anyone can make an account. With one of them
// and no allowlist, everyone on the internet could sign in, so the hub does not start.
var publicIssuers = []string{
	googleIssuer,
	"https://gitlab.com",
	// Microsoft's tenant of personal accounts (outlook.com, hotmail.com, live.com)
	"https://login.microsoftonline.com/9188040d-6c67-4c5b-b112-36a304b66dad/v2.0",
}

func sameIssuer(a, b string) bool {
	return strings.EqualFold(strings.TrimRight(strings.TrimSpace(a), "/"), b)
}

// publicIssuer reports whether issuer is one of publicIssuers. A trailing slash and the case
// of the address do not hide it.
func publicIssuer(issuer string) bool {
	for _, p := range publicIssuers {
		if sameIssuer(issuer, p) {
			return true
		}
	}
	return false
}

func isGoogle(issuer string) bool { return sameIssuer(issuer, googleIssuer) }
