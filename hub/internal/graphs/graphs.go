// Package graphs is the owner's snapshot channel of the hub: publishing a graph, its
// metadata, and reading and replacing its snapshot (docs/hub/protocol.md, "Endpoints" and
// "Snapshots").
package graphs

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/makspost5/Flagman/hub/internal/api"
	"github.com/makspost5/Flagman/hub/internal/auth"
)

// Limits of the snapshot channel.
const (
	SnapshotBody   = 1 << 20 // bytes of a POST or PUT with a snapshot
	KeepSnapshots  = 200     // snapshots kept per graph for the change feed
	idempotencyTTL = 7 * 24 * time.Hour
	syncedStep     = 30 * time.Second // owner_synced_at moves at most this often
)

const timeLayout = "2006-01-02T15:04:05.000Z"

func stamp(t time.Time) string { return t.UTC().Format(timeLayout) }

var (
	graphID        = regexp.MustCompile(`^[a-z0-9]{1,64}$`)
	idempotencyKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// Config is what the snapshot channel needs from the hub settings.
type Config struct {
	BaseURL string // FLAGMAN_HUB_BASE_URL; empty: the URL a request came to
	Log     *slog.Logger
	Now     func() time.Time // nil = time.Now
}

// Service serves the graph endpoints.
type Service struct {
	db      *sql.DB
	log     *slog.Logger
	now     func() time.Time
	baseURL string
}

// New prepares the graph endpoints.
func New(db *sql.DB, cfg Config) *Service {
	s := &Service{db: db, log: cfg.Log, now: cfg.Now, baseURL: strings.TrimRight(cfg.BaseURL, "/")}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// Routes adds the graph endpoints to mux.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/graphs", s.create)
	mux.HandleFunc("GET /api/v1/graphs/{id}", s.metadata)
	mux.HandleFunc("DELETE /api/v1/graphs/{id}", s.delete)
	mux.HandleFunc("GET /api/v1/graphs/{id}/snapshot", s.getSnapshot)
	mux.HandleFunc("PUT /api/v1/graphs/{id}/snapshot", s.putSnapshot)
}

// ---- data ----

type userObject struct {
	ID    string  `json:"id"`
	Login string  `json:"login"`
	Name  *string `json:"name"`
}

type metadata struct {
	ID            string     `json:"id"`
	URL           string     `json:"url"`
	Owner         userObject `json:"owner"`
	CreatedAt     string     `json:"created_at"`
	Rev           int64      `json:"rev"`
	UpdatedAt     string     `json:"updated_at"`
	OwnerSyncedAt *string    `json:"owner_synced_at"`
	LastSeq       int64      `json:"last_seq"`
}

// wait is what the hub remembers of an item that waits for a person.
type wait struct {
	Wait  string `json:"wait"`
	Since int64  `json:"since"`
}

type graph struct {
	meta  metadata
	waits map[string]wait
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func load(ctx context.Context, q querier, id string) (graph, bool, error) {
	var g graph
	var name, synced sql.NullString
	var waits string
	err := q.QueryRowContext(ctx, `SELECT g.id, g.created_at, g.rev, g.updated_at, g.owner_synced_at, g.last_seq,
		g.waits, u.id, u.login, u.name FROM graphs g JOIN users u ON u.id = g.owner_id WHERE g.id = ?`, id).
		Scan(&g.meta.ID, &g.meta.CreatedAt, &g.meta.Rev, &g.meta.UpdatedAt, &synced, &g.meta.LastSeq, &waits,
			&g.meta.Owner.ID, &g.meta.Owner.Login, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return graph{}, false, nil
	}
	if err != nil {
		return graph{}, false, err
	}
	if name.Valid && name.String != "" {
		g.meta.Owner.Name = &name.String
	}
	if synced.Valid {
		g.meta.OwnerSyncedAt = &synced.String
	}
	if err := json.Unmarshal([]byte(waits), &g.waits); err != nil {
		return graph{}, false, err
	}
	return g, true, nil
}

// nextWaits is wait_since after storing snap (protocol "Answers and wait-me"): an item that
// stays wait-me with the same wait text keeps its value, any other wait-me item gets lastSeq.
func nextWaits(old map[string]wait, snap any, lastSeq int64) map[string]wait {
	out := map[string]wait{}
	obj, _ := snap.(map[string]any)
	items, _ := obj["items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m["status"] != "wait-me" {
			continue
		}
		id, _ := m["id"].(string)
		text, _ := m["wait"].(string) // absent, null and "" are the same question
		if o, ok := old[id]; ok && o.Wait == text {
			out[id] = o
		} else {
			out[id] = wait{Wait: text, Since: lastSeq}
		}
	}
	return out
}

func waitSince(waits map[string]wait) map[string]int64 {
	out := map[string]int64{}
	for id, w := range waits {
		out[id] = w.Since
	}
	return out
}

// ---- helpers ----

func (s *Service) url(r *http.Request, id string) string {
	base := s.baseURL
	if base == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return base + "/g/" + id
}

func newGraphID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 12)
	for i := 0; i < len(b); {
		var c [1]byte
		if _, err := rand.Read(c[:]); err != nil {
			panic(err)
		}
		if int(c[0]) < 256-256%len(alphabet) {
			b[i] = alphabet[int(c[0])%len(alphabet)]
			i++
		}
	}
	return string(b)
}

