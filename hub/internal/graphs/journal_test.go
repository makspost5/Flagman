package graphs

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// entriesCases is docs/hub/fixtures/entries/cases.json.
type entriesCases struct {
	EntryFields []string `json:"entry_fields"`
	State       struct {
		Snapshot json.RawMessage  `json:"snapshot"`
		Entries  []map[string]any `json:"entries"`
	} `json:"state"`
	Valid []struct {
		Name    string          `json:"name"`
		Channel string          `json:"channel"`
		Owner   bool            `json:"owner"`
		Request json.RawMessage `json:"request"`
		Stored  map[string]any  `json:"stored"`
	} `json:"valid"`
	Invalid []struct {
		Name    string          `json:"name"`
		Channel string          `json:"channel"`
		Owner   bool            `json:"owner"`
		Request json.RawMessage `json:"request"`
		Status  int             `json:"status"`
		Error   struct {
			Code  string  `json:"code"`
			Field *string `json:"field"`
		} `json:"error"`
	} `json:"invalid"`
}

// as is the credentials of a fixture case: ivan owns the graph, maria does not.
func (h *hub) as(channel string, owner bool) opt {
	login := "maria"
	if owner {
		login = "ivan"
	}
	if channel == "agent" {
		return bearer(h.person(login))
	}
	return web(login)
}

// fixtureGraph publishes the graph of cases.json and writes its journal through the API:
// ivan's question, maria's comment, and maria hiding it.
func (h *hub) fixtureGraph(f entriesCases) string {
	h.t.Helper()
	ivan := h.person("ivan")
	g := h.publish(ivan, string(f.State.Snapshot))
	for _, e := range f.State.Entries {
		login, _ := e["author"].(map[string]any)["login"].(string)
		via := e["via"].(string)
		if e["kind"] == "hide" {
			rec := h.call("POST", fmt.Sprintf("/api/v1/graphs/%s/entries/%v/hide", g.ID, e["reply_to"]), "{}", h.as(via, login == "ivan"))
			if rec.Code != 200 {
				h.t.Fatalf("hide: %d %s", rec.Code, rec.Body)
			}
			continue
		}
		req := map[string]any{"kind": e["kind"], "item": e["item"], "reply_to": e["reply_to"], "body": "text of " + fmt.Sprint(e["seq"])}
		if e["body"] != nil {
			req["body"] = e["body"]
		}
		rec := h.call("POST", "/api/v1/graphs/"+g.ID+"/entries", body(req), h.as(via, login == "ivan"))
		if rec.Code != 201 {
			h.t.Fatalf("seed entry %v: %d %s", e["seq"], rec.Code, rec.Body)
		}
	}
	return g.ID
}

func (h *hub) entries(id, query string, o opt) entriesAnswer {
	h.t.Helper()
	rec := h.call("GET", "/api/v1/graphs/"+id+"/entries"+query, "", o)
	if rec.Code != 200 {
		h.t.Fatalf("GET entries%s: %d %s", query, rec.Code, rec.Body)
	}
	var a entriesAnswer
	mustJSON(h.t, rec, &a)
	return a
}

// sameEntry compares an entry with the fixture's, all but created_at and the author's id
// and name, which the test hub makes up.
func sameEntry(got entry, want map[string]any) bool {
	b, _ := json.Marshal(got)
	var g map[string]any
	_ = json.Unmarshal(b, &g)
	for _, m := range []map[string]any{g, want} {
		m["created_at"] = nil
		m["author"] = m["author"].(map[string]any)["login"]
	}
	return reflect.DeepEqual(g, want)
}

