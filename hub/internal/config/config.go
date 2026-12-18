// Package config reads the hub settings from environment variables and an optional file.
//
// Every setting has one name, used both as an environment variable and as a key in the
// config file (KEY=VALUE lines, the format of a systemd EnvironmentFile or a .env file).
// Environment variables win over the file. Any setting can instead be read from a file by
// setting NAME_FILE to its path (Docker and Kubernetes secrets); the value is the file's
// content without the trailing newline.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"strings"
)

// Prefix is shared by every setting.
const Prefix = "FLAGMAN_HUB_"

// Setting names.
const (
	KeyConfig   = Prefix + "CONFIG" // path to the config file; environment only
	KeyAddr     = Prefix + "ADDR"
	KeyMetrics  = Prefix + "METRICS_ADDR"
	KeyDataDir  = Prefix + "DATA_DIR"
	KeyBaseURL  = Prefix + "BASE_URL"
	KeyLogLevel = Prefix + "LOG_LEVEL"
	KeyTLSCert  = Prefix + "TLS_CERT_FILE"
	KeyTLSKey   = Prefix + "TLS_KEY_FILE"

	// Sign-in of people in the web (see hub/README.md, "Sign-in").
	KeyOIDCIssuer       = Prefix + "OIDC_ISSUER"
	KeyOIDCClientID     = Prefix + "OIDC_CLIENT_ID"
	KeyOIDCClientSecret = Prefix + "OIDC_CLIENT_SECRET"
	KeyOIDCScopes       = Prefix + "OIDC_SCOPES"
	KeyOIDCGroupsClaim  = Prefix + "OIDC_GROUPS_CLAIM"
	KeyTrustedProxies   = Prefix + "TRUSTED_PROXIES"
	KeyReverseProxies   = Prefix + "REVERSE_PROXIES"
	KeyAdmins           = Prefix + "ADMINS"
	KeyAdminGroups      = Prefix + "ADMIN_GROUPS"
	KeyAllowedEmails    = Prefix + "ALLOWED_EMAILS"
	KeyAllowedDomains   = Prefix + "ALLOWED_DOMAINS"
	KeyEmergencyPass    = Prefix + "EMERGENCY_PASSWORD"

	// The local mode: one person on their own machine (see hub/README.md, "Local mode").
	KeyLocal = Prefix + "LOCAL"
)

// MinEmergencyPassword is the shortest emergency admin password the hub accepts.
const MinEmergencyPassword = 16

// known lists the settings with their defaults. The config file may set only these.
var known = map[string]string{
	KeyAddr:     ":8080",
	KeyMetrics:  "",
	KeyDataDir:  "data",
	KeyBaseURL:  "",
	KeyLogLevel: "info",
	KeyTLSCert:  "",
	KeyTLSKey:   "",

	KeyOIDCIssuer:       "",
	KeyOIDCClientID:     "",
	KeyOIDCClientSecret: "",
	KeyOIDCScopes:       "openid profile email",
	KeyOIDCGroupsClaim:  "groups",
	KeyTrustedProxies:   "",
	KeyReverseProxies:   "",
	KeyAdmins:           "",
	KeyAdminGroups:      "",
	KeyAllowedEmails:    "",
	KeyAllowedDomains:   "",
	KeyEmergencyPass:    "",

	KeyLocal: "",
}

// Config is the resolved hub configuration.
type Config struct {
	Addr     string     // listen address, host:port
	Metrics  string     // separate listen address for /metrics; empty = /metrics on Addr
	DataDir  string     // directory with the database; the only place the hub writes to
	BaseURL  string     // public URL of the hub: links, cookies, the Origin check
	LogLevel slog.Level // debug, info, warn or error
	TLSCert  string     // certificate file; empty = plain HTTP behind a reverse proxy
	TLSKey   string     // key file for TLSCert

	OIDC              OIDC           // sign-in through the company's identity provider; off when Issuer is empty
	TrustedProxies    []netip.Prefix // addresses of the proxy whose user headers are trusted; empty = off
	ReverseProxies    []netip.Prefix // reverse proxies trusted only for X-Forwarded-For (the client address)
	Admins            []string       // IdP user names or e-mails that get the admin role
	AdminGroups       []string       // IdP groups whose members get the admin role
	AllowedEmails     []string       // verified e-mails that may sign in, lower case; see Allowlist
	AllowedDomains    []string       // e-mail domains whose verified addresses may sign in, lower case
	EmergencyPassword string         // password of the local emergency admin; empty = off

	// Local: the hub serves one person on this machine. It listens on a loopback address
	// only, signs its owner in with a key file and has no other way to sign in.
	Local bool
}

