package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/config"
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
	for _, want := range []string{`"msg":"hub started"`, `"msg":"hub stopping"`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %s:\n%s", want, logs.String())
		}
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