func TestEntryFixtures(t *testing.T) {
	var f entriesCases
	readFixture(t, "entries/cases.json", &f)
	h := newHub(t)
	id := h.fixtureGraph(f)

	// the state is the fixture's, hidden entries as tombstones
	got := h.entries(id, "", web("maria")).Entries
	if len(got) != len(f.State.Entries) {
		t.Fatalf("state: %d entries, want %d", len(got), len(f.State.Entries))
	}
	for i := range got {
		if !sameEntry(got[i], f.State.Entries[i]) {
			t.Errorf("state entry %d: %+v, want %v", i+1, got[i], f.State.Entries[i])
		}
	}

	// refused requests change nothing, so the valid ones get the fixture's seq after them
	for _, c := range f.Invalid {
		rec := h.call("POST", "/api/v1/graphs/"+id+"/entries", string(c.Request), h.as(c.Channel, c.Owner))
		if rec.Code != c.Status {
			t.Errorf("%s: %d %s, want %d", c.Name, rec.Code, rec.Body, c.Status)
			continue
		}
		e := errOf(t, rec)
		if e.Error.Code != c.Error.Code || fmt.Sprint(deref(e.Error.Field)) != fmt.Sprint(deref(c.Error.Field)) {
			t.Errorf("%s: %s %v, want %s %v", c.Name, e.Error.Code, deref(e.Error.Field), c.Error.Code, deref(c.Error.Field))
		}
	}
	if len(f.Invalid) < 20 || len(f.Valid) < 5 {
		t.Fatalf("only %d invalid and %d valid cases", len(f.Invalid), len(f.Valid))
	}
	for _, c := range f.Valid {
		rec := h.call("POST", "/api/v1/graphs/"+id+"/entries", string(c.Request), h.as(c.Channel, c.Owner))
		if rec.Code != 201 {
			t.Errorf("%s: %d %s", c.Name, rec.Code, rec.Body)
			continue
		}
		var e entry
		mustJSON(t, rec, &e)
		if !sameEntry(e, c.Stored) {
			t.Errorf("%s: stored %+v, want %v", c.Name, e, c.Stored)
		}
		if _, err := time.Parse("2006-01-02T15:04:05.000Z", e.CreatedAt); err != nil {
			t.Errorf("%s: created_at %q", c.Name, e.CreatedAt)
		}
	}
	var m metadata
	mustJSON(t, h.call("GET", "/api/v1/graphs/"+id, "", web("maria")), &m)
	if want := int64(len(f.State.Entries) + len(f.Valid)); m.LastSeq != want {
		t.Fatalf("last_seq %d, want %d", m.LastSeq, want)
	}
}

// TestEntryResponses holds the answers to the examples of responses.json: the same fields
// with the same JSON types.
func TestEntryResponses(t *testing.T) {
	var f entriesCases
	readFixture(t, "entries/cases.json", &f)
	var examples map[string]struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	}
	readFixture(t, "responses.json", &examples)
	h := newHub(t)
	id := h.fixtureGraph(f)
	get := h.call("GET", "/api/v1/graphs/"+id+"/entries?since=0", "", web("maria"))
	post := h.call("POST", "/api/v1/graphs/"+id+"/entries", `{"kind":"decision","item":"A1","body":"x"}`, bearer(h.person("ivan")))
	hide := h.call("POST", "/api/v1/graphs/"+id+"/entries/2/hide", "{}", web("maria"))
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"GET /api/v1/graphs/{id}/entries?since=0":     get,
		"POST /api/v1/graphs/{id}/entries":            post,
		"POST /api/v1/graphs/{id}/entries/{seq}/hide": hide,
	} {
		ex, ok := examples[name]
		if !ok {
			t.Fatalf("no example %q", name)
		}
		if rec.Code != ex.Status {
			t.Errorf("%s: %d, want %d", name, rec.Code, ex.Status)
		}
		var want, got any
		_ = json.Unmarshal(ex.Body, &want)
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if a, b := shape(got), shape(want); a != b {
			t.Errorf("%s:\n got  %s\n want %s", name, a, b)
		}
	}
	// every entry has the fields of entry_fields, and no others
	var e map[string]any
	_ = json.Unmarshal(post.Body.Bytes(), &e)
	keys := make([]string, 0, len(e))
	for k := range e {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := append([]string(nil), f.EntryFields...)
	sort.Strings(want)
	if fmt.Sprint(keys) != fmt.Sprint(want) {
		t.Fatalf("entry fields %v, want %v", keys, want)
	}
}

