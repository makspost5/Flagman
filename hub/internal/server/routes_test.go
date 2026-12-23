package server

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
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
	for _, c := range routeTable {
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

// TestRouteTableIsComplete keeps routeTable in step with routes.go: a route added there and
// not here fails, so the tests that walk the table (allowlist_test.go) see every route.
func TestRouteTableIsComplete(t *testing.T) {
	src, err := os.ReadFile("routes.go")
	if err != nil {
		t.Fatal(err)
	}
	inSource := map[string]bool{}
	for _, m := range regexp.MustCompile(`mux\.HandleFunc\("([^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		inSource[m[1]] = true
	}
	inTable := map[string]bool{}
	for _, c := range routeTable {
		inTable[c.pattern] = true
	}
	for p := range inSource {
		if !inTable[p] {
			t.Errorf("%q is in routes.go but not in routeTable", p)
		}
	}
	for p := range inTable {
		if !inSource[p] {
			t.Errorf("%q is in routeTable but not in routes.go", p)
		}
	}
	if len(inSource) < 30 {
		t.Fatalf("found only %d routes in routes.go; has its form changed?", len(inSource))
	}
}

// TestProtocolEndpointsAreServed checks routes.go against the protocol, not against itself:
// every endpoint of the table in docs/hub/protocol.md ("Endpoints") has its route, so an
// operation the protocol promises and the hub lacks fails here. The table holds the /api/v1
// endpoints only; the web pages of sign-in are checked by routeTable.
func TestProtocolEndpointsAreServed(t *testing.T) {
	doc, err := os.ReadFile("../../../docs/hub/protocol.md")
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("routes.go")
	if err != nil {
		t.Fatal(err)
	}
	served := map[string]bool{}
	for _, m := range regexp.MustCompile(`mux\.HandleFunc\("([^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		served[m[1]] = true
	}
	promised := regexp.MustCompile("(?m)^\\| `((?:GET|POST|PUT|DELETE) /api/v1/[^`]*)` \\|").FindAllStringSubmatch(string(doc), -1)
	if len(promised) < 20 {
		t.Fatalf("found only %d endpoints in the protocol; has its table changed?", len(promised))
	}
	for _, m := range promised {
		if !served[m[1]] {
			t.Errorf("the protocol promises %q; routes.go does not serve it", m[1])
		}
	}
}

type route struct{ method, path, pattern, handler string }

// routeTable is every route of routes.go: a request that reaches it, its pattern and the
// handler meant for it.
var routeTable = []route{
	{"GET", "/healthz", "GET /healthz", "handleHealthz"},
	{"GET", "/readyz", "GET /readyz", "handleReadyz"},
	{"GET", "/version", "GET /version", "handleVersion"},
	{"GET", "/metrics", "GET /metrics", "handleMetrics"},
	{"GET", "/signin", "GET /signin", "/internal/auth.(*Service).SignInPage-fm"},
	{"GET", "/auth/oidc", "GET /auth/oidc", "/internal/auth.(*Service).StartOIDC-fm"},
	{"GET", "/auth/callback", "GET /auth/callback", "/internal/auth.(*Service).FinishOIDC-fm"},
	{"POST", "/auth/emergency", "POST /auth/emergency", "/internal/auth.(*Service).Emergency-fm"},
	{"POST", "/auth/signout", "POST /auth/signout", "/internal/auth.(*Service).SignOut-fm"},
	{"GET", "/auth/local", "GET /auth/local", "/internal/auth.(*Service).LocalSignIn-fm"},
	{"POST", "/auth/local", "POST /auth/local", "/internal/auth.(*Service).LocalOpen-fm"},
	{"POST", "/api/v1/local/token", "POST /api/v1/local/token", "/internal/auth.(*Service).LocalToken-fm"},
	{"POST", "/api/v1/local/signin-link", "POST /api/v1/local/signin-link", "/internal/auth.(*Service).LocalLink-fm"},
	{"POST", "/api/v1/local/shutdown", "POST /api/v1/local/shutdown", "/internal/auth.(*Service).LocalShutdown-fm"},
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
	{"PUT", "/api/v1/graphs/abc/archive", "PUT /api/v1/graphs/{id}/archive", "/internal/graphs.(*Service).SetArchive-fm"},
	{"POST", "/api/v1/graphs/abc/owner", "POST /api/v1/graphs/{id}/owner", "/internal/graphs.(*Service).SetOwner-fm"},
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
