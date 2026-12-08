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
	KeyDataDir  = Prefix + "DATA_DIR"
	KeyBaseURL  = Prefix + "BASE_URL"
	KeyLogLevel = Prefix + "LOG_LEVEL"
	KeyTLSCert  = Prefix + "TLS_CERT_FILE"
	KeyTLSKey   = Prefix + "TLS_KEY_FILE"
)

// known lists the settings with their defaults. The config file may set only these.
var known = map[string]string{
	KeyAddr:     ":8080",
	KeyDataDir:  "data",
	KeyBaseURL:  "",
	KeyLogLevel: "info",
	KeyTLSCert:  "",
	KeyTLSKey:   "",
}

// Config is the resolved hub configuration.
type Config struct {
	Addr     string     // listen address, host:port
	DataDir  string     // directory with the database; the only place the hub writes to
	BaseURL  string     // public URL of the hub for the links it gives out; not used yet
	LogLevel slog.Level // debug, info, warn or error
	TLSCert  string     // certificate file; empty = plain HTTP behind a reverse proxy
	TLSKey   string     // key file for TLSCert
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
		DataDir:  values[KeyDataDir],
		BaseURL:  strings.TrimRight(values[KeyBaseURL], "/"),
		LogLevel: level,
		TLSCert:  values[KeyTLSCert],
		TLSKey:   values[KeyTLSKey],
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return Config{}, nil, fmt.Errorf("%s and %s must be set together", KeyTLSCert, KeyTLSKey)
	}
	if c.BaseURL != "" && !strings.HasPrefix(c.BaseURL, "https://") && !strings.HasPrefix(c.BaseURL, "http://") {
		return Config{}, nil, fmt.Errorf("%s must start with https:// or http://", KeyBaseURL)
	}
	return c, warnings, nil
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
