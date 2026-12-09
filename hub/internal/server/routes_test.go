package server

import (
	"log/slog"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/makspost5/Flagman/hub/internal/graphs"
)

// TestRoutes is the API surface: each request must reach the route meant for it, so a route
// dropped or misspelled in routes.go fails here (the packages' own tests mount their
// handlers by hand).
func TestRoutes(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	o := Options{Log: log, DB: fakeDB{}, Web: fstest.MapFS{}, Auth: testAuth(t, log), Graphs: graphs.New(nil, graphs.Config{})}
	mux := newMux(o)
	for _, c := range []struct{ method, path, pattern string }{
		{"GET", "/healthz", "GET /healthz"},
		{"GET", "/readyz", "GET /readyz"},
		{"GET", "/version", "GET /version"},
		{"GET", "/signin", "GET /signin"},
		{"GET", "/auth/oidc", "GET /auth/oidc"},
		{"GET", "/auth/callback", "GET /auth/callback"},
		{"POST", "/auth/emergency", "POST /auth/emergency"},
		{"POST", "/auth/signout", "POST /auth/signout"},
		{"POST", "/api/v1/device/code", "POST /api/v1/device/code"},
		{"POST", "/api/v1/token", "POST /api/v1/token"},
		{"POST", "/api/v1/token/revoke", "POST /api/v1/token/revoke"},
		{"GET", "/device", "GET /device"},
		{"POST", "/device", "POST /device"},
		{"GET", "/tokens", "GET /tokens"},
		{"POST", "/tokens/revoke", "POST /tokens/revoke"},
		{"POST", "/tokens/revoke-user", "POST /tokens/revoke-user"},
		{"GET", "/api/v1/info", "GET /api/v1/info"},
		{"GET", "/api/v1/me", "GET /api/v1/me"},
		{"POST", "/api/v1/graphs", "POST /api/v1/graphs"},
		{"GET", "/api/v1/graphs/abc", "GET /api/v1/graphs/{id}"},
		{"DELETE", "/api/v1/graphs/abc", "DELETE /api/v1/graphs/{id}"},
		{"GET", "/api/v1/graphs/abc/snapshot", "GET /api/v1/graphs/{id}/snapshot"},
		{"PUT", "/api/v1/graphs/abc/snapshot", "PUT /api/v1/graphs/{id}/snapshot"},
		{"GET", "/index.html", "GET /"},
	} {
		_, got := mux.Handler(httptest.NewRequest(c.method, c.path, nil))
		if got != c.pattern {
			t.Errorf("%s %s reaches %q, want %q", c.method, c.path, got, c.pattern)
		}
	}
}
