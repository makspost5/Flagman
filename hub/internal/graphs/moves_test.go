package graphs

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// movesSnapshot has three stages, A1 doing on the first, A2 not started.
const movesSnapshot = `{"version":1,"lang":"en","stages":["plan","code","done"],"items":[` +
	`{"id":"A1","title":"First","stage":0,"status":"doing"},{"id":"A2","title":"Second","stage":-1,"status":"todo"}]}`

// withItems is movesSnapshot with other items.
func withItems(items string) string {
	return `{"version":1,"lang":"en","stages":["plan","code","done"],"items":[` + items + `]}`
}

func (h *hub) move(id string, req map[string]any, o ...opt) *httptest.ResponseRecorder {
	h.t.Helper()
	req["kind"] = "move"
	return h.call("POST", "/api/v1/graphs/"+id+"/entries", body(req), o...)
}

// moved writes a move that the hub must take, and returns the entry.
func (h *hub) moved(id string, req map[string]any, o opt) entry {
	h.t.Helper()
	rec := h.move(id, req, o)
	if rec.Code != http.StatusCreated {
		h.t.Fatalf("move %v: %d %s", req, rec.Code, rec.Body)
	}
	var e entry
	mustJSON(h.t, rec, &e)
	return e
}

func (h *hub) put(id string, baseRev int64, snapshot, tok string) putAnswer {
	h.t.Helper()
	rec := h.call("PUT", "/api/v1/graphs/"+id+"/snapshot", fmt.Sprintf(`{"base_rev":%d,"snapshot":%s}`, baseRev, snapshot), bearer(tok))
	if rec.Code != http.StatusOK {
		h.t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	var a putAnswer
	mustJSON(h.t, rec, &a)
	return a
}

func (h *hub) history(id, item, query string, o opt) historyAnswer {
	h.t.Helper()
	rec := h.call("GET", "/api/v1/graphs/"+id+"/items/"+url.PathEscape(item)+"/history"+query, "", o)
	if rec.Code != http.StatusOK {
		h.t.Fatalf("history of %s: %d %s", item, rec.Code, rec.Body)
	}
	var a historyAnswer
	mustJSON(h.t, rec, &a)
	if a.Changes == nil {
		h.t.Fatalf("history of %s: changes is null", item)
	}
	return a
}

// describe writes a change as "rev from>to by #seq", places as status/stage and "-" for none.
func describe(c change) string {
	p := func(x *place) string {
		if x == nil {
			return "-"
		}
		return fmt.Sprintf("%s/%d", x.Status, x.Stage)
	}
	seq := "-"
	if c.MoveSeq != nil {
		seq = fmt.Sprint(*c.MoveSeq)
	}
	return fmt.Sprintf("%d %s>%s %s #%s", c.Rev, p(c.From), p(c.To), c.By.Login, seq)
}

func describeAll(a historyAnswer) string {
	var out []string
	for _, c := range a.Changes {
		out = append(out, describe(c))
	}
	return strings.Join(out, "; ")
}

func TestMoveEntry(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	h.person("maria")
	g := h.publish(ivan, movesSnapshot)
	srv := h.serve(nil)
	browser := open(t, srv, g.ID, "", http.StatusOK, web("maria"))
	browser.start(g.ID, 1)

	e := h.moved(g.ID, map[string]any{"item": "A1", "status": "done", "base_rev": 1}, web("maria"))
	if e.Kind != "move" || e.Body != nil || e.Via != "web" || e.Author.Login != "maria" || e.Move == nil ||
		*e.Move != (moveInfo{From: place{"doing", 0}, To: place{"done", 0}, Rev: 1}) {
		t.Fatalf("move %+v %+v", e, e.Move)
	}
	// the stream carries it as an entry, with the move
	if got := entrySeq(t, browser.next(2*time.Second)); got.Move == nil || got.Move.To.Status != "done" {
		t.Fatalf("entry event %+v", got)
	}
	// the hub never changes the snapshot
	var s snapshotAnswer
	mustJSON(t, h.call("GET", "/api/v1/graphs/"+g.ID+"/snapshot", "", web("maria")), &s)
	if s.Rev != 1 || !strings.Contains(string(s.Snapshot), `"status":"doing"`) {
		t.Fatalf("snapshot after a move: %d %s", s.Rev, s.Snapshot)
	}
	// other kinds have no move
	h.comment(g.ID, "x", web("maria"))
	if got := h.entries(g.ID, "?since=1", web("maria")).Entries[0]; got.Move != nil {
		t.Fatalf("comment with a move: %+v", got)
	}
	if !strings.Contains(h.call("GET", "/api/v1/graphs/"+g.ID+"/entries?since=1", "", web("maria")).Body.String(), `"move":null`) {
		t.Fatal("a comment's move is not null")
	}

	// audited, with what moved where
	var details string
	err := h.st.DB.QueryRow("SELECT details FROM audit WHERE event = 'item_moved' AND graph_id = ?", g.ID).Scan(&details)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"login":"maria"`, `"item":"A1"`, `"seq":1`, `"from":{"status":"doing","stage":0}`, `"to":{"status":"done","stage":0}`} {
		if !strings.Contains(details, want) {
			t.Errorf("audit details %s lack %s", details, want)
		}
	}
	if !strings.Contains(h.logs.String(), `"event":"item_moved"`) {
		t.Error("no item_moved on stdout")
	}

	// from and rev come from the snapshot of the moment
	h.put(g.ID, 1, withItems(`{"id":"A1","title":"First","stage":1,"status":"review"},{"id":"A2","title":"Second","stage":-1,"status":"todo"}`), ivan)
	e = h.moved(g.ID, map[string]any{"item": "A1", "status": "wait-me", "base_rev": 2, "body": "Which policy?"}, web("ivan"))
	if *e.Move != (moveInfo{From: place{"review", 1}, To: place{"wait-me", 1}, Rev: 2}) || orEmpty(e.Body) != "Which policy?" || e.Via != "web" {
		t.Fatalf("move on rev 2: %+v %+v", e, e.Move)
	}
	// a move based on an older snapshot is refused with the current rev when its item changed
	// since; one whose item did not change is taken, with from and rev of now
	rec := h.move(g.ID, map[string]any{"item": "A1", "stage": 2, "base_rev": 1}, web("maria"))
	if er := errOf(t, rec); rec.Code != http.StatusConflict || er.Error.Code != "rev_conflict" || er.Error.Details["rev"] != float64(2) {
		t.Fatalf("old base_rev: %d %s", rec.Code, rec.Body)
	}
	if e := h.moved(g.ID, map[string]any{"item": "A2", "stage": 0, "base_rev": 1}, web("maria")); *e.Move != (moveInfo{From: place{"todo", -1}, To: place{"todo", 0}, Rev: 2}) {
		t.Fatalf("old base_rev, item unchanged: %+v", e.Move)
	}
	// ... before the item is checked
	rec = h.move(g.ID, map[string]any{"item": "Z9", "stage": 0, "base_rev": 1}, web("maria"))
	if rec.Code != http.StatusConflict {
		t.Fatalf("old base_rev and a missing item: %d %s", rec.Code, rec.Body)
	}
	// fm cannot move, even its owner's
	if rec := h.move(g.ID, map[string]any{"item": "A2", "stage": 0, "base_rev": 2}, bearer(ivan)); rec.Code != http.StatusForbidden {
		t.Fatalf("move from fm: %d %s", rec.Code, rec.Body)
	}

	// hiding drops the note and keeps the move
	if rec := h.call("POST", fmt.Sprintf("/api/v1/graphs/%s/entries/%d/hide", g.ID, e.Seq), "{}", web("ivan")); rec.Code != http.StatusOK {
		t.Fatalf("hide: %d %s", rec.Code, rec.Body)
	}
	got := h.entries(g.ID, fmt.Sprintf("?since=%d&limit=1", e.Seq-1), web("maria")).Entries[0]
	if !got.Hidden || got.Body != nil || got.Move == nil || got.Move.To.Status != "wait-me" {
		t.Fatalf("hidden move %+v", got)
	}

	// a repeat with the same key gets the same move back and writes nothing
	key := header("Idempotency-Key", "move-1")
	first := h.move(g.ID, map[string]any{"item": "A2", "stage": 0, "base_rev": 2}, web("maria"), key)
	again := h.move(g.ID, map[string]any{"item": "A2", "stage": 0, "base_rev": 2}, web("maria"), key)
	if first.Code != 201 || again.Code != 201 || first.Body.String() != again.Body.String() {
		t.Fatalf("repeat: %d %s / %d %s", first.Code, first.Body, again.Code, again.Body)
	}
	var n int
	_ = h.st.DB.QueryRow("SELECT count(*) FROM audit WHERE event = 'item_moved' AND graph_id = ?", g.ID).Scan(&n)
	if n != 4 {
		t.Fatalf("%d item_moved records, want 4", n)
	}
}

func TestMoveRules(t *testing.T) {
	places := map[string]place{"A1": {"doing", 0}, "A2": {"wait-me", 2}}
	str := func(s string) *string { return &s }
	num := func(n int64) *int64 { return &n }
	for _, c := range []struct {
		name          string
		item          string
		status        *string
		stage         *int64
		want, problem string
	}{
		{"status", "A1", str("done"), nil, "doing/0>done/0", ""},
		{"stage", "A1", nil, num(2), "doing/0>doing/2", ""},
		{"both", "A2", str("review"), num(-1), "wait-me/2>review/-1", ""},
		{"no such item", "A9", str("done"), nil, "", "item"},
		{"stage past the last", "A1", nil, num(3), "", "stage"},
		{"stage below -1", "A1", nil, num(-2), "", "stage"},
		{"no change", "A1", str("doing"), num(0), "", "status"},
		{"no change in status alone", "A2", str("wait-me"), nil, "", "status"},
	} {
		from, to, p := decideMove(places, 3, c.item, c.status, c.stage)
		got, problem := "", ""
		if p != nil {
			problem = p.Field
		} else {
			got = fmt.Sprintf("%s/%d>%s/%d", from.Status, from.Stage, to.Status, to.Stage)
		}
		if got != c.want || problem != c.problem {
			t.Errorf("%s: %q %q, want %q %q", c.name, got, problem, c.want, c.problem)
		}
	}
}

func TestItemChangeRules(t *testing.T) {
	old := map[string]place{"A1": {"doing", 0}, "A2": {"todo", -1}, "A3": {"done", 2}}
	cur := map[string]place{"A1": {"done", 0}, "A2": {"todo", -1}, "A4": {"todo", -1}}
	var got []string
	for _, c := range itemChanges(old, cur) {
		got = append(got, c.item+" "+describe(change{From: c.from, To: c.to}))
	}
	want := "A1 0 doing/0>done/0  #-|A3 0 done/2>-  #-|A4 0 ->todo/-1  #-"
	if strings.Join(got, "|") != want {
		t.Fatalf("changes %q, want %q", strings.Join(got, "|"), want)
	}
	if len(itemChanges(old, old)) != 0 {
		t.Fatal("no change, but changes")
	}
	p, stages, err := placesOf([]byte(movesSnapshot))
	if err != nil || len(p) != 2 || p["A2"] != (place{"todo", -1}) || stages != 3 {
		t.Fatalf("places %v %d %v", p, stages, err)
	}
	then := map[string]place{"A1": {"doing", 0}, "A2": {"todo", -1}}
	now := map[string]place{"A1": {"done", 0}, "A2": {"todo", -1}, "A4": {"todo", -1}}
	for _, c := range []struct {
		item          string
		same, changed bool
		want          bool
	}{
		{"A2", true, false, true}, {"A2", false, false, false}, {"A2", true, true, false}, {"A1", true, false, false},
		{"A4", true, false, false}, {"A9", true, false, false},
	} {
		if got := staleMoveOK(then, now, c.item, c.same, c.changed); got != c.want {
			t.Errorf("stale move of %s, same stages %v, changed %v: %v", c.item, c.same, c.changed, got)
		}
	}
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{`{"stages":["plan","code"]}`, `{"stages":["plan","code"]}`, true},
		{`{"stages":["plan","code"]}`, `{"stages":["spec","plan","code"]}`, false},
		{`{"stages":["plan","code"]}`, `{"stages":["plan","build"]}`, false},
		{`{}`, `{}`, true},
		{`{}`, `{"stages":[]}`, false},
	} {
		if got, err := sameStages([]byte(c.a), []byte(c.b)); err != nil || got != c.want {
			t.Errorf("sameStages %s %s: %v %v", c.a, c.b, got, err)
		}
	}
	m := moveInfo{From: place{"doing", 0}, To: place{"done", 0}, Rev: 3}
	asked := diff{item: "A1", from: &place{"doing", 0}, to: &place{"done", 0}}
	for _, c := range []struct {
		name      string
		d         diff
		rev, last int64
		want      bool
	}{
		{"asked for", asked, 4, 0, true},
		{"asked for, item changed before the move", asked, 4, 3, true},
		{"item changed on the hub since", asked, 6, 5, false},
		{"another change", diff{item: "A1", from: &place{"doing", 0}, to: &place{"review", 0}}, 4, 0, false},
		{"item went", diff{item: "A1", from: &place{"doing", 0}}, 4, 0, false},
		{"same snapshot", asked, 3, 0, false},
	} {
		if got := movedBy(m, c.d, c.rev, c.last); got != c.want {
			t.Errorf("movedBy, %s: %v", c.name, got)
		}
	}
	if !moveOpen(m, false, 3) || moveOpen(m, true, 0) || moveOpen(m, false, 4) {
		t.Error("moveOpen")
	}
	if n, ok := historyLimit("", false); n != 50 || !ok {
		t.Fatalf("default limit %d", n)
	}
	for q, want := range map[string]int{"1": 1, "200": 200, "201": 200, "99999999999999999999": 200} {
		if n, ok := historyLimit(q, true); n != want || !ok {
			t.Errorf("limit %s: %d %v", q, n, ok)
		}
	}
	for _, q := range []string{"0", "-1", "", "a", "1.5"} {
		if _, ok := historyLimit(q, true); ok {
			t.Errorf("limit %q taken", q)
		}
	}
}

func TestItemHistory(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	h.person("maria")
	g := h.publish(ivan, movesSnapshot)
	path := "/api/v1/graphs/" + g.ID + "/items/A1/history"
	if rec := h.call("GET", path, "", nil...); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	if rec := h.call("GET", "/api/v1/graphs/nope/items/A1/history", "", web("maria")); rec.Code != http.StatusNotFound {
		t.Fatalf("missing graph: %d", rec.Code)
	}
	if rec := h.call("GET", path+"?limit=0", "", web("maria")); rec.Code != 400 || deref(errOf(t, rec).Error.Field) != "limit" {
		t.Fatalf("limit 0: %d %s", rec.Code, rec.Body)
	}
	// the first snapshot writes nothing
	if a := h.history(g.ID, "A1", "", bearer(ivan)); len(a.Changes) != 0 || a.More {
		t.Fatalf("after publish: %+v", a)
	}

	// maria moves A1 to done; ivan's fm applies it, moves A2 himself and adds A3
	mv := h.moved(g.ID, map[string]any{"item": "A1", "status": "done", "base_rev": 1}, web("maria"))
	rev2 := withItems(`{"id":"A1","title":"First","stage":0,"status":"done"},{"id":"A2","title":"Second","stage":0,"status":"doing"},` +
		`{"id":"A3","title":"Third","stage":-1,"status":"todo"}`)
	h.put(g.ID, 1, rev2, ivan)
	for item, want := range map[string]string{
		"A1": fmt.Sprintf("2 doing/0>done/0 maria #%d", mv.Seq),
		"A2": "2 todo/-1>doing/0 ivan #-",
		"A3": "2 ->todo/-1 ivan #-",
		"Z9": "",
	} {
		if got := describeAll(h.history(g.ID, item, "", web("maria"))); got != want {
			t.Errorf("%s: %q, want %q", item, got, want)
		}
	}
	var c historyAnswer
	mustJSON(t, h.call("GET", path, "", web("maria")), &c)
	if at := c.Changes[0].At; at == "" || c.Changes[0].By.ID == "" {
		t.Fatalf("change %+v", c.Changes[0])
	}

	// the same snapshot again changes nothing and writes nothing; a new title writes nothing
	h.put(g.ID, 2, rev2, ivan)
	rev3 := withItems(`{"id":"A1","title":"First","stage":0,"status":"done"},{"id":"A2","title":"Second, renamed","stage":0,"status":"doing"}`)
	h.put(g.ID, 2, rev3, ivan)
	for item, want := range map[string]string{
		"A1": fmt.Sprintf("2 doing/0>done/0 maria #%d", mv.Seq),
		"A2": "2 todo/-1>doing/0 ivan #-",
		"A3": "3 todo/-1>- ivan #-; 2 ->todo/-1 ivan #-",
	} {
		if got := describeAll(h.history(g.ID, item, "", web("maria"))); got != want {
			t.Errorf("%s: %q, want %q", item, got, want)
		}
	}

	// a move counts once; a hidden one, and one that does not match, not at all
	review := h.moved(g.ID, map[string]any{"item": "A2", "status": "review", "base_rev": 3}, web("maria"))
	hidden := h.moved(g.ID, map[string]any{"item": "A1", "status": "todo", "base_rev": 3}, web("maria"))
	if rec := h.call("POST", fmt.Sprintf("/api/v1/graphs/%s/entries/%d/hide", g.ID, hidden.Seq), "{}", web("maria")); rec.Code != http.StatusOK {
		t.Fatalf("hide: %d %s", rec.Code, rec.Body)
	}
	h.put(g.ID, 3, withItems(`{"id":"A1","title":"First","stage":0,"status":"todo"},{"id":"A2","title":"Second","stage":0,"status":"review"}`), ivan)
	h.put(g.ID, 4, withItems(`{"id":"A1","title":"First","stage":0,"status":"todo"},{"id":"A2","title":"Second","stage":0,"status":"doing"}`), ivan)
	h.put(g.ID, 5, withItems(`{"id":"A1","title":"First","stage":0,"status":"todo"},{"id":"A2","title":"Second","stage":0,"status":"review"}`), ivan)
	h.moved(g.ID, map[string]any{"item": "A2", "status": "done", "base_rev": 6}, web("maria"))
	h.put(g.ID, 6, withItems(`{"id":"A1","title":"First","stage":0,"status":"todo"},{"id":"A2","title":"Second","stage":2,"status":"review"}`), ivan)
	want := fmt.Sprintf("7 review/0>review/2 ivan #-; 6 doing/0>review/0 ivan #-; 5 review/0>doing/0 ivan #-; 4 doing/0>review/0 maria #%d; 2 todo/-1>doing/0 ivan #-", review.Seq)
	if got := describeAll(h.history(g.ID, "A2", "", web("maria"))); got != want {
		t.Errorf("A2: %q,\n want %q", got, want)
	}
	if got := describeAll(h.history(g.ID, "A1", "?limit=1", web("maria"))); got != "4 done/0>todo/0 ivan #-" {
		t.Errorf("A1: %q", got)
	}
	if a := h.history(g.ID, "A2", "?limit=2", bearer(ivan)); len(a.Changes) != 2 || !a.More || a.Changes[0].Rev != 7 {
		t.Errorf("limit 2: %+v", a)
	}
	if a := h.history(g.ID, "A2", "?limit=5", bearer(ivan)); len(a.Changes) != 5 || a.More {
		t.Errorf("limit 5: %+v", a)
	}

	// the export has every change; deleting the graph takes them
	var doc struct {
		ItemChanges []struct {
			Item string `json:"item"`
			change
		} `json:"item_changes"`
	}
	mustJSON(t, h.call("GET", "/api/v1/graphs/"+g.ID+"/export", "", web("maria")), &doc)
	if len(doc.ItemChanges) != 9 || doc.ItemChanges[0].Rev != 2 || doc.ItemChanges[8].Rev != 7 || doc.ItemChanges[8].Item != "A2" {
		t.Fatalf("export: %+v", doc.ItemChanges)
	}
	if rec := h.call("DELETE", "/api/v1/graphs/"+g.ID, "", bearer(ivan)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	var n int
	_ = h.st.DB.QueryRow("SELECT count(*) FROM item_changes WHERE graph_id = ?", g.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("%d changes after delete", n)
	}
}

// A move based on an older snapshot is taken only while the hub keeps that snapshot and
// the item is as it was then, with no change since.
func TestStaleMoves(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	h.person("maria")
	g := h.publish(ivan, movesSnapshot)
	h.put(g.ID, 1, withItems(`{"id":"A1","title":"First","stage":1,"status":"review"},{"id":"A2","title":"Second","stage":-1,"status":"todo"}`), ivan)
	refused := func(name string, req map[string]any, rev float64) {
		t.Helper()
		rec := h.move(g.ID, req, web("maria"))
		if er := errOf(t, rec); rec.Code != http.StatusConflict || er.Error.Code != "rev_conflict" || er.Error.Details["rev"] != rev {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if e := h.moved(g.ID, map[string]any{"item": "A2", "status": "doing", "base_rev": 1}, web("maria")); e.Move.Rev != 2 || e.Move.From != (place{"todo", -1}) {
		t.Fatalf("A2 unchanged since rev 1: %+v", e.Move)
	}
	refused("A1 changed since", map[string]any{"item": "A1", "status": "done", "base_rev": 1}, 2)
	refused("a rev from the future", map[string]any{"item": "A2", "status": "done", "base_rev": 3}, 2)
	refused("an item the old snapshot lacks", map[string]any{"item": "Z9", "status": "done", "base_rev": 1}, 2)
	// back where it was: as it was then, but it changed since
	h.put(g.ID, 2, movesSnapshot, ivan)
	refused("A1 changed and back", map[string]any{"item": "A1", "status": "done", "base_rev": 1}, 3)
	if e := h.moved(g.ID, map[string]any{"item": "A2", "status": "done", "base_rev": 2}, web("maria")); e.Move.Rev != 3 {
		t.Fatalf("A2 unchanged since rev 2: %+v", e.Move)
	}
	// a snapshot the hub no longer keeps
	if _, err := h.st.DB.Exec("DELETE FROM snapshots WHERE graph_id = ? AND rev = 1", g.ID); err != nil {
		t.Fatal(err)
	}
	refused("pruned snapshot", map[string]any{"item": "A2", "status": "review", "base_rev": 1}, 3)
	refused("base_rev 0", map[string]any{"item": "A2", "status": "review", "base_rev": 0}, 3)

	// a stage added at the front: stage 0 of the old snapshot is stage 1 now, so a move based
	// on it is refused though A2 is where it was, a status alone too
	h.put(g.ID, 3, `{"version":1,"lang":"en","stages":["idea","plan","code","done"],"items":[`+
		`{"id":"A1","title":"First","stage":1,"status":"doing"},{"id":"A2","title":"Second","stage":1,"status":"todo"}]}`, ivan)
	h.put(g.ID, 4, `{"version":1,"lang":"en","stages":["idea","plan","code","done"],"items":[`+
		`{"id":"A1","title":"First","stage":1,"status":"review"},{"id":"A2","title":"Second","stage":1,"status":"todo"}]}`, ivan)
	h.put(g.ID, 5, `{"version":1,"lang":"en","stages":["idea","plan","code","done"],"items":[`+
		`{"id":"A1","title":"First","stage":1,"status":"review"},{"id":"A2","title":"Second","stage":1,"status":"todo"}],"history":[]}`, ivan)
	refused("stages renamed since", map[string]any{"item": "A2", "status": "doing", "base_rev": 3}, 6)
	if e := h.moved(g.ID, map[string]any{"item": "A2", "stage": 2, "base_rev": 4}, web("maria")); e.Move.Rev != 6 || e.Move.To.Stage != 2 {
		t.Fatalf("same stages since rev 4: %+v", e.Move)
	}
}

// The moves of a graph are found by the index entries_moves, and GET snapshot stays quick
// with thousands of entries.
func TestMovesUseTheIndex(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	h.person("maria")
	g := h.publish(ivan, movesSnapshot)
	for name, q := range map[string]struct {
		query string
		args  []any
	}{
		"moveStates": {moveStatesQuery, []any{g.ID}},
		"openMoves":  {openMovesQuery, []any{g.ID, "A1", 0}},
	} {
		rows, err := h.st.DB.Query("EXPLAIN QUERY PLAN "+q.query, q.args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		text := strings.Join(plan, "\n")
		if !strings.Contains(text, "entries_moves") || strings.Contains(text, "SCAN e\n") || strings.HasSuffix(text, "SCAN e") {
			t.Errorf("%s does not use entries_moves:\n%s", name, text)
		}
	}

	// 6000 entries: comments, and moves of 50 items
	tx, err := h.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var uid string
	if err := tx.QueryRow("SELECT id FROM users WHERE login = 'maria'").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	for seq := 1; seq <= 6000; seq++ {
		kind, item, move := "comment", any(nil), any(nil)
		if seq%2 == 0 {
			kind, item = "move", fmt.Sprintf("B%d", seq%100)
			move = `{"from":{"status":"todo","stage":-1},"to":{"status":"done","stage":-1},"rev":1}`
		}
		_, err := tx.Exec(`INSERT INTO entries (graph_id, seq, item, kind, body, author_id, via, created_at, move)
			VALUES (?, ?, ?, ?, 'x', ?, 'web', '2026-12-08T10:00:00.000Z', ?)`, g.ID, seq, item, kind, uid, move)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec("UPDATE graphs SET last_seq = 6000 WHERE id = ?", g.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var s snapshotAnswer
	mustJSON(t, h.call("GET", "/api/v1/graphs/"+g.ID+"/snapshot", "", web("maria")), &s)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("GET snapshot took %v", took)
	}
	if len(s.Moves) != 50 || s.Moves["B2"].Seq != 5902 || !s.Moves["B2"].Open {
		t.Fatalf("moves: %d, B2 %+v", len(s.Moves), s.Moves["B2"])
	}
}

// A graph published before the hub kept the history of items: its changes are recorded only
// from its rev at the migration (history_from), so an older base_rev is refused, even when
// the item looks unchanged: it may have changed and come back with nothing recorded.
func TestStaleMovesBeforeHistory(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	h.person("maria")
	g := h.publish(ivan, movesSnapshot)
	h.put(g.ID, 1, withItems(`{"id":"A1","title":"First","stage":0,"status":"doing"},{"id":"A2","title":"Second","stage":0,"status":"doing"}`), ivan)
	h.put(g.ID, 2, movesSnapshot, ivan)
	// as if the migration found the graph at rev 3, with nothing recorded before
	if _, err := h.st.DB.Exec("UPDATE graphs SET history_from = 3 WHERE id = ?", g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec("DELETE FROM item_changes WHERE graph_id = ?", g.ID); err != nil {
		t.Fatal(err)
	}
	h.put(g.ID, 3, withItems(`{"id":"A1","title":"First","stage":0,"status":"doing"},{"id":"A2","title":"Second","stage":-1,"status":"todo"},`+
		`{"id":"A3","title":"Third","stage":-1,"status":"todo"}`), ivan)
	for _, c := range []struct {
		item string
		base int64
	}{{"A2", 1}, {"A1", 2}} {
		rec := h.move(g.ID, map[string]any{"item": c.item, "status": "done", "base_rev": c.base}, web("maria"))
		if er := errOf(t, rec); rec.Code != http.StatusConflict || er.Error.Code != "rev_conflict" || er.Error.Details["rev"] != float64(4) {
			t.Errorf("%s on base_rev %d, before the history: %d %s", c.item, c.base, rec.Code, rec.Body)
		}
	}
	if e := h.moved(g.ID, map[string]any{"item": "A1", "status": "done", "base_rev": 3}, web("maria")); e.Move.Rev != 4 {
		t.Fatalf("base_rev 3, where the history starts: %+v", e.Move)
	}
	// a graph published after the migration has its history from its first rev
	g2 := h.publish(ivan, movesSnapshot)
	var from int64
	if err := h.st.DB.QueryRow("SELECT history_from FROM graphs WHERE id = ?", g2.ID).Scan(&from); err != nil || from != 1 {
		t.Fatalf("history_from of a new graph: %d %v", from, err)
	}
}

// Who a change is credited to, and where the newest move of each item stands in GET snapshot.
func TestMoveCredit(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	h.person("maria")
	h.person("bob")
	g := h.publish(ivan, movesSnapshot)
	states := func() map[string]moveState {
		t.Helper()
		var s snapshotAnswer
		mustJSON(t, h.call("GET", "/api/v1/graphs/"+g.ID+"/snapshot", "", web("maria")), &s)
		if s.Moves == nil {
			t.Fatal("moves is null")
		}
		return s.Moves
	}
	if len(states()) != 0 {
		t.Fatal("moves before any move")
	}
	if !strings.Contains(h.call("GET", "/api/v1/graphs/"+g.ID+"/snapshot", "", web("maria")).Body.String(), `"moves":{}`) {
		t.Fatal("no moves is not {}")
	}

	// an old move is not credited for a change made after its item changed on the hub
	old := h.moved(g.ID, map[string]any{"item": "A1", "status": "done", "base_rev": 1}, web("maria"))
	if st := states()["A1"]; st != (moveState{Seq: old.Seq, Open: true}) {
		t.Fatalf("open move %+v", st)
	}
	h.put(g.ID, 1, withItems(`{"id":"A1","title":"First","stage":0,"status":"review"},{"id":"A2","title":"Second","stage":-1,"status":"todo"}`), ivan)
	if st := states()["A1"]; st.Open || st.TakenRev != nil {
		t.Fatalf("move after its item changed %+v", st)
	}
	h.put(g.ID, 2, movesSnapshot, ivan)
	h.put(g.ID, 3, withItems(`{"id":"A1","title":"First","stage":0,"status":"done"},{"id":"A2","title":"Second","stage":-1,"status":"todo"}`), ivan)
	if got := describeAll(h.history(g.ID, "A1", "?limit=1", web("maria"))); got != "4 doing/0>done/0 ivan #-" {
		t.Errorf("A1 done weeks later: %q", got)
	}

	// two requests before the owner's sync: the change goes to the one that asked for it
	asked := h.moved(g.ID, map[string]any{"item": "A2", "status": "done", "base_rev": 4}, web("maria"))
	other := h.moved(g.ID, map[string]any{"item": "A2", "status": "review", "base_rev": 4}, web("bob"))
	h.put(g.ID, 4, withItems(`{"id":"A1","title":"First","stage":0,"status":"done"},{"id":"A2","title":"Second","stage":-1,"status":"done"}`), ivan)
	if got := describeAll(h.history(g.ID, "A2", "?limit=1", web("maria"))); got != fmt.Sprintf("5 todo/-1>done/-1 maria #%d", asked.Seq) {
		t.Errorf("A2 with two moves: %q", got)
	}
	if st := states()["A2"]; st != (moveState{Seq: other.Seq}) {
		t.Errorf("bob's move after maria's was taken: %+v", st)
	}

	// a taken move stays taken when the owner puts the item back where it was
	back := h.moved(g.ID, map[string]any{"item": "A2", "status": "todo", "base_rev": 5}, web("bob"))
	h.put(g.ID, 5, withItems(`{"id":"A1","title":"First","stage":0,"status":"done"},{"id":"A2","title":"Second","stage":-1,"status":"todo"}`), ivan)
	h.put(g.ID, 6, withItems(`{"id":"A1","title":"First","stage":0,"status":"done"},{"id":"A2","title":"Second","stage":-1,"status":"done"}`), ivan)
	taken := int64(6)
	if st := states()["A2"]; st.Seq != back.Seq || st.Open || st.TakenRev == nil || *st.TakenRev != taken {
		t.Errorf("taken move after the item went back: %+v", st)
	}
	// hidden moves do not count
	if rec := h.call("POST", fmt.Sprintf("/api/v1/graphs/%s/entries/%d/hide", g.ID, back.Seq), "{}", web("bob")); rec.Code != http.StatusOK {
		t.Fatalf("hide: %d %s", rec.Code, rec.Body)
	}
	if st := states()["A2"]; st.Seq != other.Seq {
		t.Errorf("newest move after hiding: %+v", st)
	}
}

// An item id is any text: the history is found by the id escaped in the path.
func TestItemHistoryOddIDs(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	odd := `a/b ?#%"<x>`
	g := h.publish(ivan, withItems(`{"id":`+body(odd)+`,"title":"x","stage":-1,"status":"todo"}`))
	h.put(g.ID, 1, withItems(`{"id":`+body(odd)+`,"title":"x","stage":-1,"status":"doing"}`), ivan)
	if got := describeAll(h.history(g.ID, odd, "", bearer(ivan))); got != "2 todo/-1>doing/-1 ivan #-" {
		t.Fatalf("history of %q: %q", odd, got)
	}
}

// TestHistoryResponse holds the answer to the example of responses.json: the same fields
// with the same JSON types.
func TestHistoryResponse(t *testing.T) {
	var examples map[string]struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	}
	readFixture(t, "responses.json", &examples)
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, movesSnapshot)
	h.put(g.ID, 1, withItems(`{"id":"A1","title":"First","stage":0,"status":"doing"},{"id":"A2","title":"Second","stage":0,"status":"doing"}`), ivan)
	mv := h.moved(g.ID, map[string]any{"item": "A2", "status": "done", "base_rev": 2}, web("maria"))
	h.put(g.ID, 2, withItems(`{"id":"A1","title":"First","stage":0,"status":"doing"},{"id":"A2","title":"Second","stage":0,"status":"done"}`), ivan)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"GET /api/v1/graphs/{id}/items/{item}/history": h.call("GET", "/api/v1/graphs/"+g.ID+"/items/A2/history", "", web("maria")),
		"POST /api/v1/graphs/{id}/entries (move)":      h.move(g.ID, map[string]any{"item": "A1", "status": "done", "base_rev": 3}, web("maria")),
	} {
		ex := examples[name]
		if rec.Code != ex.Status {
			t.Errorf("%s: %d %s, want %d", name, rec.Code, rec.Body, ex.Status)
		}
		var want, got any
		_ = json.Unmarshal(ex.Body, &want)
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if a, b := shape(got), shape(want); a != b {
			t.Errorf("%s:\n got  %s\n want %s", name, a, b)
		}
	}
	if mv.Seq != 1 {
		t.Fatalf("move seq %d", mv.Seq)
	}
}

