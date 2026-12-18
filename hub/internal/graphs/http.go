package graphs

// HTTP handlers of graphs and snapshots. A handler checks the request in the order of the
// protocol ("Errors", order of checks), calls service.go, and writes the answer; fail turns
// errors into protocol errors. Routes are listed in internal/server/routes.go.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/makspost5/Flagman/hub/internal/api"
	"github.com/makspost5/Flagman/hub/internal/auth"
)

// Create is POST /api/v1/graphs.
func (s *Service) Create(w http.ResponseWriter, r *http.Request) {
	who := auth.FromContext(r.Context())
	if !who.SignedIn() {
		api.Unauthorized(w)
		return
	}
	var req struct {
		Snapshot json.RawMessage `json:"snapshot"`
	}
	body, ok := api.ReadJSONRaw(w, r, SnapshotBody, &req)
	if !ok {
		return
	}
	key := idemKey{userID: who.User.ID, method: r.Method, path: r.URL.Path, key: r.Header.Get("Idempotency-Key")}
	if _, sent := r.Header["Idempotency-Key"]; sent && !idempotencyKey.MatchString(key.key) {
		api.Error(w, http.StatusBadRequest, "invalid", "Idempotency-Key must be 1 to 64 characters from A-Z a-z 0-9 - _")
		return
	}
	snap, ok := readSnapshot(w, req.Snapshot)
	if !ok {
		return
	}
	sum := sha256.Sum256(body)
	key.bodyHash = sum[:]
	rep, err := s.publish(r.Context(), who, snap, key, s.base(r))
	if err != nil {
		s.fail(w, "publish", err)
		return
	}
	if rep.location != "" {
		w.Header().Set("Location", rep.location)
	}
	writeRaw(w, rep.status, rep.body)
}

// Get is GET /api/v1/graphs/{id}: the metadata.
func (s *Service) Get(w http.ResponseWriter, r *http.Request) {
	_, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	api.JSON(w, http.StatusOK, g.meta)
}