// OIDC is the OpenID Connect client of the hub.
type OIDC struct {
	Issuer       string   // issuer URL, exactly as the provider names itself
	ClientID     string   //
	ClientSecret string   // empty for a public client (PKCE only)
	Scopes       []string // always has openid
	GroupsClaim  string   // the ID token claim with the person's groups
}

// WebSignIn reports whether people can sign in to the web pages in any way.
func (c Config) WebSignIn() bool {
	return c.Local || c.OIDC.Issuer != "" || len(c.TrustedProxies) > 0 || c.EmergencyPassword != ""
}

// Allowlist reports whether the list of people who may sign in is on: then only they and the
// admins of FLAGMAN_HUB_ADMINS and FLAGMAN_HUB_ADMIN_GROUPS get in.
func (c Config) Allowlist() bool {
	return len(c.AllowedEmails) > 0 || len(c.AllowedDomains) > 0
}

// Load resolves the configuration. getenv is os.Getenv in production; environ lists the
// environment (os.Environ) and is used only to warn about unknown FLAGMAN_HUB_ variables.
func Load(getenv func(string) string, environ []string) (Config, []string, error) {
	var warnings []string

	file := map[string]string{}
	if path := getenv(KeyConfig); path != "" {
		var err error
		if file, err = readFile(path); err != nil {
			return Config{}, nil, err
		}
	}

	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(name, Prefix) || name == KeyConfig {
			continue
		}
		if !isKnown(name) {
			warnings = append(warnings, fmt.Sprintf("unknown setting %s is ignored", name))
		}
	}

	values := map[string]string{}
	for key, def := range known {
		v, err := lookup(key, getenv, file)
		if err != nil {
			return Config{}, nil, err
		}
		if v == "" {
			v = def
		}
		values[key] = v
	}

	level, err := parseLevel(values[KeyLogLevel])
	if err != nil {
		return Config{}, nil, err
	}
	c := Config{
		Addr:     values[KeyAddr],
		Metrics:  values[KeyMetrics],
		DataDir:  values[KeyDataDir],
		BaseURL:  strings.TrimRight(values[KeyBaseURL], "/"),
		LogLevel: level,
		TLSCert:  values[KeyTLSCert],
		TLSKey:   values[KeyTLSKey],
	}
	if c.Metrics != "" && c.Metrics == c.Addr {
		return Config{}, nil, fmt.Errorf("%s must differ from %s", KeyMetrics, KeyAddr)
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return Config{}, nil, fmt.Errorf("%s and %s must be set together", KeyTLSCert, KeyTLSKey)
	}
	if c.BaseURL != "" {
		if err := checkBaseURL(c.BaseURL); err != nil {
			return Config{}, nil, err
		}
	}
	if err := localMode(&c, values); err != nil {
		return Config{}, nil, err
	}
	if err := signIn(&c, values); err != nil {
		return Config{}, nil, err
	}
	return c, warnings, nil
}

// localMode reads FLAGMAN_HUB_LOCAL. The local mode must never be reachable from the
// network: the hub listens on a literal loopback address, the base URL is that address over
// http, and every setting that lets anyone else in (another way to sign in, proxies, TLS for
// other machines, metrics on another address) is refused rather than ignored.
func localMode(c *Config, v map[string]string) error {
	switch strings.ToLower(strings.TrimSpace(v[KeyLocal])) {
	case "", "0", "false":
		return nil
	case "1", "true":
	default:
		return fmt.Errorf("%s must be 1 or 0", KeyLocal)
	}
	ap, err := netip.ParseAddrPort(c.Addr)
	if err != nil || !ap.Addr().IsLoopback() || ap.Port() == 0 {
		return fmt.Errorf("%s needs %s to be 127.0.0.1:PORT or [::1]:PORT, not %q", KeyLocal, KeyAddr, c.Addr)
	}
	for _, k := range []string{KeyOIDCIssuer, KeyOIDCClientID, KeyOIDCClientSecret, KeyTrustedProxies,
		KeyReverseProxies, KeyAdmins, KeyAdminGroups, KeyAllowedEmails, KeyAllowedDomains, KeyEmergencyPass,
		KeyTLSCert, KeyTLSKey} {
		if v[k] != "" {
			return fmt.Errorf("%s cannot be used with %s: the local hub has one owner and serves only this machine", k, KeyLocal)
		}
	}
	if c.Metrics != "" {
		m, err := netip.ParseAddrPort(c.Metrics)
		if err != nil || !m.Addr().IsLoopback() {
			return fmt.Errorf("%s with %s must be a loopback address such as 127.0.0.1:9090", KeyMetrics, KeyLocal)
		}
	}
	want := "http://" + ap.String()
	if c.BaseURL != "" && c.BaseURL != want {
		return fmt.Errorf("%s with %s must be %s or unset", KeyBaseURL, KeyLocal, want)
	}
	c.BaseURL = want
	c.Local = true
	return nil
}