// An item linked to a subgraph gets its status and stage from it: a move of either is
// refused with 409 subgraph_status, and writes nothing. The other items still move.
func TestMoveOfLinkedItem(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	h.person("maria")
	b := h.publish(ivan, minimal)
	a := h.publish(ivan, withItems(`{"id":"A1","title":"First","stage":0,"status":"doing","sub":"`+b.ID+`"},`+
		`{"id":"A2","title":"Second","stage":-1,"status":"todo"}`))
	for _, req := range []map[string]any{
		{"item": "A1", "status": "done", "base_rev": 1},
		{"item": "A1", "stage": 1, "base_rev": 1},
		{"item": "A1", "status": "review", "stage": 2, "base_rev": 1},
	} {
		rec := h.move(a.ID, req, web("maria"))
		er := errOf(t, rec)
		if rec.Code != http.StatusConflict || er.Error.Code != "subgraph_status" || er.Error.Field == nil || *er.Error.Field != "item" {
			t.Fatalf("move %v of a linked item: %d %s", req, rec.Code, rec.Body)
		}
	}
	if n := len(h.entries(a.ID, "", web("maria")).Entries); n != 0 {
		t.Fatalf("refused moves wrote %d entries", n)
	}
	h.moved(a.ID, map[string]any{"item": "A2", "status": "doing", "base_rev": 1}, web("maria"))
	// once the owner unlinks it, it moves again
	h.put(a.ID, 1, movesSnapshot, ivan)
	h.moved(a.ID, map[string]any{"item": "A1", "status": "done", "base_rev": 2}, web("maria"))
}
