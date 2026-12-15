package graphs

// HTTP handlers of the journal (protocol "Journal entries"), in the protocol's order of
// checks. Routes are listed in internal/server/routes.go.

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"

	"github.com/makspost5/Flagman/hub/internal/api"
)

// Entries is GET /api/v1/graphs/{id}/entries?since=SEQ&limit=N.
func (s *Service) Entries(w http.ResponseWriter, r *http.Request) {
	_, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	since, limit, bad := pageOf(q.Get("since"), q.Has("since"), q.Get("limit"), q.Has("limit"))
	if bad != "" {
		api.Invalid(w, bad, bad+" must be a whole number")
		return
	}
	page, err := s.entries(r.Context(), g.meta.ID, since, limit)
	if err != nil {
		s.fail(w, "read entries", err)
		return
	}
	api.JSON(w, http.StatusOK, page)
}

// AddEntry is POST /api/v1/graphs/{id}/entries.
func (s *Service) AddEntry(w http.ResponseWriter, r *http.Request) {
	who, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	via := channel(who)
	if via == viaAgent && who.User.ID != g.meta.Owner.ID { // before the body
		s.fail(w, "add entry", ErrAgentNotOwner)
		return
	}
	var req entryFields
	body, ok := api.ReadJSONRaw(w, r, api.SmallBody, &req)
	if !ok {
		return
	}
	key := idemKey{userID: who.User.ID, method: r.Method, path: r.URL.Path, key: r.Header.Get("Idempotency-Key")}
	if _, sent := r.Header["Idempotency-Key"]; sent && !idempotencyKey.MatchString(key.key) {
		api.Error(w, http.StatusBadRequest, "invalid", "Idempotency-Key must be 1 to 64 characters from A-Z a-z 0-9 - _")
		return
	}
	e, p := readEntry(req)
	if p != nil {
		writeProblem(w, p)
		return
	}
	if !channelKinds[via][e.kind] { // a permission that depends on the body: after it
		s.fail(w, "add entry", ErrWrongChannel)
		return
	}
	sum := sha256.Sum256(body)
	key.bodyHash = sum[:]
	rep, err := s.addEntry(r.Context(), who, g.meta.ID, e, key)
	if err != nil {
		s.fail(w, "add entry", err)
		return
	}
	writeRaw(w, rep.status, rep.body)
}

// entryFields is the body of POST entries; status, stage and base_rev belong to a move only.
type entryFields struct {
	Kind    json.RawMessage `json:"kind"`
	Body    json.RawMessage `json:"body"`
	Item    json.RawMessage `json:"item"`
	ReplyTo json.RawMessage `json:"reply_to"`
	Status  json.RawMessage `json:"status"`
	Stage   json.RawMessage `json:"stage"`
	BaseRev json.RawMessage `json:"base_rev"`
}

// readEntry checks the fields of a POST entries body that need nothing of the graph.
func readEntry(f entryFields) (entryRequest, *Problem) {
	var e entryRequest
	var ok bool
	if e.kind, ok = rawString(f.Kind); !ok || !knownKind(e.kind) {
		return e, &Problem{Code: "invalid", Field: "kind"}
	}
	move := e.kind == kindMove
	if !move {
		for _, x := range []struct {
			name string
			raw  json.RawMessage
		}{{"status", f.Status}, {"stage", f.Stage}, {"base_rev", f.BaseRev}} {
			if len(x.raw) > 0 { // sent, even as null
				return e, &Problem{Code: "unknown_field", Field: x.name}
			}
		}
	}
	if !move || !absent(f.Body) { // the note of a move is optional
		body, ok := rawString(f.Body)
		if !ok {
			return e, &Problem{Code: "invalid", Field: "body"}
		}
		if p := checkEntryBody(body); p != nil {
			return e, p
		}
		e.body = &body
	}
	if !absent(f.Item) {
		id, ok := rawString(f.Item)
		if !ok {
			return e, &Problem{Code: "invalid", Field: "item"}
		}
		e.item = &id
	}
	if !absent(f.ReplyTo) {
		v, err := decode(f.ReplyTo)
		seq, isInt := asInt(v)
		if err != nil || !isInt {
			return e, &Problem{Code: "invalid", Field: "reply_to"}
		}
		e.replyTo = &seq
	}
	if move {
		return readMove(e, f)
	}
	return e, nil
}

// readMove checks the fields of a move: item and base_rev are required, and status or stage;
// a move to wait-me carries its question in the body.
func readMove(e entryRequest, f entryFields) (entryRequest, *Problem) {
	if e.item == nil {
		return e, &Problem{Code: "invalid", Field: "item"}
	}
	if !absent(f.Status) {
		status, ok := rawString(f.Status)
		if !ok || !statuses[status] {
			return e, &Problem{Code: "invalid", Field: "status"}
		}
		e.status = &status
	}
	if !absent(f.Stage) {
		v, err := decode(f.Stage)
		stage, isInt := asInt(v)
		if err != nil || !isInt {
			return e, &Problem{Code: "invalid", Field: "stage"}
		}
		e.stage = &stage
	}
	if e.status == nil && e.stage == nil {
		return e, &Problem{Code: "invalid", Field: "status"}
	}
	v, err := decode(f.BaseRev)
	rev, isInt := asInt(v)
	if absent(f.BaseRev) || err != nil || !isInt || rev < 0 {
		return e, &Problem{Code: "invalid", Field: "base_rev"}
	}
	e.baseRev = &rev
	if e.status != nil && *e.status == "wait-me" && e.body == nil {
		return e, &Problem{Code: "invalid", Field: "body"} // the question
	}
	return e, nil
}

// Hide is POST /api/v1/graphs/{id}/entries/{seq}/hide.
func (s *Service) Hide(w http.ResponseWriter, r *http.Request) {
	who, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	seq, ok := seqOf(r.PathValue("seq"))
	if !ok {
		s.fail(w, "hide entry", ErrNoEntry)
		return
	}
	if _, err := s.hideable(r.Context(), who, g, seq); err != nil { // 404 and 403 before the body
		s.fail(w, "hide entry", err)
		return
	}
	var req struct {
		Reason json.RawMessage `json:"reason"`
	}
	if !api.ReadJSON(w, r, api.SmallBody, &req) {
		return
	}
	reason := ""
	if !absent(req.Reason) {
		if reason, ok = rawString(req.Reason); !ok {
			writeProblem(w, &Problem{Code: "invalid", Field: "reason"})
			return
		}
		if p := checkReason(reason); p != nil {
			writeProblem(w, p)
			return
		}
	}
	e, err := s.hide(r.Context(), who, g.meta.ID, seq, reason)
	if err != nil {
		s.fail(w, "hide entry", err)
		return
	}
	api.JSON(w, http.StatusOK, e)
}

// absent is a field that is not in the body or is null: "not set".
func absent(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

// rawString decodes a JSON string; ok is false for anything else, null included.
func rawString(raw json.RawMessage) (string, bool) {
	if absent(raw) {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}
