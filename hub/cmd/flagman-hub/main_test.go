package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/config"
	"github.com/makspost5/Flagman/hub/internal/store"
)

func TestServeEndToEnd(t *testing.T) {
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), LogLevel: slog.LevelInfo}
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))

	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, log, func(a string) { addrc <- a }) }()

	var addr string
	select {
	case addr = <-addrc:
	case err := <-done:
		t.Fatalf("serve exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("hub did not start")
	}

	for _, path := range []string{"/healthz", "/readyz", "/"} {
		resp, err := http.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
	}

	hc := cfg
	hc.Addr = addr
	if err := healthcheck(context.Background(), hc); err != nil {
		t.Errorf("healthcheck: %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("hub did not stop")
	}
	for _, want := range []string{`"msg":"hub started"`, `"migrations_applied":` + strconv.Itoa(store.Latest()), `"msg":"hub stopping"`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %s:\n%s", want, logs.String())
		}
	}
}

// TestServeStopsWithOpenStream: a live stream (SSE) does not hold the hub up when it stops.
func TestServeStopsWithOpenStream(t *testing.T) {
	const pass = "an-emergency-password-of-test"
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), LogLevel: slog.LevelInfo,
		BaseURL: "http://hub.test", EmergencyPassword: pass}
	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addrc := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, cfg, slog.New(slog.NewJSONHandler(&logs, nil)), func(a string) { addrc <- a })
	}()
	var addr string
	select {
	case addr = <-addrc:
	case err := <-done:
		t.Fatalf("serve exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("hub did not start")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	call := func(method, path, ctype, body string, cookie *http.Cookie) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, "http://"+addr+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", cfg.BaseURL)
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := call("POST", "/auth/emergency", "application/x-www-form-urlencoded", "password="+pass, nil)
	resp.Body.Close()
	var session *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "flagman_session" {
			session = c
		}
	}
	if session == nil {
		t.Fatalf("sign-in: %d, no session cookie", resp.StatusCode)
	}
	resp = call("POST", "/api/v1/graphs", "application/json",
		`{"snapshot":{"version":1,"lang":"en","stages":["plan","done"]}}`, session)
	var g struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&g); err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("publish: %d %v", resp.StatusCode, err)
	}
	resp.Body.Close()

	stream := call("GET", "/api/v1/graphs/"+g.ID+"/stream", "", "", session)
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK || stream.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %s", stream.StatusCode, stream.Header.Get("Content-Type"))
	}
	first := make([]byte, 64)
	if _, err := io.ReadAtLeast(stream.Body, first, 10); err != nil || !strings.HasPrefix(string(first), "retry: 3000") {
		t.Fatalf("stream starts with %q: %v", first, err)
	}

	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("hub did not stop")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("stopping took %s: the stream held it up", d)
	}
	if _, err := io.Copy(io.Discard, stream.Body); err != nil {
		t.Logf("stream after stop: %v", err)
	}
}

func TestHealthcheckFailsWhenNothingListens(t *testing.T) {
	cfg := config.Config{Addr: "127.0.0.1:1"}
	if err := healthcheck(context.Background(), cfg); err == nil {
		t.Fatal("healthcheck passed with no hub running")
	}
}

func TestRunCommands(t *testing.T) {
	none := func(string) string { return "" }
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"version"}, none, nil, &out, &errb); code != 0 || !strings.HasPrefix(out.String(), "flagman-hub ") {
		t.Fatalf("version: %d %q", code, out.String())
	}
	if code := run(context.Background(), []string{"frobnicate"}, none, nil, &out, &errb); code != 2 {
		t.Fatalf("unknown command exit %d", code)
	}
	bad := func(k string) string {
		if k == config.KeyLogLevel {
			return "loud"
		}
		return ""
	}
	errb.Reset()
	if code := run(context.Background(), []string{"serve"}, bad, nil, &out, &errb); code != 1 || !strings.Contains(errb.String(), "config") {
		t.Fatalf("bad config: %d %q", code, errb.String())
	}
}

func writeSelfSigned(t *testing.T, dir string) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "hub.example.com"},
		DNSNames:     []string{"hub.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

func TestServeTLS(t *testing.T) {
	dir := t.TempDir()
	cert, key := writeSelfSigned(t, dir)
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: filepath.Join(dir, "data"), TLSCert: cert, TLSKey: key}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addrc := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, log, func(a string) { addrc <- a }) }()
	var addr string
	select {
	case addr = <-addrc:
	case err := <-done:
		t.Fatalf("serve exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("hub did not start")
	}

	hc := cfg
	hc.Addr = addr
	if err := healthcheck(context.Background(), hc); err != nil {
		t.Fatalf("healthcheck over HTTPS: %v", err)
	}
	plain := cfg
	plain.Addr, plain.TLSCert, plain.TLSKey = addr, "", ""
	if err := healthcheck(context.Background(), plain); err == nil {
		t.Fatal("plain HTTP got an answer from the TLS listener")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestServeRejectsBadCertificate(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.pem")
	if err := os.WriteFile(bad, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: filepath.Join(dir, "data"), TLSCert: bad, TLSKey: bad}
	err := serve(context.Background(), cfg, slog.New(slog.NewJSONHandler(&logs, nil)), nil)
	if err == nil || !strings.Contains(err.Error(), "TLS certificate") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(logs.String(), "hub started") {
		t.Fatal("logged 'hub started' with a broken certificate")
	}
	if _, err := os.Stat(cfg.DataDir); err == nil {
		t.Fatal("created the data directory before checking the certificate")
	}
}
