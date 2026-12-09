package server

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/makspost5/Flagman/hub/internal/graphs"
)

// TestRoutes is the API surface: each request must reach the route meant for it, served by
// the handler meant for it, so a route dropped, misspelled or bound to the wrong handler in
// routes.go fails here (the packages' own tests mount their handlers by hand).
func TestRoutes(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	o := Options{Log: log, DB: fakeDB{}, Web: fstest.MapFS{}, Auth: testAuth(t, log), Graphs: graphs.New(nil, graphs.Config{})}
	mux := newMux(o)
	for _, c := range []struct{ method, path, pattern, handler string }{
		{"GET", "/healthz", "GET /healthz", "handleHealthz"},
		{"GET", "/readyz", "GET /readyz", "handleReadyz"},
		{"GET", "/version", "GET /version", "handleVersion"},
		{"GET", "/signin", "GET /signin", "auth.(*Service).SignInPage"},
		{"GET", "/auth/oidc", "GET /auth/oidc", "auth.(*Service).StartOIDC"},
		{"GET", "/auth/callback", "GET /auth/callback", "auth.(*Service).FinishOIDC"},
		{"POST", "/auth/emergency", "POST /auth/emergency", "auth.(*Service).Emergency"},
		{"POST", "/auth/signout", "POST /auth/signout", "auth.(*Service).SignOut"},
		{"POST", "/api/v1/device/code", "POST /api/v1/device/code", "auth.(*Service).DeviceCode"},
		{"POST", "/api/v1/token", "POST /api/v1/token", "auth.(*Service).Token"},
		{"POST", "/api/v1/token/revoke", "POST /api/v1/token/revoke", "auth.(*Service).Revoke"},
		{"GET", "/device", "GET /device", "auth.(*Service).DevicePage"},
		{"POST", "/device", "POST /device", "auth.(*Service).DeviceForm"},
		{"GET", "/tokens", "GET /tokens", "auth.(*Service).TokensPage"},
		{"POST", "/tokens/revoke", "POST /tokens/revoke", "auth.(*Service).TokensRevoke"},
		{"POST", "/tokens/revoke-user", "POST /tokens/revoke-user", "auth.(*Service).TokensRevokeUser"},
		{"GET", "/api/v1/info", "GET /api/v1/info", "handleInfo"},
		{"GET", "/api/v1/me", "GET /api/v1/me", "handleMe"},
		{"POST", "/api/v1/graphs", "POST /api/v1/graphs", "graphs.(*Service).Create"},
		{"GET", "/api/v1/graphs/abc", "GET /api/v1/graphs/{id}", "graphs.(*Service).Get"},
		{"DELETE", "/api/v1/graphs/abc", "DELETE /api/v1/graphs/{id}", "graphs.(*Service).Delete"},
		{"GET", "/api/v1/graphs/abc/snapshot", "GET /api/v1/graphs/{id}/snapshot", "graphs.(*Service).GetSnapshot"},
		{"PUT", "/api/v1/graphs/abc/snapshot", "PUT /api/v1/graphs/{id}/snapshot", "graphs.(*Service).PutSnapshot"},
		{"GET", "/index.html", "GET /", "handleStatic"},
	} {
		h, got := mux.Handler(httptest.NewRequest(c.method, c.path, nil))
		if got != c.pattern {
			t.Errorf("%s %s reaches %q, want %q", c.method, c.path, got, c.pattern)
			continue
		}
		if name := handlerName(h); !strings.Contains(name, c.handler) {
			t.Errorf("%s is served by %s, want %s", c.pattern, name, c.handler)
		}
	}
}

// handlerName is the Go name of the function behind a route: "pkg.(*Service).Method-fm" for
// a method, "pkg.handleX.func1" for what a handler maker returns.
func handlerName(h http.Handler) string {
	f, ok := h.(http.HandlerFunc)
	if !ok {
		return fmt.Sprintf("%T", h)
	}
	return runtime.FuncForPC(reflect.ValueOf(f).Pointer()).Name()
}
