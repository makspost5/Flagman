package server

import "net/http"

// addRoutes is the whole HTTP surface of the hub in one place. Every request first goes
// through the middleware in New: security headers, the request log, and auth.Middleware,
// which works out who is calling (web session, trusted proxy or fm's bearer token) and
// refuses cross-site writes. Handlers check what the caller may do themselves.
func addRoutes(mux *http.ServeMux, o Options) {
	// health and version, no sign-in
	mux.HandleFunc("GET /healthz", handleHealthz())
	mux.HandleFunc("GET /readyz", handleReadyz(o.Log, o.DB))
	mux.HandleFunc("GET /version", handleVersion(o.Version))
	if !o.MetricsElsewhere {
		mux.HandleFunc("GET /metrics", handleMetrics(o.Metrics))
	}

	// web sign-in (auth/handlers.go)
	mux.HandleFunc("GET /signin", o.Auth.SignInPage)
	mux.HandleFunc("GET /auth/oidc", o.Auth.StartOIDC)
	mux.HandleFunc("GET /auth/callback", o.Auth.FinishOIDC)
	mux.HandleFunc("POST /auth/emergency", o.Auth.Emergency)
	mux.HandleFunc("POST /auth/signout", o.Auth.SignOut)

	// the local mode: the owner signs in with the key file or in their default browser
	// (auth/local.go); 404 otherwise
	mux.HandleFunc("GET /auth/local", o.Auth.LocalSignIn)
	mux.HandleFunc("POST /auth/local", o.Auth.LocalOpen)
	mux.HandleFunc("POST /api/v1/local/token", o.Auth.LocalToken)
	mux.HandleFunc("POST /api/v1/local/signin-link", o.Auth.LocalLink)
	mux.HandleFunc("POST /api/v1/local/shutdown", o.Auth.LocalShutdown)

	// fm's sign-in: the device flow and its tokens (auth/device_api.go), no credentials
	mux.HandleFunc("POST /api/v1/device/code", o.Auth.DeviceCode)
	mux.HandleFunc("POST /api/v1/token", o.Auth.Token)
	mux.HandleFunc("POST /api/v1/token/revoke", o.Auth.Revoke)

	// pages of fm's sign-in (auth/device_pages.go)
	mux.HandleFunc("GET /device", o.Auth.DevicePage)
	mux.HandleFunc("POST /device", o.Auth.DeviceForm)
	mux.HandleFunc("GET /tokens", o.Auth.TokensPage)
	mux.HandleFunc("POST /tokens/revoke", o.Auth.TokensRevoke)
	mux.HandleFunc("POST /tokens/revoke-user", o.Auth.TokensRevokeUser)

	// the protocol
	mux.HandleFunc("GET /api/v1/info", handleInfo(o.Version, o.BaseURL))
	mux.HandleFunc("GET /api/v1/me", handleMe())
	if g := o.Graphs; g != nil { // nil in tests of the server alone
		mux.HandleFunc("GET /api/v1/graphs", g.List)
		mux.HandleFunc("POST /api/v1/graphs", g.Create)
		mux.HandleFunc("GET /api/v1/graphs/{id}", g.Get)
		mux.HandleFunc("DELETE /api/v1/graphs/{id}", g.Delete)
		mux.HandleFunc("GET /api/v1/graphs/{id}/snapshot", g.GetSnapshot)
		mux.HandleFunc("PUT /api/v1/graphs/{id}/snapshot", g.PutSnapshot)
		mux.HandleFunc("PUT /api/v1/graphs/{id}/archive", g.SetArchive)
		mux.HandleFunc("POST /api/v1/graphs/{id}/owner", g.SetOwner)
		mux.HandleFunc("GET /api/v1/graphs/{id}/export", g.Export)
		mux.HandleFunc("GET /api/v1/graphs/{id}/entries", g.Entries)
		mux.HandleFunc("POST /api/v1/graphs/{id}/entries", g.AddEntry)
		mux.HandleFunc("POST /api/v1/graphs/{id}/entries/{seq}/hide", g.Hide)
		mux.HandleFunc("GET /api/v1/graphs/{id}/stream", g.Stream)
		mux.HandleFunc("GET /api/v1/graphs/{id}/subgraphs", g.Subgraphs)
		mux.HandleFunc("GET /api/v1/graphs/{id}/parents", g.Parents)
		mux.HandleFunc("GET /api/v1/graphs/{id}/items/{item}/history", g.ItemHistory)
	}

	// the web page of a graph (web/static/graph.*): it reads the graph through the protocol
	mux.HandleFunc("GET /g/{id}", handleGraphPage(o.Web))

	// the web app's files
	mux.HandleFunc("GET /", handleStatic(o.Web))
}