// checkBaseURL accepts an http or https URL with a host and nothing after the path.
func checkBaseURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(s, "?") {
		return fmt.Errorf("%s must be an https:// or http:// URL without a user name, query or fragment", KeyBaseURL)
	}
	return nil
}

// signIn reads the sign-in settings. Any way of signing in to the web needs the base URL:
// the hub checks the Origin of web requests against it and builds the OIDC redirect URL
// from it, and never takes either from request headers.
func signIn(c *Config, v map[string]string) error {
	o := OIDC{
		Issuer:       v[KeyOIDCIssuer],
		ClientID:     v[KeyOIDCClientID],
		ClientSecret: v[KeyOIDCClientSecret],
		GroupsClaim:  strings.TrimSpace(v[KeyOIDCGroupsClaim]),
	}
	switch {
	case o.Issuer == "" && (o.ClientID != "" || o.ClientSecret != ""):
		return fmt.Errorf("%s is set but %s is not", KeyOIDCClientID, KeyOIDCIssuer)
	case o.Issuer != "" && o.ClientID == "":
		return fmt.Errorf("%s is set but %s is not", KeyOIDCIssuer, KeyOIDCClientID)
	case o.Issuer != "":
		if err := checkIssuer(o.Issuer); err != nil {
			return err
		}
		o.Scopes = []string{"openid"}
		for _, s := range strings.Fields(strings.ReplaceAll(v[KeyOIDCScopes], ",", " ")) {
			if s != "openid" {
				o.Scopes = append(o.Scopes, s)
			}
		}
		c.OIDC = o
	}

	for _, s := range list(v[KeyTrustedProxies]) {
		p, err := parsePrefix(s)
		if err != nil {
			return fmt.Errorf("%s: %q is not an IP address or CIDR range", KeyTrustedProxies, s)
		}
		c.TrustedProxies = append(c.TrustedProxies, p)
	}
	for _, s := range list(v[KeyReverseProxies]) {
		p, err := parsePrefix(s)
		if err != nil {
			return fmt.Errorf("%s: %q is not an IP address or CIDR range", KeyReverseProxies, s)
		}
		c.ReverseProxies = append(c.ReverseProxies, p)
	}
	c.Admins = list(v[KeyAdmins])
	c.AdminGroups = list(v[KeyAdminGroups])
	if err := allowlist(c, v); err != nil {
		return err
	}

	c.EmergencyPassword = v[KeyEmergencyPass]
	if c.EmergencyPassword != "" && len([]rune(c.EmergencyPassword)) < MinEmergencyPassword {
		return fmt.Errorf("%s must be at least %d characters long", KeyEmergencyPass, MinEmergencyPassword)
	}

	if c.WebSignIn() && c.BaseURL == "" {
		return fmt.Errorf("sign-in needs %s: the hub checks requests against it and builds "+
			"the sign-in redirect from it", KeyBaseURL)
	}
	return nil
}

