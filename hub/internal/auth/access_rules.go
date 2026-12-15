package auth

import (
	"strings"
)

// Who may sign in: pure decisions, without I/O. The settings are FLAGMAN_HUB_ALLOWED_EMAILS
// and FLAGMAN_HUB_ALLOWED_DOMAINS (see hub/README.md, "Sign-in").

// facts is what a sign-in said about a person that decides their role and whether they may
// sign in. The hub stores it with the person (users.facts), so that at start it can decide
// again for the settings of this start, without the identity provider.
type facts struct {
	// Email is the person's e-mail if the identity provider verified it, else empty. Many
	// providers let people type any address into their profile.
	Email string `json:"email,omitempty"`
	// Names are compared with FLAGMAN_HUB_ADMINS: the user name, and the verified e-mail.
	Names []string `json:"names,omitempty"`
	// Groups are compared with FLAGMAN_HUB_ADMIN_GROUPS.
	Groups []string `json:"groups,omitempty"`
}

// access is the part of the settings these decisions need.
type access struct {
	Admins         []string
	AdminGroups    []string
	AllowedEmails  []string // lower case
	AllowedDomains []string // lower case
}

// listOn reports whether the allowlist is on: either setting has an entry.
func (a access) listOn() bool { return len(a.AllowedEmails) > 0 || len(a.AllowedDomains) > 0 }

// role gives admin to the names in FLAGMAN_HUB_ADMINS (compared without case) and to the
// members of FLAGMAN_HUB_ADMIN_GROUPS. Group paths from Keycloak ("/admins") match the
// group name with or without the leading slash.
func (a access) role(f facts) Role {
	for _, admin := range a.Admins {
		for _, n := range f.Names {
			if n != "" && strings.EqualFold(admin, n) {
				return Admin
			}
		}
	}
	for _, admin := range a.AdminGroups {
		for _, g := range f.Groups {
			if strings.TrimPrefix(admin, "/") == strings.TrimPrefix(g, "/") {
				return Admin
			}
		}
	}
	return Member
}

// allowed reports whether the person may sign in. With the list off, everyone the identity
// provider signs in may. With it on: the admins of the settings always, then a verified
// e-mail on FLAGMAN_HUB_ALLOWED_EMAILS or in a domain of FLAGMAN_HUB_ALLOWED_DOMAINS.
// Only e-mails count, never user names: on a public provider people choose their names.
func (a access) allowed(f facts) bool {
	if !a.listOn() || a.role(f) == Admin {
		return true
	}
	email := strings.ToLower(strings.TrimSpace(f.Email))
	at := strings.LastIndexByte(email, '@')
	if at <= 0 || at == len(email)-1 {
		return false
	}
	for _, e := range a.AllowedEmails {
		if e == email {
			return true
		}
	}
	domain := email[at+1:]
	for _, d := range a.AllowedDomains {
		if d == domain {
			return true
		}
	}
	return false
}

// publicIssuers are identity providers where anyone can make an account. With one of them
// and no allowlist, everyone on the internet could sign in, so the hub does not start.
var publicIssuers = []string{
	"https://accounts.google.com",
	"https://gitlab.com",
	// Microsoft's tenant of personal accounts (outlook.com, hotmail.com, live.com)
	"https://login.microsoftonline.com/9188040d-6c67-4c5b-b112-36a304b66dad/v2.0",
}

// publicIssuer reports whether issuer is one of publicIssuers. A trailing slash and the case
// of the address do not hide it.
func publicIssuer(issuer string) bool {
	issuer = strings.TrimRight(strings.TrimSpace(issuer), "/")
	for _, p := range publicIssuers {
		if strings.EqualFold(issuer, p) {
			return true
		}
	}
	return false
}