// SetArchive is PUT /api/v1/graphs/{id}/archive.
func (s *Service) SetArchive(w http.ResponseWriter, r *http.Request) {
	who, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	if who.User.ID != g.meta.Owner.ID && !who.Admin() {
		s.fail(w, "archive", ErrNoArchive)
		return
	}
	var req struct {
		Archived *bool `json:"archived"`
	}
	if !api.ReadJSON(w, r, api.SmallBody, &req) {
		return
	}
	if req.Archived == nil {
		api.Invalid(w, "archived", "archived must be a boolean")
		return
	}
	if err := s.setArchive(r.Context(), who, g, *req.Archived); err != nil {
		s.fail(w, "archive", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// SetOwner is POST /api/v1/graphs/{id}/owner: an admin on the web hands the graph to
// another person.
func (s *Service) SetOwner(w http.ResponseWriter, r *http.Request) {
	who, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	if !who.Admin() {
		s.fail(w, "hand over", ErrNoHandOver)
		return
	}
	var req struct {
		Login *string `json:"login"`
	}
	if !api.ReadJSON(w, r, api.SmallBody, &req) {
		return
	}
	if req.Login == nil || strings.TrimSpace(*req.Login) == "" {
		api.Invalid(w, "login", "login must be the login of a person")
		return
	}
	meta, err := s.handOver(r.Context(), who, g.meta.ID, strings.TrimSpace(*req.Login))
	if err != nil {
		s.fail(w, "hand over", err)
		return
	}
	meta.URL = s.base(r) + "/g/" + meta.ID
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, http.StatusOK, meta)
}

// Delete is DELETE /api/v1/graphs/{id}.
func (s *Service) Delete(w http.ResponseWriter, r *http.Request) {
	who, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	if err := s.remove(r.Context(), who, g); err != nil {
		s.fail(w, "delete graph", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// Export is GET /api/v1/graphs/{id}/export: the graph, its snapshot and journal in one document.
func (s *Service) Export(w http.ResponseWriter, r *http.Request) {
	who, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	doc, err := s.export(r.Context(), who, g.meta.ID, s.base(r))
	if err != nil {
		s.fail(w, "export graph", err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="flagman-`+g.meta.ID+`.json"`)
	api.JSON(w, http.StatusOK, doc)
}

// GetSnapshot is GET /api/v1/graphs/{id}/snapshot, with ETag and 304.
func (s *Service) GetSnapshot(w http.ResponseWriter, r *http.Request) {
	_, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	tag := etag(g.meta.Rev)
	w.Header().Set("ETag", tag)
	if notModified(r, tag) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body, err := s.snapshot(r.Context(), g)
	if err != nil {
		s.fail(w, "read snapshot", err)
		return
	}
	moves, err := moveStates(r.Context(), s.db, g.meta.ID)
	if err != nil {
		s.fail(w, "read moves", err)
		return
	}
	api.JSON(w, http.StatusOK, snapshotAnswer{
		Rev: g.meta.Rev, UpdatedAt: g.meta.UpdatedAt, WaitSince: waitSince(g.waits), Moves: moves,
		Snapshot: json.RawMessage(body),
	})
}

type snapshotAnswer struct {
	Rev       int64            `json:"rev"`
	UpdatedAt string           `json:"updated_at"`
	WaitSince map[string]int64 `json:"wait_since"`
	// Moves is where the newest move of each item stands (protocol "Moves from the web").
	Moves    map[string]moveState `json:"moves"`
	Snapshot json.RawMessage      `json:"snapshot"`
}

// PutSnapshot is PUT /api/v1/graphs/{id}/snapshot: only the owner, on the current base_rev.
func (s *Service) PutSnapshot(w http.ResponseWriter, r *http.Request) {
	who, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	if who.User.ID != g.meta.Owner.ID { // before the body: a stranger learns nothing from it
		s.fail(w, "put snapshot", ErrNotOwner)
		return
	}
	var req struct {
		BaseRev  json.RawMessage `json:"base_rev"`
		Snapshot json.RawMessage `json:"snapshot"`
	}
	if !api.ReadJSON(w, r, SnapshotBody, &req) {
		return
	}
	base, err := decode(req.BaseRev)
	baseRev, isInt := asInt(base)
	if len(req.BaseRev) == 0 || err != nil || !isInt || baseRev < 0 {
		writeProblem(w, &Problem{Code: "invalid", Field: "base_rev"})
		return
	}
	snap, ok := readSnapshot(w, req.Snapshot)
	if !ok {
		return
	}
	answer, err := s.put(r.Context(), who, g.meta.ID, baseRev, snap)
	if err != nil {
		s.fail(w, "put snapshot", err)
		return
	}
	api.JSON(w, http.StatusOK, answer)
}

// graphOf answers 401 and 404 and returns the caller and the graph of the request.
func (s *Service) graphOf(w http.ResponseWriter, r *http.Request) (auth.Identity, graph, bool) {
	who := auth.FromContext(r.Context())
	if !who.SignedIn() {
		api.Unauthorized(w)
		return who, graph{}, false
	}
	g, err := s.find(r.Context(), who, r.PathValue("id"))
	if err != nil {
		s.fail(w, "load graph", err)
		return who, graph{}, false
	}
	g.meta.URL = s.base(r) + "/g/" + g.meta.ID
	return who, g, true
}

// fail writes the protocol error for err; anything unexpected is logged and answered 500
// without its cause.
func (s *Service) fail(w http.ResponseWriter, op string, err error) {
	var conflict *RevConflict
	var problem *Problem
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrNoEntry):
		api.Error(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrNoArchive), errors.Is(err, ErrNotOwner), errors.Is(err, ErrNoDelete), errors.Is(err, ErrAgentNotOwner),
		errors.Is(err, ErrWrongChannel), errors.Is(err, ErrNoHide), errors.Is(err, ErrNoHandOver):
		api.Error(w, http.StatusForbidden, "forbidden", err.Error())
	case errors.Is(err, ErrUnknownLogin), errors.Is(err, ErrLocalOwner):
		field := "login"
		api.ErrorField(w, http.StatusBadRequest, "invalid", err.Error(), &field, nil)
	case errors.Is(err, ErrTooManyStreams):
		w.Header().Set("Retry-After", strconv.Itoa(streamRetryAfter))
		api.Error(w, http.StatusTooManyRequests, "too_many_streams", err.Error())
	case errors.Is(err, ErrStopping):
		api.Error(w, http.StatusServiceUnavailable, "unavailable", err.Error())
	case errors.Is(err, ErrHideRecord):
		api.Error(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.As(err, &problem):
		writeProblem(w, problem)
	case errors.Is(err, ErrKeyReused):
		api.Error(w, http.StatusConflict, "idempotency_key_reused", err.Error())
	case errors.Is(err, ErrSubgraphMove):
		field := "item"
		api.ErrorField(w, http.StatusConflict, "subgraph_status", err.Error(), &field, nil)
	case errors.As(err, &conflict):
		api.ErrorField(w, http.StatusConflict, "rev_conflict", err.Error(), nil, map[string]any{"rev": conflict.Rev})
	default:
		s.log.Error(op, "err", err)
		api.Error(w, http.StatusInternalServerError, "internal", "the hub could not do this")
	}
}

// base is the hub's own URL: FLAGMAN_HUB_BASE_URL, or the address the request came to.
func (s *Service) base(r *http.Request) string {
	if s.baseURL != "" {
		return s.baseURL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// readSnapshot checks the snapshot of a request body and returns it decoded.
func readSnapshot(w http.ResponseWriter, raw json.RawMessage) (any, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		writeProblem(w, &Problem{Code: "invalid", Field: "snapshot"})
		return nil, false
	}
	snap, err := decode(raw)
	if err != nil {
		api.Error(w, http.StatusBadRequest, "bad_json", "the snapshot is not JSON")
		return nil, false
	}
	if p := validateSnapshot(snap, "snapshot"); p != nil {
		writeProblem(w, p)
		return nil, false
	}
	return snap, true
}

func writeProblem(w http.ResponseWriter, p *Problem) {
	field := p.Field
	var details map[string]any
	msg := "the request is not valid"
	switch p.Code {
	case "too_long":
		details, msg = map[string]any{"max": p.Max}, "a text is over its limit"
	case "too_many":
		details, msg = map[string]any{"max": p.Max}, "a list is over its limit"
	case "unknown_field":
		msg = "the hub does not take this field"
	}
	api.ErrorField(w, http.StatusBadRequest, p.Code, msg, &field, details)
}

// notModified reports whether If-None-Match names the current revision.
func notModified(r *http.Request, tag string) bool {
	for _, h := range r.Header.Values("If-None-Match") {
		for _, t := range strings.Split(h, ",") {
			t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
			if t == tag || t == "*" {
				return true
			}
		}
	}
	return false
}

func writeRaw(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
	_, _ = w.Write([]byte("\n"))
}

// List is GET /api/v1/graphs: the graphs the caller can open (#101).
func (s *Service) List(w http.ResponseWriter, r *http.Request) {
	who := auth.FromContext(r.Context())
	if !who.SignedIn() {
		api.Unauthorized(w)
		return
	}
	q := r.URL.Query()
	opts := listOptions{preview: q.Get("preview") == "1", limit: 24}
	if q.Has("archived") {
		if q.Get("archived") != "0" && q.Get("archived") != "1" {
			api.Invalid(w, "archived", "archived must be 0 or 1")
			return
		}
		opts.archived = q.Get("archived") == "1"
	}
	if q.Has("show_completed") {
		if q.Get("show_completed") != "0" && q.Get("show_completed") != "1" {
			api.Invalid(w, "show_completed", "show_completed must be 0 or 1")
			return
		}
		opts.hideDone = q.Get("show_completed") == "0"
	}
	if opts.preview {
		opts.scope = q.Get("scope")
		if opts.scope != "" && opts.scope != "all" && opts.scope != "mine" && opts.scope != "waiting" {
			api.Invalid(w, "scope", "scope must be all, mine or waiting")
			return
		}
		opts.query = strings.ToLower(strings.TrimSpace(q.Get("q")))
		if len(opts.query) > 512 {
			api.Invalid(w, "q", "search text is too long")
			return
		}
		if q.Has("limit") {
			v, err := strconv.Atoi(q.Get("limit"))
			if err != nil || v < 1 || v > 60 {
				api.Invalid(w, "limit", "limit must be between 1 and 60")
				return
			}
			opts.limit = v
		}
		if q.Has("offset") {
			v, err := strconv.Atoi(q.Get("offset"))
			if err != nil || v < 0 {
				api.Invalid(w, "offset", "offset must be non-negative")
				return
			}
			opts.offset = v
		}
	}
	out, err := s.list(r.Context(), who, s.base(r), opts)
	if err != nil {
		s.fail(w, "list graphs", err)
		return
	}
	if !opts.preview {
		api.JSON(w, http.StatusOK, out)
		return
	}
	body, err := json.Marshal(out)
	if err != nil {
		s.fail(w, "encode catalog", err)
		return
	}
	// Validate the actual page, including owner details, filters and journal changes.
	sum := sha256.Sum256(body)
	tag := `"` + hex.EncodeToString(sum[:]) + `"`
	w.Header().Set("ETag", tag)
	if notModified(r, tag) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeRaw(w, http.StatusOK, body)
}

// Subgraphs is GET /api/v1/graphs/{id}/subgraphs: the items linked to other graphs, each with
// that graph's summary.
func (s *Service) Subgraphs(w http.ResponseWriter, r *http.Request) {
	_, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	list, err := s.subgraphs(r.Context(), g, s.base(r))
	if err != nil {
		s.fail(w, "subgraphs", err)
		return
	}
	api.JSON(w, http.StatusOK, struct {
		Subgraphs []subgraphInfo `json:"subgraphs"`
	}{list})
}

// Parents is GET /api/v1/graphs/{id}/parents: the items of other graphs linked to this one.
func (s *Service) Parents(w http.ResponseWriter, r *http.Request) {
	_, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	list, err := s.parents(r.Context(), g.meta.ID, s.base(r))
	if err != nil {
		s.fail(w, "parents", err)
		return
	}
	api.JSON(w, http.StatusOK, struct {
		Parents []parentInfo `json:"parents"`
	}{list})
}