// allowlist reads FLAGMAN_HUB_ALLOWED_EMAILS and FLAGMAN_HUB_ALLOWED_DOMAINS: entries are
// separated by commas or new lines (one per line suits a _FILE) and compared without case
// (ASCII only: an entry with other letters is an error, so that no Unicode case rule makes two
// addresses equal). A domain is the part after the @, matched exactly: example.com does not
// let in dev.example.com. An entry in the wrong list is an error rather than a silent mismatch.
func allowlist(c *Config, v map[string]string) error {
	for _, e := range list(strings.ReplaceAll(v[KeyAllowedEmails], "\n", ",")) {
		local, domain, ok := strings.Cut(e, "@")
		if !ok || local == "" || domain == "" || strings.Contains(domain, "@") || !plainASCII(e) ||
			strings.HasSuffix(domain, ".") || strings.HasPrefix(domain, ".") {
			return fmt.Errorf("%s: %q is not an e-mail address in ASCII; put domains into %s",
				KeyAllowedEmails, e, KeyAllowedDomains)
		}
		c.AllowedEmails = append(c.AllowedEmails, asciiLower(e))
	}
	for _, d := range list(strings.ReplaceAll(v[KeyAllowedDomains], "\n", ",")) {
		if strings.Contains(d, "@") {
			return fmt.Errorf("%s: %q has an @; give the domain alone, such as example.com, "+
				"and put e-mail addresses into %s", KeyAllowedDomains, d, KeyAllowedEmails)
		}
		d = strings.TrimSuffix(d, ".") // the root of DNS: example.com. is example.com
		if d == "" || !plainASCII(d) || strings.ContainsRune(d, '/') || strings.HasPrefix(d, ".") ||
			strings.HasSuffix(d, ".") {
			return fmt.Errorf("%s: %q is not a domain in ASCII, such as example.com", KeyAllowedDomains, d)
		}
		c.AllowedDomains = append(c.AllowedDomains, asciiLower(d))
	}
	return nil
}

// plainASCII: printable ASCII without spaces or commas.
func plainASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] >= 0x7f || s[i] == ',' {
			return false
		}
	}
	return true
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// checkIssuer wants https, except on the loopback address, where a test identity provider runs.
func checkIssuer(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%s must be the issuer URL, such as https://sso.example.com/realms/main", KeyOIDCIssuer)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && isLoopback(u.Hostname()) {
		return nil
	}
	return fmt.Errorf("%s must be an https:// URL (http:// is allowed only for localhost)", KeyOIDCIssuer)
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.IsLoopback()
}

// list splits a comma-separated setting, dropping blanks.
func list(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// parsePrefix takes an address (one host) or a CIDR range.
func parsePrefix(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		return p.Masked(), err
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// lookup returns a setting from, in order: KEY, KEY_FILE in the environment, KEY, KEY_FILE
// in the config file. Setting both KEY and KEY_FILE in the same place is an error.
func lookup(key string, getenv func(string) string, file map[string]string) (string, error) {
	sources := []struct {
		where string
		get   func(string) string
	}{
		{"environment", getenv},
		{"config file", func(k string) string { return file[k] }},
	}
	for _, s := range sources {
		v, path := s.get(key), s.get(key+"_FILE")
		switch {
		case v != "" && path != "":
			return "", fmt.Errorf("%s and %s_FILE are both set in the %s; keep one", key, key, s.where)
		case path != "":
			b, err := os.ReadFile(path)
			if err != nil {
				return "", fmt.Errorf("%s_FILE: %w", key, err)
			}
			return strings.TrimRight(string(b), "\r\n"), nil
		case v != "":
			return v, nil
		}
	}
	return "", nil
}

// readFile parses KEY=VALUE lines. Blank lines and lines starting with # are skipped;
// a value may be wrapped in single or double quotes. There are no inline comments: a # after
// the value is part of it. Unknown keys are an error, so a typo does not silently fall back
// to a default.
func readFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("config file: %w", err)
	}
	defer f.Close()

	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		raw := sc.Text()
		if n == 1 {
			raw = strings.TrimPrefix(raw, "\uFEFF") // BOM from Windows editors
		}
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		if !ok || key == "" {
			return nil, fmt.Errorf("%s:%d: expected KEY=VALUE", path, n)
		}
		if !isKnown(key) {
			return nil, fmt.Errorf("%s:%d: unknown setting %s (known: %s)", path, n, key, knownNames())
		}
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		}
		out[key] = val
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("config file: %w", err)
	}
	return out, nil
}

// isKnown reports whether name is a setting or its _FILE form. Some settings end in _FILE
// themselves (FLAGMAN_HUB_TLS_CERT_FILE), so the plain name is checked first.
func isKnown(name string) bool {
	if _, ok := known[name]; ok {
		return true
	}
	base, isFile := strings.CutSuffix(name, "_FILE")
	_, ok := known[base]
	return isFile && ok
}

func parseLevel(s string) (slog.Level, error) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(s)); err != nil {
		return 0, errors.New(KeyLogLevel + " must be debug, info, warn or error")
	}
	return l, nil
}

func knownNames() string {
	names := make([]string, 0, len(known))
	for k := range known {
		names = append(names, k)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
