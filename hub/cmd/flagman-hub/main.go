// Command flagman-hub is the Flagman team hub: one binary with the API, the web pages and the
// database.
//
//	flagman-hub [serve]     run the hub (default)
//	flagman-hub healthcheck check that a hub on this machine answers /healthz (exit 0 or 1)
//	flagman-hub backup [FILE] copy the database while the hub runs (default: backups/ in the data directory)
//	flagman-hub version     print the version
//
// Settings come from FLAGMAN_HUB_* environment variables or the file in FLAGMAN_HUB_CONFIG;
// see hub/README.md.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/makspost5/Flagman/hub/internal/auth"
	"github.com/makspost5/Flagman/hub/internal/config"
	"github.com/makspost5/Flagman/hub/internal/graphs"
	"github.com/makspost5/Flagman/hub/internal/metrics"
	"github.com/makspost5/Flagman/hub/internal/server"
	"github.com/makspost5/Flagman/hub/internal/store"
	"github.com/makspost5/Flagman/hub/web"
)

// version is set at build time: -ldflags "-X main.version=2.0.0".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// After the first signal, restore the default handling: a second Ctrl+C or SIGTERM ends
	// the process at once instead of waiting for the graceful shutdown.
	go func() { <-ctx.Done(); stop() }()
	restrictUmask()
	os.Exit(run(ctx, os.Args[1:], os.Getenv, os.Environ(), os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, getenv func(string) string, environ []string, stdout, stderr io.Writer) int {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	maxArgs := 1
	if cmd == "backup" {
		maxArgs = 2 // backup FILE
	}
	if len(args) > maxArgs {
		fmt.Fprintf(stderr, "flagman-hub %s: too many arguments; settings come from FLAGMAN_HUB_* variables\n", cmd)
		return 2
	}

	switch cmd {
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, "flagman-hub", version)
		return 0
	case "help", "--help", "-h":
		fmt.Fprintln(stdout, "usage: flagman-hub [serve | healthcheck | backup [FILE] | version]")
		return 0
	case "serve", "healthcheck", "backup":
	default:
		fmt.Fprintf(stderr, "flagman-hub: unknown command %q (serve, healthcheck, backup, version)\n", cmd)
		return 2
	}

	cfg, warnings, err := config.Load(getenv, environ)
	if err != nil {
		fmt.Fprintln(stderr, "flagman-hub: config:", err)
		return 1
	}

	if cmd == "healthcheck" {
		if err := healthcheck(ctx, cfg); err != nil {
			fmt.Fprintln(stderr, "flagman-hub: unhealthy:", err)
			return 1
		}
		return 0
	}
	if cmd == "backup" {
		dest := store.BackupName(cfg.DataDir, time.Now())
		if len(args) > 1 {
			dest = args[1]
		}
		if abs, err := filepath.Abs(dest); err == nil {
			dest = abs // the message tells where to copy it from
		}
		b, err := store.MakeBackup(ctx, cfg.DataDir, dest)
		if err != nil {
			fmt.Fprintln(stderr, "flagman-hub: backup:", err)
			return 1
		}
		fmt.Fprintf(stdout, "backup %s: %d bytes, schema %d, integrity ok\n", b.Path, b.Bytes, b.Schema)
		return 0
	}

	log := slog.New(slog.NewJSONHandler(stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	for _, w := range warnings {
		log.Warn(w)
	}
	if err := serve(ctx, cfg, log, nil); err != nil {
		log.Error("hub stopped", "err", err)
		return 1
	}
	return 0
}

// serve runs the hub until ctx is cancelled. onListen, if set, receives the bound address
// (tests listen on port 0).
func serve(ctx context.Context, cfg config.Config, log *slog.Logger, onListen func(addr string)) error {
	var tlsConfig *tls.Config
	if cfg.TLSCert != "" {
		// Load the certificate before anything else, so a bad one stops the start with a
		// clear error instead of after "hub started".
		cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			return fmt.Errorf("TLS certificate: %w", err)
		}
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	}

	st, err := store.Open(ctx, cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, w := range st.Warnings {
		log.Warn(w)
	}

	authCfg := auth.Config{
		BaseURL:           cfg.BaseURL,
		TrustedProxies:    cfg.TrustedProxies,
		ReverseProxies:    cfg.ReverseProxies,
		Admins:            cfg.Admins,
		AdminGroups:       cfg.AdminGroups,
		EmergencyPassword: cfg.EmergencyPassword,
		Log:               log,
	}
	if cfg.OIDC.Issuer != "" {
		authCfg.OIDC = &auth.OIDCConfig{
			Issuer:       cfg.OIDC.Issuer,
			ClientID:     cfg.OIDC.ClientID,
			ClientSecret: cfg.OIDC.ClientSecret,
			Scopes:       cfg.OIDC.Scopes,
			GroupsClaim:  cfg.OIDC.GroupsClaim,
		}
	}
	authn, err := auth.New(ctx, st.DB, authCfg)
	if err != nil {
		return err
	}
	if cfg.EmergencyPassword != "" {
		log.Warn("the emergency admin is on; unset " + config.KeyEmergencyPass + " once sign-in through SSO works")
		if strings.HasPrefix(cfg.BaseURL, "http://") {
			log.Warn("the emergency admin password is sent over plain http; serve the hub over https")
		}
	}
	if !cfg.WebSignIn() {
		log.Warn("web sign-in is not set up; set " + config.KeyOIDCIssuer + ", " + config.KeyTrustedProxies +
			" or " + config.KeyEmergencyPass)
	}

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}

	m := metrics.New(version, time.Now())
	m.Gauge("flagman_hub_database_size_bytes", "Bytes of the database on disk, with its write-ahead log.",
		func() (float64, error) {
			n, err := st.Size()
			return float64(n), err
		})

	graphSvc := graphs.New(st.DB, graphs.Config{BaseURL: cfg.BaseURL, Log: log, Identify: authn.Identify, Metrics: m})
	srv := &http.Server{
		Handler: server.New(server.Options{Log: log, DB: st, Web: web.Static(), Version: version, Auth: authn,
			BaseURL: cfg.BaseURL, Graphs: graphSvc, Metrics: m}),
		// No WriteTimeout: the live stream (SSE) keeps responses open.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		TLSConfig:         tlsConfig,
	}

	// Shutdown waits for open responses; the live streams end only when told to.
	srv.RegisterOnShutdown(graphSvc.Stop)

	errc := make(chan error, 1)
	go func() {
		if tlsConfig != nil {
			errc <- srv.ServeTLS(ln, "", "")
		} else {
			errc <- srv.Serve(ln)
		}
	}()

	log.Info("hub started",
		"version", version,
		"addr", ln.Addr().String(),
		"tls", tlsConfig != nil,
		"data_dir", cfg.DataDir,
		"schema", st.Schema,
		"migrations_applied", st.Applied,
		"sign_in", signInMethods(cfg),
	)
	if onListen != nil {
		onListen(ln.Addr().String())
	}

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("hub stopping")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// healthcheck calls /healthz of the hub on this machine. It exists because the container
// image has no shell or curl for a Docker HEALTHCHECK.
func healthcheck(ctx context.Context, cfg config.Config) error {
	host, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	scheme := "http"
	// Proxy: nil — a corporate HTTP_PROXY must not carry a check of a local process.
	transport := &http.Transport{Proxy: nil}
	if cfg.TLSCert != "" {
		scheme = "https"
		// The certificate is issued for the public name, not 127.0.0.1. This request only
		// asks a local process whether it is alive and carries no data.
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: transport}
	url := scheme + "://" + net.JoinHostPort(host, port) + "/healthz"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %d %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// signInMethods lists the ways people can sign in, for the start line of the log.
func signInMethods(cfg config.Config) []string {
	m := []string{}
	if cfg.OIDC.Issuer != "" {
		m = append(m, "oidc")
	}
	if len(cfg.TrustedProxies) > 0 {
		m = append(m, "proxy")
	}
	if cfg.EmergencyPassword != "" {
		m = append(m, "emergency")
	}
	return m
}
