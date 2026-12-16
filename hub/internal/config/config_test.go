package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) (func(string) string, []string) {
	var list []string
	for k, v := range m {
		list = append(list, k+"="+v)
	}
	return func(k string) string { return m[k] }, list
}

func write(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func load(t *testing.T, m map[string]string) Config {
	t.Helper()
	get, list := env(m)
	c, _, err := Load(get, list)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return c
}

func loadErr(t *testing.T, m map[string]string, want string) {
	t.Helper()
	get, list := env(m)
	_, _, err := Load(get, list)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want it to contain %q", err, want)
	}
}

func TestDefaults(t *testing.T) {
	c := load(t, nil)
	if c.Addr != ":8080" || c.DataDir != "data" || c.LogLevel != slog.LevelInfo || c.BaseURL != "" || c.TLSCert != "" {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestEnvironment(t *testing.T) {
	c := load(t, map[string]string{
		KeyAddr:     "127.0.0.1:9000",
		KeyDataDir:  "/srv/hub",
		KeyLogLevel: "debug",
		KeyBaseURL:  "https://hub.example.com/",
	})
	if c.Addr != "127.0.0.1:9000" || c.DataDir != "/srv/hub" || c.LogLevel != slog.LevelDebug {
		t.Fatalf("env: %+v", c)
	}
	if c.BaseURL != "https://hub.example.com" {
		t.Fatalf("trailing slash kept: %q", c.BaseURL)
	}
}

func TestFileAndEnvironmentWins(t *testing.T) {
	path := write(t, "hub.env", "# comment\n\n"+
		KeyAddr+"=:7000\n"+
		KeyDataDir+` = "/var/lib/flagman hub"`+"\n"+
		KeyLogLevel+"='warn'\n")
	c := load(t, map[string]string{KeyConfig: path, KeyAddr: ":9999"})
	if c.Addr != ":9999" {
		t.Fatalf("environment must win over the file, got %q", c.Addr)
	}
	if c.DataDir != "/var/lib/flagman hub" || c.LogLevel != slog.LevelWarn {
		t.Fatalf("file values: %+v", c)
	}
}

func TestSecretFromFile(t *testing.T) {
	secret := write(t, "base", "https://hub.example.com\r\n")
	c := load(t, map[string]string{KeyBaseURL + "_FILE": secret})
	if c.BaseURL != "https://hub.example.com" {
		t.Fatalf("value from _FILE: %q", c.BaseURL)
	}

	// _FILE inside the config file works too
	cfg := write(t, "hub.env", KeyBaseURL+"_FILE="+secret+"\n")
	c = load(t, map[string]string{KeyConfig: cfg})
	if c.BaseURL != "https://hub.example.com" {
		t.Fatalf("value from _FILE in config file: %q", c.BaseURL)
	}
}

func TestErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"value and _FILE", map[string]string{KeyAddr: ":1", KeyAddr + "_FILE": "x"}, "both set"},
		{"missing _FILE", map[string]string{KeyAddr + "_FILE": missing}, KeyAddr + "_FILE"},
		{"missing config file", map[string]string{KeyConfig: missing}, "config file"},
		{"bad log level", map[string]string{KeyLogLevel: "loud"}, KeyLogLevel},
		{"cert without key", map[string]string{KeyTLSCert: "c.pem"}, "set together"},
		{"base url scheme", map[string]string{KeyBaseURL: "hub.example.com"}, KeyBaseURL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { loadErr(t, tc.env, tc.want) })
	}
}

func TestFileRejectsUnknownAndMalformed(t *testing.T) {
	loadErr(t, map[string]string{KeyConfig: write(t, "a.env", "FLAGMAN_HUB_ADR=:1\n")}, "unknown setting FLAGMAN_HUB_ADR")
	loadErr(t, map[string]string{KeyConfig: write(t, "b.env", "just text\n")}, ":1: expected KEY=VALUE")
}

func TestUnknownEnvironmentWarns(t *testing.T) {
	get, list := env(map[string]string{"FLAGMAN_HUB_ADR": ":1", "PATH": "/bin"})
	_, warnings, err := Load(get, list)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "FLAGMAN_HUB_ADR") {
		t.Fatalf("warnings: %v", warnings)
	}
}

