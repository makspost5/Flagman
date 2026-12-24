// Package server is the hub's HTTP layer: routes, health checks and middleware.
package server

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/makspost5/Flagman/hub/internal/api"
	"github.com/makspost5/Flagman/hub/internal/auth"
	"github.com/makspost5/Flagman/hub/internal/graphs"
	"github.com/makspost5/Flagman/hub/internal/metrics"
)

// Pinger reports whether a dependency (the database) is usable.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Options are what the handler needs from the rest of the hub.
type Options struct {
	Log     *slog.Logger
	DB      Pinger
	Web     fs.FS // static web assets, served at /
	Version string
	Auth    *auth.Service
	BaseURL string           // FLAGMAN_HUB_BASE_URL; empty: the URL a request came to
	Graphs  *graphs.Service  // nil: no graph endpoints (tests of the server alone)
	Metrics *metrics.Metrics // nil: New makes its own
	// MetricsElsewhere: /metrics is served on its own address (MetricsHandler), not here.
	MetricsElsewhere bool
}

// API is the version of the hub protocol this hub speaks (docs/hub/protocol.md).
const API = 1

// Limits the hub announces in /api/v1/info.
const (
	snapshotBytes  = graphs.SnapshotBody
	entryBodyBytes = 4096
	entriesPage    = 500
)

// csp allows only the hub's own scripts, styles and images: no inline code, no external
// resources, no framing. User data must never reach the page through innerHTML.
const csp = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"

// New returns the hub's HTTP handler: the routes of routes.go behind the middleware that
// every request goes through.
func New(o Options) http.Handler {
	if o.Metrics == nil {
		o.Metrics = metrics.New(o.Version, time.Now())
	}
	return securityHeaders(observe(o.Log, o.Metrics, o.Auth.Middleware(withRoute(newMux(o)))))
}

func newMux(o Options) *http.ServeMux {
	mux := http.NewServeMux()
	addRoutes(mux, o)
	return mux
}

// MetricsHandler is the handler of FLAGMAN_HUB_METRICS_ADDR: /metrics and nothing else.
func MetricsHandler(m *metrics.Metrics) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", handleMetrics(m))
	return mux
}

// handleMetrics serves the counters in the Prometheus text format. It needs no sign-in, like
// the health checks: keep it inside the network, the reverse proxy should not pass it on
// (docs/hub/install.md).
func handleMetrics(m *metrics.Metrics) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", metrics.ContentType)
		w.Header().Set("Cache-Control", "no-store")
		_ = m.Write(w, time.Now())
	}
}

// handleHealthz is liveness: the process serves HTTP. It never touches the database, so a
// slow disk does not get the container restarted.
func handleHealthz() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeText(w, http.StatusOK, "ok\n")
	}
}

// handleReadyz is readiness: the hub can do its work, i.e. the database answers.
func handleReadyz(log *slog.Logger, db Pinger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			log.Warn("readiness check failed", "err", err)
			writeText(w, http.StatusServiceUnavailable, "database unavailable\n")
			return
		}
		writeText(w, http.StatusOK, "ok\n")
	}
}

func handleVersion(version string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeText(w, http.StatusOK, version+"\n")
	}
}

// handleInfo tells fm what this hub speaks and its limits (protocol "GET /api/v1/info").
func handleInfo(version, baseURL string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		base := baseURL
		if base == "" {
			scheme := "http"
			if r.TLS != nil {
				scheme = "https"
			}
			base = scheme + "://" + r.Host
		}
		api.JSON(w, http.StatusOK, info{
			API:        API,
			HubVersion: version,
			BaseURL:    base,
			Features:   []string{"item_moves", "group_frames"}, // protocol "GET /api/v1/info"
			Limits: limits{
				RequestBytes:   api.SmallBody,
				SnapshotBytes:  snapshotBytes,
				EntryBodyBytes: entryBodyBytes,
				EntriesPage:    entriesPage,
			},
		})
	}
}