// shape writes the keys and JSON types of v, lists by their first element; null fits any
// type, so a null in either is written as "null|..." only where both agree.
func shape(v any) string {
	switch v := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		b.WriteString("{")
		for _, k := range keys {
			fmt.Fprintf(&b, "%s:%s,", k, shape(v[k]))
		}
		return b.String() + "}"
	case []any:
		if len(v) == 0 {
			return "[]"
		}
		return "[" + shape(v[0]) + "]"
	case nil:
		return "null"
	default:
		return fmt.Sprintf("%T", v)
	}
}

func TestEntriesPaging(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	if rec := h.call("GET", "/api/v1/graphs/"+g.ID+"/entries", "", nil...); rec.Code != 401 {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	if rec := h.call("GET", "/api/v1/graphs/nope/entries", "", bearer(ivan)); rec.Code != 404 {
		t.Fatalf("missing graph: %d", rec.Code)
	}
	if a := h.entries(g.ID, "", bearer(ivan)); len(a.Entries) != 0 || a.More || a.Entries == nil {
		t.Fatalf("empty journal: %+v", a)
	}
	for i := 1; i <= 5; i++ {
		rec := h.call("POST", "/api/v1/graphs/"+g.ID+"/entries", fmt.Sprintf(`{"kind":"comment","body":"c%d"}`, i), web("maria"))
		if rec.Code != 201 {
			t.Fatalf("post: %d %s", rec.Code, rec.Body)
		}
	}
	seqs := func(a entriesAnswer) string {
		var s []int64
		for _, e := range a.Entries {
			s = append(s, e.Seq)
		}
		return fmt.Sprint(s, a.More)
	}
	for q, want := range map[string]string{
		"":                            "[1 2 3 4 5] false",
		"?since=0&limit=2":            "[1 2] true",
		"?since=2&limit=2":            "[3 4] true",
		"?since=4&limit=2":            "[5] false",
		"?since=5":                    "[] false",
		"?since=99999999999999999999": "[] false",
		"?limit=99999":                "[1 2 3 4 5] false",
		"?since=3&limit=2":            "[4 5] false",
	} {
		if got := seqs(h.entries(g.ID, q, bearer(ivan))); got != want {
			t.Errorf("%s: %s, want %s", q, got, want)
		}
	}
	for q, field := range map[string]string{
		"?since=-1": "since", "?since=1.5": "since", "?since=": "since", "?since=a": "since",
		"?limit=0": "limit", "?limit=-3": "limit", "?limit=": "limit", "?limit=2e2": "limit",
	} {
		rec := h.call("GET", "/api/v1/graphs/"+g.ID+"/entries"+q, "", bearer(ivan))
		if e := errOf(t, rec); rec.Code != 400 || e.Error.Code != "invalid" || deref(e.Error.Field) != field {
			t.Errorf("%s: %d %s", q, rec.Code, rec.Body)
		}
	}
}

func TestEntriesLimitDefaultAndMax(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	// write the rows directly: 600 requests would only slow the test down
	for i := 1; i <= 600; i++ {
		err := appendEntry(t.Context(), h.st.DB, g.ID, int64(i), newEntry{kind: "comment", body: &g.ID,
			authorID: g.Owner.ID, via: viaWeb, at: "2026-12-08T10:00:00.000Z"})
		if err != nil {
			t.Fatal(err)
		}
	}
	if a := h.entries(g.ID, "", bearer(ivan)); len(a.Entries) != 200 || !a.More {
		t.Fatalf("default page: %d %v", len(a.Entries), a.More)
	}
	if a := h.entries(g.ID, "?limit=1000", bearer(ivan)); len(a.Entries) != 500 || !a.More || a.Entries[499].Seq != 500 {
		t.Fatalf("limit over 500: %d %v", len(a.Entries), a.More)
	}
	rec := h.call("POST", "/api/v1/graphs/"+g.ID+"/entries", `{"kind":"comment","body":"x"}`, web("maria"))
	var e entry
	mustJSON(t, rec, &e)
	if e.Seq != 601 {
		t.Fatalf("next seq %d", e.Seq)
	}
}

func TestEntryIdempotency(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	path := "/api/v1/graphs/" + g.ID + "/entries"
	send := func(b string) *httptest.ResponseRecorder {
		return h.call("POST", path, b, bearer(ivan), header("Idempotency-Key", "note-1"))
	}
	first := send(`{"kind":"decision","body":"keep it"}`)
	again := send(`{"kind":"decision","body":"keep it"}`)
	if first.Code != 201 || again.Code != 201 || first.Body.String() != again.Body.String() {
		t.Fatalf("repeat: %d %s / %d %s", first.Code, first.Body, again.Code, again.Body)
	}
	if rec := send(`{"kind":"decision","body":"other"}`); rec.Code != 409 || errOf(t, rec).Error.Code != "idempotency_key_reused" {
		t.Fatalf("other body: %d %s", rec.Code, rec.Body)
	}
	if n := len(h.entries(g.ID, "", bearer(ivan)).Entries); n != 1 {
		t.Fatalf("%d entries", n)
	}
	// a key of the same person on another endpoint is another key
	if rec := h.call("POST", "/api/v1/graphs", `{"snapshot":`+minimal+`}`, bearer(ivan), header("Idempotency-Key", "note-1")); rec.Code != 201 {
		t.Fatalf("publish with the same key: %d", rec.Code)
	}
	if rec := h.call("POST", path, `{"kind":"decision","body":"x"}`, bearer(ivan), header("Idempotency-Key", "bad key")); rec.Code != 400 {
		t.Fatalf("bad key: %d", rec.Code)
	}
}

func TestPostEntryErrorsOrder(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	maria := h.person("maria")
	g := h.publish(ivan, minimal)
	path := "/api/v1/graphs/" + g.ID + "/entries"
	for _, c := range []struct {
		name, path, body string
		o                opt
		status           int
		code             string
	}{
		{"anonymous", path, `{}`, nil, 401, "unauthorized"},
		{"missing graph", "/api/v1/graphs/nope/entries", `{"kind":"comment","body":"x"}`, web("maria"), 404, "not_found"},
		{"another's fm, bad JSON", path, `{`, bearer(maria), 403, "forbidden"},
		{"bad JSON", path, `[1]`, web("maria"), 400, "bad_json"},
		{"too large", path, `{"kind":"comment","body":"` + strings.Repeat("x", 70000) + `"}`, web("maria"), 413, "too_large"},
		{"web without Origin", path, `{"kind":"comment","body":"x"}`, func(r *http.Request) { web("maria")(r); r.Header.Del("Origin") }, 403, "bad_origin"},
	} {
		var opts []opt
		if c.o != nil {
			opts = append(opts, c.o)
		}
		rec := h.call("POST", c.path, c.body, opts...)
		if rec.Code != c.status || errOf(t, rec).Error.Code != c.code {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	rec := h.call("POST", path, `{"kind":"comment","body":"x"}`, web("maria"), header("Content-Type", "text/plain"))
	if rec.Code != 415 {
		t.Errorf("text/plain: %d", rec.Code)
	}
}

func TestHide(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	alice := h.person("alice") // admin
	g := h.publish(ivan, `{"version":1,"lang":"en","stages":["plan","done"],"items":[{"id":"A1","title":"First","stage":0,"status":"todo"}]}`)
	path := "/api/v1/graphs/" + g.ID + "/entries"
	post := func(b string, o opt) entry {
		rec := h.call("POST", path, b, o)
		if rec.Code != 201 {
			t.Fatalf("post: %d %s", rec.Code, rec.Body)
		}
		var e entry
		mustJSON(t, rec, &e)
		return e
	}
	secret := "the password is hunter2"
	secretReq := `{"kind":"decision","item":"A1","body":"` + secret + `"}`
	mine := post(secretReq, func(r *http.Request) { bearer(ivan)(r); r.Header.Set("Idempotency-Key", "k1") }) // 1
	theirs := post(`{"kind":"comment","body":"maria's"}`, web("maria"))                                       // 2
	hide := func(seq int64, b string, o opt) *httptest.ResponseRecorder {
		return h.call("POST", fmt.Sprintf("%s/%d/hide", path, seq), b, o)
	}
	for _, c := range []struct {
		name   string
		rec    *httptest.ResponseRecorder
		status int
		code   string
	}{
		{"someone else's entry", hide(theirs.Seq, "{}", bearer(ivan)), 403, "forbidden"},
		{"someone else's, from the web", hide(mine.Seq, "{}", web("maria")), 403, "forbidden"},
		{"an admin's token", hide(theirs.Seq, "{}", bearer(alice)), 403, "forbidden"},
		{"no such entry", hide(99, "{}", bearer(ivan)), 404, "not_found"},
		{"seq 0", hide(0, "{}", bearer(ivan)), 404, "not_found"},
		{"seq not a number", h.call("POST", path+"/x/hide", "{}", bearer(ivan)), 404, "not_found"},
		{"missing graph", h.call("POST", "/api/v1/graphs/nope/entries/1/hide", "{}", bearer(ivan)), 404, "not_found"},
		{"forbidden before a bad body", hide(theirs.Seq, "{", bearer(ivan)), 403, "forbidden"},
		{"long reason", hide(mine.Seq, `{"reason":"`+strings.Repeat("ж", 501)+`"}`, bearer(ivan)), 400, "too_long"},
		{"reason as a number", hide(mine.Seq, `{"reason":5}`, bearer(ivan)), 400, "invalid"},
		{"control character in the reason", hide(mine.Seq, `{"reason":"a\u001bb"}`, bearer(ivan)), 400, "invalid"},
		{"unknown field", hide(mine.Seq, `{"why":"x"}`, bearer(ivan)), 400, "unknown_field"},
		{"no body", hide(mine.Seq, "", bearer(ivan)), 415, "unsupported_media_type"},
	} {
		if c.rec.Code != c.status || errOf(t, c.rec).Error.Code != c.code {
			t.Errorf("%s: %d %s", c.name, c.rec.Code, c.rec.Body)
		}
	}
	if n := len(h.entries(g.ID, "", bearer(ivan)).Entries); n != 2 {
		t.Fatalf("refused hides wrote entries: %d", n)
	}

	// the author hides from fm, with a reason of exactly 500 characters
	reason := "pasted a secret " + strings.Repeat("ж", 484)
	rec := hide(mine.Seq, `{"reason":"`+reason+`"}`, bearer(ivan))
	if rec.Code != 200 {
		t.Fatalf("hide: %d %s", rec.Code, rec.Body)
	}
	var record entry
	mustJSON(t, rec, &record)
	if record.Seq != 3 || record.Kind != "hide" || record.Body != nil || record.Item != nil || *record.ReplyTo != mine.Seq ||
		record.Via != "agent" || record.Hidden || record.Author.Login != "ivan" {
		t.Fatalf("hide record %+v", record)
	}
	// again: the first record, nothing new; also for an admin
	for _, o := range []opt{bearer(ivan), web("alice")} {
		if rec := hide(mine.Seq, `{"reason":"again"}`, o); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"seq":3,`) {
			t.Fatalf("hide again: %d %s", rec.Code, rec.Body)
		}
	}
	// a hide record cannot be hidden
	if rec := hide(record.Seq, "{}", bearer(ivan)); rec.Code != 400 || errOf(t, rec).Error.Code != "invalid" {
		t.Fatalf("hide a hide record: %d %s", rec.Code, rec.Body)
	}
	// an admin on the web hides another's entry
	if rec := hide(theirs.Seq, "{}", web("alice")); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"via":"web"`) {
		t.Fatalf("admin hide: %d %s", rec.Code, rec.Body)
	}
	got := h.entries(g.ID, "", web("maria"))
	if len(got.Entries) != 4 {
		t.Fatalf("%d entries", len(got.Entries))
	}
	first := got.Entries[0]
	if !first.Hidden || first.Body != nil || first.Kind != "decision" || *first.Item != "A1" || first.Author.Login != "ivan" {
		t.Fatalf("tombstone %+v", first)
	}
	// a reply to a hidden entry or a hide record is refused
	for _, seq := range []int64{1, 3} {
		rec := h.call("POST", path, fmt.Sprintf(`{"kind":"answer","body":"x","reply_to":%d}`, seq), web("maria"))
		if rec.Code != 400 || deref(errOf(t, rec).Error.Field) != "reply_to" {
			t.Fatalf("reply to %d: %d %s", seq, rec.Code, rec.Body)
		}
	}

	// the hidden text and the reason are in the audit table, and nowhere else
	var private string
	err := h.st.DB.QueryRow("SELECT private FROM audit WHERE event = 'entry_hidden' AND graph_id = ? AND user_id = ?",
		g.ID, g.Owner.ID).Scan(&private)
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]string
	if err := json.Unmarshal([]byte(private), &p); err != nil || p["body"] != secret || p["reason"] != reason {
		t.Fatalf("audit private %q", private)
	}
	var stored int
	err = h.st.DB.QueryRow(`SELECT (SELECT count(*) FROM entries WHERE body LIKE '%hunter2%') +
		(SELECT count(*) FROM idempotency_keys WHERE response LIKE '%hunter2%')`).Scan(&stored)
	if err != nil || stored != 0 {
		t.Fatal("the hidden text is still in entries or idempotency_keys")
	}
	// a repeat of the first request gets the entry as it is now: a tombstone
	rec = h.call("POST", path, secretReq, bearer(ivan), header("Idempotency-Key", "k1"))
	var again entry
	mustJSON(t, rec, &again)
	if rec.Code != 201 || again.Seq != mine.Seq || !again.Hidden || again.Body != nil {
		t.Fatalf("repeat after hide: %d %s", rec.Code, rec.Body)
	}
	var details string
	if err := h.st.DB.QueryRow("SELECT group_concat(details) FROM audit").Scan(&details); err != nil || details == "" {
		t.Fatalf("audit details %q: %v", details, err)
	}
	for _, where := range []string{h.logs.String(), details} {
		if strings.Contains(where, "hunter2") || strings.Contains(where, "pasted a secret") {
			t.Fatalf("the hidden text leaked: %s", where)
		}
	}
	if !strings.Contains(h.logs.String(), `"event":"entry_hidden"`) {
		t.Fatal("no entry_hidden on stdout")
	}
}

func TestExport(t *testing.T) {
	var f entriesCases
	readFixture(t, "entries/cases.json", &f)
	h := newHub(t)
	id := h.fixtureGraph(f)
	if rec := h.call("GET", "/api/v1/graphs/"+id+"/export", "", nil...); rec.Code != 401 {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	if rec := h.call("GET", "/api/v1/graphs/nope/export", "", web("maria")); rec.Code != 404 {
		t.Fatalf("missing: %d", rec.Code)
	}
	rec := h.call("GET", "/api/v1/graphs/"+id+"/export", "", web("maria"))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("export: %d %v", rec.Code, rec.Header())
	}
	var doc struct {
		Format   string         `json:"format"`
		Version  int            `json:"version"`
		Graph    metadata       `json:"graph"`
		Snapshot snapshotAnswer `json:"snapshot"`
		Entries  []entry        `json:"entries"`
	}
	mustJSON(t, rec, &doc)
	if doc.Format != "flagman-hub-export" || doc.Version != 1 || doc.Graph.ID != id || doc.Graph.LastSeq != 3 ||
		doc.Graph.URL != base+"/g/"+id || doc.Snapshot.Rev != 1 || len(doc.Entries) != 3 {
		t.Fatalf("export %+v", doc)
	}
	var snap, want any
	_ = json.Unmarshal(doc.Snapshot.Snapshot, &snap)
	_ = json.Unmarshal(f.State.Snapshot, &want)
	if !reflect.DeepEqual(snap, want) {
		t.Fatalf("snapshot %s", doc.Snapshot.Snapshot)
	}
	for i, e := range doc.Entries {
		if !sameEntry(e, f.State.Entries[i]) {
			t.Errorf("entry %d: %+v", i+1, e)
		}
	}
	var n int
	_ = h.st.DB.QueryRow("SELECT count(*) FROM audit WHERE event = 'graph_exported' AND graph_id = ?", id).Scan(&n)
	if n != 1 || !strings.Contains(h.logs.String(), `"event":"graph_exported"`) {
		t.Fatalf("export audited %d times", n)
	}
}

func TestDeleteTakesTheJournal(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	h.call("POST", "/api/v1/graphs/"+g.ID+"/entries", `{"kind":"comment","body":"x"}`, web("maria"))
	if rec := h.call("DELETE", "/api/v1/graphs/"+g.ID, "", web("alice")); rec.Code != 204 {
		t.Fatalf("delete: %d", rec.Code)
	}
	var entries, audited int
	_ = h.st.DB.QueryRow("SELECT count(*) FROM entries WHERE graph_id = ?", g.ID).Scan(&entries)
	_ = h.st.DB.QueryRow("SELECT count(*) FROM audit WHERE event = 'graph_deleted' AND graph_id = ?", g.ID).Scan(&audited)
	if entries != 0 || audited != 1 {
		t.Fatalf("after delete: %d entries, %d audit records", entries, audited)
	}
	for _, p := range []string{"/entries", "/export"} {
		if rec := h.call("GET", "/api/v1/graphs/"+g.ID+p, "", bearer(ivan)); rec.Code != 404 {
			t.Fatalf("%s after delete: %d", p, rec.Code)
		}
	}
}

// TestAuditRecords: every action of #60's list leaves a record in the table and on stdout.
func TestAuditRecords(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan") // sign_in through the proxy
	g := h.publish(ivan, minimal)
	h.call("POST", "/api/v1/graphs/"+g.ID+"/entries", `{"kind":"decision","body":"x"}`, bearer(ivan))
	h.call("POST", "/api/v1/graphs/"+g.ID+"/entries/1/hide", "{}", bearer(ivan))
	h.call("GET", "/api/v1/graphs/"+g.ID+"/export", "", bearer(ivan))
	h.call("DELETE", "/api/v1/graphs/"+g.ID, "", bearer(ivan))
	for _, event := range []string{"graph_published", "entry_hidden", "graph_exported", "graph_deleted"} {
		var n int
		_ = h.st.DB.QueryRow("SELECT count(*) FROM audit WHERE event = ? AND graph_id = ? AND user_id = ?",
			event, g.ID, g.Owner.ID).Scan(&n)
		if n != 1 || !strings.Contains(h.logs.String(), `"event":"`+event+`"`) {
			t.Errorf("%s: %d records", event, n)
		}
	}
}

// writeEntry writes an entry of wait-since.json: web entries are maria's, agent ones are
// the owner's, a hide hides maria's entry from the web.
func (h *hub) writeEntry(id string, e map[string]any, seq int64, owner string) {
	h.t.Helper()
	var rec *httptest.ResponseRecorder
	if e["kind"] == "hide" {
		rec = h.call("POST", fmt.Sprintf("/api/v1/graphs/%s/entries/%v/hide", id, e["reply_to"]), "{}", web("maria"))
	} else {
		o := web("maria")
		if e["via"] == "agent" {
			o = bearer(owner)
		}
		rec = h.call("POST", "/api/v1/graphs/"+id+"/entries", body(map[string]any{"kind": e["kind"], "item": e["item"],
			"body": e["body"], "reply_to": e["reply_to"]}), o)
	}
	var got entry
	mustJSON(h.t, rec, &got)
	if rec.Code/100 != 2 || got.Seq != seq {
		h.t.Fatalf("entry %d: %d %s", seq, rec.Code, rec.Body)
	}
}

// checkAnswered compares the items that are answered (protocol "Answers and wait-me"), as
// a client works them out from the snapshot and the journal, with the fixture.
func (h *hub) checkAnswered(id, note string, want []string, tok string) {
	h.t.Helper()
	var s snapshotAnswer
	mustJSON(h.t, h.call("GET", "/api/v1/graphs/"+id+"/snapshot", "", bearer(tok)), &s)
	got := []string{}
	for item, since := range s.WaitSince {
		for _, e := range h.entries(id, "", bearer(tok)).Entries {
			if !e.Hidden && e.Kind == "answer" && e.Item != nil && *e.Item == item && e.Via == "web" && e.Seq > since {
				got = append(got, item)
				break
			}
		}
	}
	sort.Strings(got)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		h.t.Errorf("%s: answered %v, want %v", note, got, want)
	}
}