// The TLS settings end in _FILE themselves; they must not be mistaken for the _FILE form of
// a setting that does not exist.
func TestTLSSettings(t *testing.T) {
	get, list := env(map[string]string{KeyTLSCert: "c.pem", KeyTLSKey: "k.pem"})
	c, warnings, err := Load(get, list)
	if err != nil || len(warnings) != 0 || c.TLSCert != "c.pem" || c.TLSKey != "k.pem" {
		t.Fatalf("from environment: %+v %v %v", c, warnings, err)
	}
	path := write(t, "hub.env", KeyTLSCert+"=c.pem\n"+KeyTLSKey+"=k.pem\n")
	c = load(t, map[string]string{KeyConfig: path})
	if c.TLSCert != "c.pem" || c.TLSKey != "k.pem" {
		t.Fatalf("from file: %+v", c)
	}
}

func TestFileWithBOM(t *testing.T) {
	path := write(t, "bom.env", "\uFEFF"+KeyAddr+"=:7000\n")
	if c := load(t, map[string]string{KeyConfig: path}); c.Addr != ":7000" {
		t.Fatalf("addr %q", c.Addr)
	}
}

func TestFileWithBOMBeforeCommentOrBlank(t *testing.T) {
	for name, body := range map[string]string{
		"comment":          "\uFEFF# hub settings\n" + KeyAddr + "=:7001\n",
		"comment with =":   "\uFEFF# a=b\n" + KeyAddr + "=:7001\n",
		"blank first line": "\uFEFF\n" + KeyAddr + "=:7001\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := write(t, "bom.env", body)
			if c := load(t, map[string]string{KeyConfig: path}); c.Addr != ":7001" {
				t.Fatalf("addr %q", c.Addr)
			}
		})
	}
}

