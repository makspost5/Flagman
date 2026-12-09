// Package server is the hub's HTTP layer: routes, health checks and middleware.
package server

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/makspost5/Flagman/hub/internal/api"
	"github.com/makspost5/Flagman/hub/internal/auth"
	"github.com/makspost5/Flagman/hub/internal/graphs"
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
	BaseURL string          // FLAGMAN_HUB_BASE_URL; empty: the URL a request came to
	Graphs  *graphs.Service // nil: no graph endpoints (tests of the server alone)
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

// New returns the hub's HTTP handler.
func New(o Options) http.Handler {
	mux := http.NewServeMux()

	// Liveness: the process serves HTTP. Never touches the database, so a slow disk does
	// not get the container restarted.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeText(w, http.StatusOK, "ok\n")
	})

	// Readiness: the hub can do its work, i.e. the database answers.
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := o.DB.Ping(ctx); err != nil {
			o.Log.Warn("readiness check failed", "err", err)
			writeText(w, http.StatusServiceUnavailable, "database unavailable\n")
			return
		}
		writeText(w, http.StatusOK, "ok\n")
	})

	mux.HandleFunc("GET /version", func(w http.ResponseWriter, r *http.Request) {
		writeText(w, http.StatusOK, o.Version+"\n")
	})

	o.Auth.Routes(mux)
	if o.Graphs != nil {
		o.Graphs.Routes(mux)
	}

	mux.HandleFunc("GET /api/v1/info", func(w http.ResponseWriter, r *http.Request) {
		base := o.BaseURL
		if base == "" {
			scheme := "http"
			if r.TLS != nil {
				scheme = "https"
			}
			base = scheme + "://" + r.Host
		}
		api.JSON(w, http.StatusOK, info{
			API:        API,
			HubVersion: o.Version,
			BaseURL:    base,
			Features:   []string{},
			Limits: limits{
				RequestBytes:   api.SmallBody,
				SnapshotBytes:  snapshotBytes,
				EntryBodyBytes: entryBodyBytes,
				EntriesPage:    entriesPage,
			},
		})
	})

	mux.HandleFunc("GET /api/v1/me", func(w http.ResponseWriter, r *http.Request) {
		id := auth.FromContext(r.Context())
		if !id.SignedIn() {
			api.Unauthorized(w)
			return
		}
		api.JSON(w, http.StatusOK, me{
			ID: id.User.ID, Login: id.User.Login, Name: nullString(id.User.Name), Role: string(id.User.Role),
		})
	})
	static := http.FileServerFS(noListing{o.Web})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		// Under /api/ a missing endpoint is a JSON 404, not the file server's page.
		if strings.HasPrefix(r.URL.Path, "/api/") {
			api.Error(w, http.StatusNotFound, "not_found", "no such endpoint")
			return
		}
		static.ServeHTTP(w, r)
	})

	return securityHeaders(logRequests(o.Log, o.Auth.Middleware(mux)))
}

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
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if r.TLS != nil {
			// Only when the hub terminates TLS itself; behind a proxy that is the proxy's call.
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// logRequests writes one JSON line per request. It logs the path only, never the query
// string or bodies: those may carry codes, tokens or note text (and secrets must never be
// put in paths). Long paths are cut, health checks are logged at debug level, so scanners
// and probes do not flood the log.
func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		level := slog.LevelInfo
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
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

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer (Flush for SSE later).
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