func internal(w http.ResponseWriter) {
	api.Error(w, http.StatusInternalServerError, "internal", "the hub could not do this")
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

// graphFor answers 401 and 404 and returns the graph of the request.
func (s *Service) graphFor(w http.ResponseWriter, r *http.Request) (auth.Identity, graph, bool) {
	id := auth.FromContext(r.Context())
	if !id.SignedIn() {
		api.Unauthorized(w)
		return id, graph{}, false
	}
	gid := r.PathValue("id")
	if !graphID.MatchString(gid) {
		api.Error(w, http.StatusNotFound, "not_found", "no such graph")
		return id, graph{}, false
	}
	g, ok, err := load(r.Context(), s.db, gid)
	if err != nil {
		s.log.Error("load graph", "err", err)
		internal(w)
		return id, graph{}, false
	}
	if !ok {
		api.Error(w, http.StatusNotFound, "not_found", "no such graph")
		return id, graph{}, false
	}
	g.meta.URL = s.url(r, g.meta.ID)
	s.touch(r.Context(), id, &g)
	return id, g, true
}

// touch moves owner_synced_at when the owner's fm (a bearer token) calls the graph.
func (s *Service) touch(ctx context.Context, id auth.Identity, g *graph) {
	if id.Kind != auth.Bearer || id.User.ID != g.meta.Owner.ID {
		return
	}
	now := s.now()
	if g.meta.OwnerSyncedAt != nil {
		if last, err := time.Parse(timeLayout, *g.meta.OwnerSyncedAt); err == nil && now.Sub(last) < syncedStep {
			return
		}
	}
	at := stamp(now)
	if _, err := s.db.ExecContext(ctx, "UPDATE graphs SET owner_synced_at = ? WHERE id = ?", at, g.meta.ID); err != nil {
		s.log.Error("owner synced", "err", err)
		return
	}
	g.meta.OwnerSyncedAt = &at
}

// ---- endpoints ----

type createRequest struct {
	Snapshot json.RawMessage `json:"snapshot"`
}

func (s *Service) create(w http.ResponseWriter, r *http.Request) {
	id := auth.FromContext(r.Context())
	if !id.SignedIn() {
		api.Unauthorized(w)
		return
	}
	var req createRequest
	body, ok := api.ReadJSONRaw(w, r, SnapshotBody, &req)
	if !ok {
		return
	}
	key := r.Header.Get("Idempotency-Key")
	_, hasKey := r.Header["Idempotency-Key"]
	if hasKey && !idempotencyKey.MatchString(key) {
		api.Error(w, http.StatusBadRequest, "invalid", "Idempotency-Key must be 1 to 64 characters from A-Z a-z 0-9 - _")
		return
	}
	snap, ok := readSnapshot(w, req.Snapshot)
	if !ok {
		return
	}
	stored := canonical(snap)
	sum := sha256.Sum256(body)
	ctx := r.Context()
	now := s.now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.log.Error("publish", "err", err)
		internal(w)
		return
	}
	defer tx.Rollback()
	if hasKey {
		if _, err := tx.ExecContext(ctx, "DELETE FROM idempotency_keys WHERE created_at <= ?",
			stamp(now.Add(-idempotencyTTL))); err != nil {
			s.log.Error("publish", "err", err)
			internal(w)
			return
		}
		var hash []byte
		var status int
		var location sql.NullString
		var response string
		err := tx.QueryRowContext(ctx, `SELECT body_hash, status, location, response FROM idempotency_keys
			WHERE user_id = ? AND method = 'POST' AND path = ? AND key = ?`, id.User.ID, r.URL.Path, key).
			Scan(&hash, &status, &location, &response)
		switch {
		case err == nil:
			if !bytes.Equal(hash, sum[:]) {
				api.Error(w, http.StatusConflict, "idempotency_key_reused", "this Idempotency-Key came with another request")
				return
			}
			if location.Valid {
				w.Header().Set("Location", location.String)
			}
			writeRaw(w, status, []byte(response))
			return
		case !errors.Is(err, sql.ErrNoRows):
			s.log.Error("publish", "err", err)
			internal(w)
			return
		}
	}

	gid := newGraphID()
	var synced any
	if id.Kind == auth.Bearer {
		synced = stamp(now)
	}
	waits := nextWaits(nil, snap, 0)
	waitsJSON, _ := json.Marshal(waits)
	_, err = tx.ExecContext(ctx, `INSERT INTO graphs (id, owner_id, created_at, rev, updated_at, owner_synced_at, last_seq, waits)
		VALUES (?, ?, ?, 1, ?, ?, 0, ?)`, gid, id.User.ID, stamp(now), stamp(now), synced, string(waitsJSON))
	if err == nil {
		_, err = tx.ExecContext(ctx, "INSERT INTO snapshots (graph_id, rev, body, created_at) VALUES (?, 1, ?, ?)",
			gid, string(stored), stamp(now))
	}
	if err != nil {
		s.log.Error("publish", "err", err)
		internal(w)
		return
	}
	g, _, err := load(ctx, tx, gid)
	if err != nil {
		s.log.Error("publish", "err", err)
		internal(w)
		return
	}
	g.meta.URL = s.url(r, gid)
	response, _ := json.Marshal(g.meta)
	location := "/api/v1/graphs/" + gid
	if hasKey {
		_, err = tx.ExecContext(ctx, `INSERT INTO idempotency_keys
			(user_id, method, path, key, body_hash, status, location, response, created_at)
			VALUES (?, 'POST', ?, ?, ?, ?, ?, ?, ?)`, id.User.ID, r.URL.Path, key, sum[:], http.StatusCreated,
			location, string(response), stamp(now))
		if err != nil {
			s.log.Error("publish", "err", err)
			internal(w)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		s.log.Error("publish", "err", err)
		internal(w)
		return
	}
	s.log.Info("audit", "event", "graph_published", "graph", gid, "user", id.User.ID)
	w.Header().Set("Location", location)
	writeRaw(w, http.StatusCreated, response)
}

func writeRaw(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
	_, _ = w.Write([]byte("\n"))
}

func (s *Service) metadata(w http.ResponseWriter, r *http.Request) {
	_, g, ok := s.graphFor(w, r)
	if !ok {
		return
	}
	api.JSON(w, http.StatusOK, g.meta)
}

func (s *Service) delete(w http.ResponseWriter, r *http.Request) {
	id, g, ok := s.graphFor(w, r)
	if !ok {
		return
	}
	if id.User.ID != g.meta.Owner.ID && !id.Admin() {
		api.Error(w, http.StatusForbidden, "forbidden", "only the owner, or an admin on the web, may delete the graph")
		return
	}
	if _, err := s.db.ExecContext(r.Context(), "DELETE FROM graphs WHERE id = ?", g.meta.ID); err != nil {
		s.log.Error("delete graph", "err", err)
		internal(w)
		return
	}
	s.log.Info("audit", "event", "graph_deleted", "graph", g.meta.ID, "user", id.User.ID, "owner", g.meta.Owner.ID)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

type snapshotAnswer struct {
	Rev       int64            `json:"rev"`
	UpdatedAt string           `json:"updated_at"`
	WaitSince map[string]int64 `json:"wait_since"`
	Snapshot  json.RawMessage  `json:"snapshot"`
}

func etag(rev int64) string { return `"` + strconv.FormatInt(rev, 10) + `"` }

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

func (s *Service) getSnapshot(w http.ResponseWriter, r *http.Request) {
	_, g, ok := s.graphFor(w, r)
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
	var body string
	err := s.db.QueryRowContext(r.Context(), "SELECT body FROM snapshots WHERE graph_id = ? AND rev = ?",
		g.meta.ID, g.meta.Rev).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) { // deleted or replaced meanwhile
		api.Error(w, http.StatusNotFound, "not_found", "no such graph")
		return
	}
	if err != nil {
		s.log.Error("read snapshot", "err", err)
		internal(w)
		return
	}
	api.JSON(w, http.StatusOK, snapshotAnswer{
		Rev: g.meta.Rev, UpdatedAt: g.meta.UpdatedAt, WaitSince: waitSince(g.waits), Snapshot: json.RawMessage(body),
	})
}

type putRequest struct {
	BaseRev  json.RawMessage `json:"base_rev"`
	Snapshot json.RawMessage `json:"snapshot"`
}

type putAnswer struct {
	Rev       int64            `json:"rev"`
	UpdatedAt string           `json:"updated_at"`
	Changed   bool             `json:"changed"`
	WaitSince map[string]int64 `json:"wait_since"`
}

func (s *Service) putSnapshot(w http.ResponseWriter, r *http.Request) {
	id, g, ok := s.graphFor(w, r)
	if !ok {
		return
	}
	if id.User.ID != g.meta.Owner.ID {
		api.Error(w, http.StatusForbidden, "forbidden", "only the owner writes the snapshot")
		return
	}
	var req putRequest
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
	stored := canonical(snap)
	ctx := r.Context()
	now := s.now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.log.Error("put snapshot", "err", err)
		internal(w)
		return
	}
	defer tx.Rollback()
	cur, ok, err := load(ctx, tx, g.meta.ID)
	if err != nil || !ok {
		if err != nil {
			s.log.Error("put snapshot", "err", err)
			internal(w)
		} else {
			api.Error(w, http.StatusNotFound, "not_found", "no such graph")
		}
		return
	}
	if cur.meta.Owner.ID != id.User.ID { // handed over meanwhile
		api.Error(w, http.StatusForbidden, "forbidden", "only the owner writes the snapshot")
		return
	}
	var body string
	if err := tx.QueryRowContext(ctx, "SELECT body FROM snapshots WHERE graph_id = ? AND rev = ?",
		cur.meta.ID, cur.meta.Rev).Scan(&body); err != nil {
		s.log.Error("put snapshot", "err", err)
		internal(w)
		return
	}
	// The same content is accepted whatever base_rev says: a repeat after a lost answer.
	if body == string(stored) {
		api.JSON(w, http.StatusOK, putAnswer{Rev: cur.meta.Rev, UpdatedAt: cur.meta.UpdatedAt, Changed: false,
			WaitSince: waitSince(cur.waits)})
		return
	}
	if baseRev != cur.meta.Rev {
		api.ErrorField(w, http.StatusConflict, "rev_conflict",
			"the hub has snapshot rev "+strconv.FormatInt(cur.meta.Rev, 10)+"; this one was based on rev "+
				strconv.FormatInt(baseRev, 10), nil, map[string]any{"rev": cur.meta.Rev})
		return
	}
	rev := cur.meta.Rev + 1
	waits := nextWaits(cur.waits, snap, cur.meta.LastSeq)
	waitsJSON, _ := json.Marshal(waits)
	steps := []struct {
		q    string
		args []any
	}{
		{"INSERT INTO snapshots (graph_id, rev, body, created_at) VALUES (?, ?, ?, ?)",
			[]any{cur.meta.ID, rev, string(stored), stamp(now)}},
		{"DELETE FROM snapshots WHERE graph_id = ? AND rev <= ?", []any{cur.meta.ID, rev - KeepSnapshots}},
		{"UPDATE graphs SET rev = ?, updated_at = ?, waits = ? WHERE id = ?",
			[]any{rev, stamp(now), string(waitsJSON), cur.meta.ID}},
	}
	for _, st := range steps {
		if _, err := tx.ExecContext(ctx, st.q, st.args...); err != nil {
			s.log.Error("put snapshot", "err", err)
			internal(w)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		s.log.Error("put snapshot", "err", err)
		internal(w)
		return
	}
	api.JSON(w, http.StatusOK, putAnswer{Rev: rev, UpdatedAt: stamp(now), Changed: true, WaitSince: waitSince(waits)})
}