func TestSignInSettings(t *testing.T) {
	c := load(t, nil)
	if c.WebSignIn() || c.OIDC.Issuer != "" {
		t.Fatalf("sign-in on by default: %+v", c)
	}

	secret := write(t, "secret", "s3cret\n")
	c = load(t, map[string]string{
		KeyBaseURL:                    "https://hub.example",
		KeyOIDCIssuer:                 "https://sso.example/realms/main",
		KeyOIDCClientID:               "flagman-hub",
		KeyOIDCClientSecret + "_FILE": secret,
		KeyOIDCScopes:                 "profile, email openid groups",
		KeyTrustedProxies:             "10.0.0.0/8, 192.168.1.5 ,::1",
		KeyReverseProxies:             "172.16.0.0/12",
		KeyAdmins:                     "ivan, maria@example.com",
		KeyAdminGroups:                "/flagman-admins",
		KeyEmergencyPass:              "0123456789abcdef",
	})
	if c.OIDC.ClientSecret != "s3cret" || strings.Join(c.OIDC.Scopes, " ") != "openid profile email groups" ||
		c.OIDC.GroupsClaim != "groups" || !c.WebSignIn() {
		t.Fatalf("oidc: %+v", c.OIDC)
	}
	if len(c.TrustedProxies) != 3 || c.TrustedProxies[1].String() != "192.168.1.5/32" ||
		c.TrustedProxies[2].String() != "::1/128" {
		t.Fatalf("proxies: %v", c.TrustedProxies)
	}
	if len(c.ReverseProxies) != 1 || c.ReverseProxies[0].String() != "172.16.0.0/12" {
		t.Fatalf("reverse proxies: %v", c.ReverseProxies)
	}
	if strings.Join(c.Admins, "|") != "ivan|maria@example.com" || c.AdminGroups[0] != "/flagman-admins" {
		t.Fatalf("admins: %v %v", c.Admins, c.AdminGroups)
	}

	// a test identity provider on this machine may use http
	load(t, map[string]string{KeyBaseURL: "http://127.0.0.1:8080", KeyOIDCIssuer: "http://localhost:8180/realms/t",
		KeyOIDCClientID: "x"})

	base := map[string]string{KeyBaseURL: "https://hub.example"}
	with := func(kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	loadErr(t, with(KeyOIDCIssuer, "https://sso.example"), KeyOIDCClientID)
	loadErr(t, with(KeyOIDCClientID, "x"), KeyOIDCIssuer)
	loadErr(t, with(KeyOIDCIssuer, "http://sso.example", KeyOIDCClientID, "x"), "https")
	loadErr(t, with(KeyOIDCIssuer, "sso.example", KeyOIDCClientID, "x"), KeyOIDCIssuer)
	loadErr(t, with(KeyTrustedProxies, "proxy.internal"), KeyTrustedProxies)
	loadErr(t, with(KeyReverseProxies, "nginx"), KeyReverseProxies)
	loadErr(t, with(KeyEmergencyPass, "short"), "at least 16")
	loadErr(t, map[string]string{KeyEmergencyPass: "0123456789abcdef"}, KeyBaseURL)
	loadErr(t, map[string]string{KeyTrustedProxies: "10.0.0.1"}, KeyBaseURL)
	loadErr(t, map[string]string{KeyBaseURL: "https://u:p@hub.example"}, KeyBaseURL)
	loadErr(t, map[string]string{KeyBaseURL: "https://hub.example/?x"}, KeyBaseURL)
}

func TestAllowlistSettings(t *testing.T) {
	if c := load(t, nil); c.Allowlist() || c.AllowedEmails != nil || c.AllowedDomains != nil {
		t.Fatalf("allowlist on by default: %+v", c)
	}
	c := load(t, map[string]string{
		KeyAllowedEmails:  " Ivan@Example.com, maria@example.org ,,",
		KeyAllowedDomains: "Corp.Example ,example.org",
	})
	if !c.Allowlist() || strings.Join(c.AllowedEmails, "|") != "ivan@example.com|maria@example.org" ||
		strings.Join(c.AllowedDomains, "|") != "corp.example|example.org" {
		t.Fatalf("allowlist: %v %v", c.AllowedEmails, c.AllowedDomains)
	}
	// either list alone turns it on
	if c := load(t, map[string]string{KeyAllowedDomains: "corp.example"}); !c.Allowlist() || c.AllowedEmails != nil {
		t.Fatalf("domains only: %+v", c)
	}
	// a _FILE may have one entry per line
	path := write(t, "emails", "ivan@example.com\r\nmaria@example.org\n\n")
	if c := load(t, map[string]string{KeyAllowedEmails + "_FILE": path}); strings.Join(c.AllowedEmails, "|") !=
		"ivan@example.com|maria@example.org" {
		t.Fatalf("from _FILE: %v", c.AllowedEmails)
	}
	for _, bad := range []string{"ivan", "example.com", "@example.com", "ivan@", "a@b@c", "iv an@example.com",
		"\u0438\u0432\u0430\u043d@example.com", "ivan@\u0434\u043e\u043c.example", "ivan@example.com.", "ivan@.example.com"} {
		loadErr(t, map[string]string{KeyAllowedEmails: bad}, KeyAllowedEmails)
	}
	for _, bad := range []string{"@example.com", "ivan@example.com", ".example.com", "example.com/x", "exa mple.com",
		"\u0434\u043e\u043c.example", ".", "example.com.."} {
		loadErr(t, map[string]string{KeyAllowedDomains: bad}, KeyAllowedDomains)
	}
	// a trailing dot (the root of DNS) is dropped; upper case is lowered, ASCII only
	if c := load(t, map[string]string{KeyAllowedDomains: "Example.COM."}); strings.Join(c.AllowedDomains, "|") != "example.com" {
		t.Fatalf("trailing dot: %v", c.AllowedDomains)
	}
	// the config file may set them too
	cfg := write(t, "hub.env", KeyAllowedEmails+"=a@example.com\n"+KeyAllowedDomains+"=example.org\n")
	if c := load(t, map[string]string{KeyConfig: cfg}); !c.Allowlist() {
		t.Fatalf("from config file: %+v", c)
	}
}

func TestMetricsAddress(t *testing.T) {
	c := load(t, map[string]string{KeyMetrics: ":9090"})
	if c.Metrics != ":9090" {
		t.Fatalf("Metrics = %q", c.Metrics)
	}
	loadErr(t, map[string]string{KeyMetrics: ":8080"}, "must differ")
}