// handleMe is the signed-in person.
func handleMe() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := auth.FromContext(r.Context())
		if !id.SignedIn() {
			api.Unauthorized(w)
			return
		}
		api.JSON(w, http.StatusOK, me{
			ID: id.User.ID, Login: id.User.Login, Name: nullString(id.User.Name), Role: string(id.User.Role),
		})
	}
}

// handleStatic serves the web assets; under /api/ a missing endpoint is a JSON 404, not the
// file server's page.
func handleStatic(web fs.FS) http.HandlerFunc {
	static := http.FileServerFS(noListing{web})
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			api.Error(w, http.StatusNotFound, "not_found", "no such endpoint")
			return
		}
		if r.URL.Path == "/"+graphPage {
			http.NotFound(w, r) // only at /g/{id}, behind the sign-in
			return
		}
		static.ServeHTTP(w, r)
	}
}

// handleGraphPage serves the web page of a graph. It is the same file for every graph: its
// script reads the id from the path and loads the graph through the protocol, so a graph that
// does not exist is reported by the page. Someone who is not signed in goes to the sign-in
// first and comes back here.
func handleGraphPage(web fs.FS) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !graphs.ValidID(id) {
			writeText(w, http.StatusNotFound, "404 page not found\n")
			return
		}
		if !auth.FromContext(r.Context()).SignedIn() {
			http.Redirect(w, r, "/signin?next="+url.QueryEscape("/g/"+id), http.StatusSeeOther)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFileFS(w, r, web, graphPage)
	}
}

// graphPage is the file of web/static that handleGraphPage serves.
const graphPage = "graph.html"

type info struct {
	API        int      `json:"api"`
	HubVersion string   `json:"hub_version"`
	BaseURL    string   `json:"base_url"`
	Features   []string `json:"features"`
	Limits     limits   `json:"limits"`
}

type limits struct {
	RequestBytes   int `json:"request_bytes"`
	SnapshotBytes  int `json:"snapshot_bytes"`
	EntryBodyBytes int `json:"entry_body_bytes"`
	EntriesPage    int `json:"entries_page"`
}

type me struct {
	ID    string  `json:"id"`
	Login string  `json:"login"`
	Name  *string `json:"name"`
	Role  string  `json:"role"`
}

func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func writeText(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		// same-origin, not no-referrer: under no-referrer browsers send "Origin: null" even on
		// the hub's own forms, and the Origin check refuses them (#98). Other sites still get
		// no referrer.
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if r.TLS != nil {
			// Only when the hub terminates TLS itself; behind a proxy that is the proxy's call.
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// observe writes one JSON line per request and counts it in the metrics. It logs the path
// only, never the query string or bodies: those may carry codes, tokens or note text (and
// secrets must never be put in paths). Long paths are cut; health checks and scrapes of
// /metrics are logged at debug level, so probes do not flood the log. The metrics count the
// route that served the request, not its path (see withRoute).
func observe(log *slog.Logger, m *metrics.Metrics, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		route := new(string)
		next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), routeKey{}, route)))
		m.Request(*route, rec.status, time.Since(start))
		level := slog.LevelInfo
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" || r.URL.Path == "/metrics" {
			level = slog.LevelDebug
		}
		log.Log(r.Context(), level, "request",
			"method", r.Method,
			"path", truncate(r.URL.Path, maxLoggedPath),
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

type routeKey struct{}

// withRoute tells observe which route served a request. The mux sets the pattern on the
// request it was given, and middleware between the two (auth) passes a copy, so the pattern
// travels back through a slot that observe put in the context. A request no route takes
// (a method not allowed) leaves it empty.
func withRoute(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
		if slot, ok := r.Context().Value(routeKey{}).(*string); ok {
			*slot = r.Pattern
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer (Flush for the live stream).
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

const maxLoggedPath = 256

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// noListing hides directories that have no index.html, so the file server never lists them.
type noListing struct{ fs.FS }

func (n noListing) Open(name string) (fs.File, error) {
	f, err := n.FS.Open(name)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err == nil && st.IsDir() {
		if _, err := fs.Stat(n.FS, path.Join(name, "index.html")); err != nil {
			f.Close()
			return nil, fs.ErrNotExist
		}
	}
	return f, nil
}
