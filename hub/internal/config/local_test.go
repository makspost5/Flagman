package config

import "testing"

func TestLocal(t *testing.T) {
	c := load(t, map[string]string{KeyLocal: "1", KeyAddr: "127.0.0.1:8780"})
	if !c.Local || c.BaseURL != "http://127.0.0.1:8780" {
		t.Fatalf("Local=%v BaseURL=%q", c.Local, c.BaseURL)
	}
	if !c.WebSignIn() {
		t.Fatal("WebSignIn() = false in the local mode")
	}
	c = load(t, map[string]string{KeyLocal: "true", KeyAddr: "[::1]:8780"})
	if !c.Local || c.BaseURL != "http://[::1]:8780" {
		t.Fatalf("Local=%v BaseURL=%q", c.Local, c.BaseURL)
	}
	c = load(t, map[string]string{KeyLocal: "1", KeyAddr: "127.0.0.1:8780",
		KeyBaseURL: "http://127.0.0.1:8780", KeyMetrics: "127.0.0.1:9090"})
	if !c.Local {
		t.Fatal("Local = false with an explicit loopback base URL and metrics address")
	}
	for _, v := range []string{"", "0", "false"} {
		if c := load(t, map[string]string{KeyLocal: v}); c.Local {
			t.Fatalf("%s=%q turned the local mode on", KeyLocal, v)
		}
	}
	loadErr(t, map[string]string{KeyLocal: "yes", KeyAddr: "127.0.0.1:8780"}, KeyLocal)
}

func TestLocalRefuses(t *testing.T) {
	for _, addr := range []string{":8780", "0.0.0.0:8780", "localhost:8780", "10.0.0.5:8780", "[::]:8780"} {
		t.Run("addr "+addr, func(t *testing.T) {
			loadErr(t, map[string]string{KeyLocal: "1", KeyAddr: addr}, KeyLocal)
		})
	}
	cases := map[string]map[string]string{
		"oidc":           {KeyOIDCIssuer: "https://idp.example.com/realms/x", KeyOIDCClientID: "hub", KeyBaseURL: "http://127.0.0.1:8780"},
		"trusted proxy":  {KeyTrustedProxies: "127.0.0.1", KeyBaseURL: "http://127.0.0.1:8780"},
		"reverse proxy":  {KeyReverseProxies: "127.0.0.1"},
		"emergency":      {KeyEmergencyPass: "a-long-enough-password", KeyBaseURL: "http://127.0.0.1:8780"},
		"allowed emails": {KeyAllowedEmails: "a@example.com"},
		"allowed domain": {KeyAllowedDomains: "example.com"},
		"admins":         {KeyAdmins: "ivan"},
		"admin groups":   {KeyAdminGroups: "admins"},
		"tls":            {KeyTLSCert: "c.pem", KeyTLSKey: "k.pem"},
		"metrics":        {KeyMetrics: ":9090"},
		"base url":       {KeyBaseURL: "http://hub.example.com"},
		"base url https": {KeyBaseURL: "https://127.0.0.1:8780"},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			m := map[string]string{KeyLocal: "1", KeyAddr: "127.0.0.1:8780"}
			for k, v := range extra {
				m[k] = v
			}
			loadErr(t, m, KeyLocal)
		})
	}
}
