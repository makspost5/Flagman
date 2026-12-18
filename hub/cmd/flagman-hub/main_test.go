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
	"net"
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

	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, want := range []string{
		`flagman_hub_http_requests_total{route="GET /readyz",code="200"} 1`,
		"flagman_hub_database_size_bytes ",
		"flagman_hub_event_streams 0",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("/metrics lacks %q:\n%s", want, body)
		}
	}

	// A backup while the hub serves, to a named file and to the default place.
	env := func(k string) string {
		if k == config.KeyDataDir {
			return cfg.DataDir
		}
		return ""
	}
	dest := filepath.Join(t.TempDir(), "hub-backup.db")
	var out, errb bytes.Buffer
	if code := run(ctx, []string{"backup", dest}, env, nil, &out, &errb); code != 0 ||
		!strings.Contains(out.String(), "integrity ok") {
		t.Fatalf("backup: %d %q %q", code, out.String(), errb.String())
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("backup file: %v", err)
	}
	out.Reset()
	if code := run(ctx, []string{"backup"}, env, nil, &out, &errb); code != 0 ||
		!strings.Contains(out.String(), filepath.Join(cfg.DataDir, "backups", "hub-")) {
		t.Fatalf("backup to the default place: %d %q %q", code, out.String(), errb.String())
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
	for _, args := range [][]string{{"serve", "x"}, {"backup", "a.db", "b.db"}} {
		if code := run(context.Background(), args, none, nil, &out, &errb); code != 2 {
			t.Fatalf("%v: exit %d, want 2", args, code)
		}
	}
	errb.Reset()
	if code := run(context.Background(), []string{"backup", filepath.Join(t.TempDir(), "x.db")},
		func(k string) string {
			if k == config.KeyDataDir {
				return t.TempDir()
			}
			return ""
		}, nil, &out, &errb); code != 1 || !strings.Contains(errb.String(), "no database at") {
		t.Fatalf("backup without a database: %d %q", code, errb.String())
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

// With a public identity provider and no allowlist the hub does not start: anyone on the
// internet could sign in.
func TestServeRefusesPublicIssuerWithoutList(t *testing.T) {
	dir := t.TempDir()
	for _, issuer := range []string{"https://accounts.google.com", "https://gitlab.com",
		"https://login.microsoftonline.com/9188040d-6c67-4c5b-b112-36a304b66dad/v2.0"} {
		env := map[string]string{
			config.KeyAddr: "127.0.0.1:0", config.KeyDataDir: dir, config.KeyBaseURL: "https://hub.example",
			config.KeyOIDCIssuer: issuer, config.KeyOIDCClientID: "flagman-hub",
		}
		var out, errb bytes.Buffer
		code := run(context.Background(), []string{"serve"}, func(k string) string { return env[k] }, nil, &out, &errb)
		if code != 1 || !strings.Contains(out.String(), config.KeyAllowedEmails) ||
			!strings.Contains(out.String(), config.KeyAllowedDomains) || strings.Contains(out.String(), "hub started") {
			t.Fatalf("%s: exit %d\n%s%s", issuer, code, out.String(), errb.String())
		}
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

// TestBackupAndRestore is the round trip an operator makes: a backup while the hub serves
// (to stdout and into a directory), the hub stopped, the backup restored, the hub started on
// it with the data the backup had and nothing written after it.
func TestBackupAndRestore(t *testing.T) {
	dataDir := t.TempDir()
	env := func(k string) string {
		if k == config.KeyDataDir {
			return dataDir
		}
		return ""
	}
	mark := func(value string) {
		t.Helper()
		s, err := store.Open(context.Background(), dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if _, err := s.DB.Exec("INSERT OR REPLACE INTO hub_meta (key, value) VALUES ('mark', ?)", value); err != nil {
			t.Fatal(err)
		}
	}
	readMark := func() string {
		t.Helper()
		s, err := store.Open(context.Background(), dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		var v string
		if err := s.DB.QueryRow("SELECT value FROM hub_meta WHERE key = 'mark'").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	mark("before the backup")
	stop := startHub(t, dataDir)

	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"backup", "-"}, env, nil, &out, &errb); code != 0 ||
		!strings.Contains(errb.String(), "written to stdout") {
		t.Fatalf("backup -: %d %q", code, errb.String())
	}
	streamed := filepath.Join(t.TempDir(), "streamed.db")
	if err := os.WriteFile(streamed, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(filepath.Join(dataDir, "backups")); len(entries) != 0 {
		t.Fatalf("backup - left %d files in the data directory", len(entries))
	}
	dir := t.TempDir()
	out.Reset()
	if code := run(context.Background(), []string{"backup", dir}, env, nil, &out, &errb); code != 0 ||
		!strings.Contains(out.String(), filepath.Join(dir, "hub-")) {
		t.Fatalf("backup DIR: %d %q %q", code, out.String(), errb.String())
	}

	// a restore while the hub runs is refused
	errb.Reset()
	if code := run(context.Background(), []string{"restore", streamed}, env, nil, &out, &errb); code != 1 ||
		!strings.Contains(errb.String(), "the hub is running") {
		t.Fatalf("restore under a running hub: %d %q", code, errb.String())
	}
	stop()
	mark("after the backup")

	out.Reset()
	if code := run(context.Background(), []string{"restore", streamed}, env, nil, &out, &errb); code != 0 ||
		!strings.Contains(out.String(), "before-restore-") {
		t.Fatalf("restore: %d %q %q", code, out.String(), errb.String())
	}
	if got := readMark(); got != "before the backup" {
		t.Fatalf("after restore: %q", got)
	}
	startHub(t, dataDir)() // the hub starts on the restored database
	if code := run(context.Background(), []string{"restore"}, env, nil, &out, &errb); code != 2 {
		t.Fatalf("restore without a file: exit %d", code)
	}
}

// startHub serves a hub on dataDir until the returned func stops it.
func startHub(t *testing.T, dataDir string) func() {
	t.Helper()
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: dataDir, LogLevel: slog.LevelInfo}
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, slog.New(slog.DiscardHandler), func(a string) { addrc <- a }) }()
	select {
	case <-addrc:
	case err := <-done:
		cancel()
		t.Fatalf("serve: %v", err)
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("hub did not start")
	}
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	}
	t.Cleanup(stop)
	return stop
}

// With FLAGMAN_HUB_METRICS_ADDR the metrics leave the public port for their own.
func TestMetricsOnTheirOwnAddress(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	metricsAddr := free.Addr().String()
	free.Close()

	cfg := config.Config{Addr: "127.0.0.1:0", Metrics: metricsAddr, DataDir: t.TempDir(), LogLevel: slog.LevelInfo}
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, slog.New(slog.DiscardHandler), func(a string) { addrc <- a }) }()
	var addr string
	select {
	case addr = <-addrc:
	case err := <-done:
		t.Fatalf("serve: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("hub did not start")
	}
	status := func(url string) (int, string) {
		t.Helper()
		resp, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	if code, _ := status("http://" + addr + "/metrics"); code != http.StatusNotFound {
		t.Errorf("/metrics on the public port: %d, want 404", code)
	}
	if code, body := status("http://" + metricsAddr + "/metrics"); code != http.StatusOK ||
		!strings.Contains(body, "flagman_hub_database_size_bytes") {
		t.Errorf("/metrics on its own address: %d %.200s", code, body)
	}
	if code, _ := status("http://" + metricsAddr + "/healthz"); code != http.StatusNotFound {
		t.Errorf("the metrics address serves more than /metrics: %d", code)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestServeLocal(t *testing.T) {
	addr := "127.0.0.1:" + strconv.Itoa(freePort(t))
	dir := t.TempDir()
	cfg := config.Config{Addr: addr, DataDir: dir, LogLevel: slog.LevelInfo, Local: true, BaseURL: "http://" + addr}
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	done := make(chan error, 1)
	started := make(chan string, 1)
	go func() { done <- serve(context.Background(), cfg, log, func(a string) { started <- a }) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("serve exited early: %v\n%s", err, logs.String())
	case <-time.After(10 * time.Second):
		t.Fatal("hub did not start")
	}
	if err := healthcheck(context.Background(), cfg); err != nil {
		t.Errorf("healthcheck: %v", err)
	}
	key, err := os.ReadFile(filepath.Join(dir, "local-owner.key"))
	if err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest("GET", "http://"+addr+"/readyz", nil)
	req.Host = "localhost:" + strings.Split(addr, ":")[1]
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("readyz with Host localhost: %d, want 421", resp.StatusCode)
	}

	req, _ = http.NewRequest("POST", "http://"+addr+"/api/v1/local/token", nil)
	req.Header.Set("Authorization", "Local "+strings.TrimSpace(string(key)))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("local token: %d", resp.StatusCode)
	}

	req, _ = http.NewRequest("POST", "http://"+addr+"/api/v1/local/shutdown", nil)
	req.Header.Set("Authorization", "Local "+strings.TrimSpace(string(key)))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("shutdown: %d", resp.StatusCode)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve after shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the hub did not stop after /api/v1/local/shutdown")
	}
	if !strings.Contains(logs.String(), "local mode") {
		t.Errorf("the log does not say the hub is in the local mode:\n%s", logs.String())
	}
}

func TestServeLocalRefusesNetworkAddr(t *testing.T) {
	env := map[string]string{config.KeyAddr: ":" + strconv.Itoa(freePort(t)), config.KeyDataDir: t.TempDir(),
		config.KeyLocal: "1"}
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"serve"}, func(k string) string { return env[k] }, nil, &out, &errb)
	if code == 0 || !strings.Contains(errb.String(), config.KeyLocal) {
		t.Fatalf("exit %d\n%s%s", code, out.String(), errb.String())
	}
}
