package server

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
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
		{"GET", "/metrics", "GET /metrics", "handleMetrics"},
		{"GET", "/signin", "GET /signin", "/internal/auth.(*Service).SignInPage-fm"},
		{"GET", "/auth/oidc", "GET /auth/oidc", "/internal/auth.(*Service).StartOIDC-fm"},
		{"GET", "/auth/callback", "GET /auth/callback", "/internal/auth.(*Service).FinishOIDC-fm"},
		{"POST", "/auth/emergency", "POST /auth/emergency", "/internal/auth.(*Service).Emergency-fm"},
		{"POST", "/auth/signout", "POST /auth/signout", "/internal/auth.(*Service).SignOut-fm"},
		{"POST", "/api/v1/device/code", "POST /api/v1/device/code", "/internal/auth.(*Service).DeviceCode-fm"},
		{"POST", "/api/v1/token", "POST /api/v1/token", "/internal/auth.(*Service).Token-fm"},
		{"POST", "/api/v1/token/revoke", "POST /api/v1/token/revoke", "/internal/auth.(*Service).Revoke-fm"},
		{"GET", "/device", "GET /device", "/internal/auth.(*Service).DevicePage-fm"},
		{"POST", "/device", "POST /device", "/internal/auth.(*Service).DeviceForm-fm"},
		{"GET", "/tokens", "GET /tokens", "/internal/auth.(*Service).TokensPage-fm"},
		{"POST", "/tokens/revoke", "POST /tokens/revoke", "/internal/auth.(*Service).TokensRevoke-fm"},
		{"POST", "/tokens/revoke-user", "POST /tokens/revoke-user", "/internal/auth.(*Service).TokensRevokeUser-fm"},
		{"GET", "/api/v1/info", "GET /api/v1/info", "handleInfo"},
		{"GET", "/api/v1/me", "GET /api/v1/me", "handleMe"},
		{"GET", "/api/v1/graphs", "GET /api/v1/graphs", "/internal/graphs.(*Service).List-fm"},
		{"POST", "/api/v1/graphs", "POST /api/v1/graphs", "/internal/graphs.(*Service).Create-fm"},
		{"GET", "/api/v1/graphs/abc", "GET /api/v1/graphs/{id}", "/internal/graphs.(*Service).Get-fm"},
		{"DELETE", "/api/v1/graphs/abc", "DELETE /api/v1/graphs/{id}", "/internal/graphs.(*Service).Delete-fm"},
		{"GET", "/api/v1/graphs/abc/snapshot", "GET /api/v1/graphs/{id}/snapshot", "/internal/graphs.(*Service).GetSnapshot-fm"},
		{"PUT", "/api/v1/graphs/abc/snapshot", "PUT /api/v1/graphs/{id}/snapshot", "/internal/graphs.(*Service).PutSnapshot-fm"},
		{"GET", "/api/v1/graphs/abc/export", "GET /api/v1/graphs/{id}/export", "/internal/graphs.(*Service).Export-fm"},
		{"GET", "/api/v1/graphs/abc/entries?since=4", "GET /api/v1/graphs/{id}/entries", "/internal/graphs.(*Service).Entries-fm"},
		{"POST", "/api/v1/graphs/abc/entries", "POST /api/v1/graphs/{id}/entries", "/internal/graphs.(*Service).AddEntry-fm"},
		{"POST", "/api/v1/graphs/abc/entries/4/hide", "POST /api/v1/graphs/{id}/entries/{seq}/hide", "/internal/graphs.(*Service).Hide-fm"},
		{"GET", "/api/v1/graphs/abc/stream", "GET /api/v1/graphs/{id}/stream", "/internal/graphs.(*Service).Stream-fm"},
		{"GET", "/api/v1/graphs/abc/subgraphs", "GET /api/v1/graphs/{id}/subgraphs", "/internal/graphs.(*Service).Subgraphs-fm"},
		{"GET", "/api/v1/graphs/abc/parents", "GET /api/v1/graphs/{id}/parents", "/internal/graphs.(*Service).Parents-fm"},
		{"GET", "/api/v1/graphs/abc/items/A%2F1/history", "GET /api/v1/graphs/{id}/items/{item}/history", "/internal/graphs.(*Service).ItemHistory-fm"},
		{"GET", "/g/abc", "GET /g/{id}", "handleGraphPage"},
		{"GET", "/index.html", "GET /", "handleStatic"},
	} {
		h, got := mux.Handler(httptest.NewRequest(c.method, c.path, nil))
		if got != c.pattern {
			t.Errorf("%s %s reaches %q, want %q", c.method, c.path, got, c.pattern)
			continue
		}
		if name := handlerName(h); !servedBy(name, c.handler) {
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

// servedBy matches a handler's Go name exactly. A method value is "pkg.(*Service).Name-fm".
// What a handler maker returns is a closure named "handleX.funcN"; the compiler may inline the
// maker and prefix the caller ("addRoutes.handleX.funcN"), so only that part is compared.
func servedBy(name, want string) bool {
	if strings.HasPrefix(want, "handle") {
		return regexp.MustCompile(`(^|\.)` + regexp.QuoteMeta(want) + `\.func[0-9]+$`).MatchString(name)
	}
	return strings.HasSuffix(name, want)
}
