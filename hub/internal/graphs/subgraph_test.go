package graphs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func snapWithSub(sub string) string {
	item := `{"id":"A3","title":"t","stage":0,"status":"todo"`
	if sub != "" {
		item += `,"sub":"` + sub + `"`
	}
	return `{"version":1,"lang":"en","stages":["plan","done"],"items":[` + item + `}]}`
}

func TestSubLinks(t *testing.T) {
	var snap any
	if err := json.Unmarshal([]byte(snapWithSub("bbb")), &snap); err != nil {
		t.Fatal(err)
	}
	if got := subLinks(snap); !reflect.DeepEqual(got, map[string]string{"A3": "bbb"}) {
		t.Fatalf("subLinks = %v", got)
	}
	if got := subLinks(nil); len(got) != 0 {
		t.Fatalf("subLinks(nil) = %v", got)
	}
}

func TestSubgraphLinksFollowSnapshots(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	ctx := context.Background()
	db := h.st.DB
	b := h.publish(ivan, minimal)
	a := h.publish(ivan, snapWithSub(b.ID))

	links, err := linksOf(ctx, db, a.ID)
	if err != nil || !reflect.DeepEqual(links, map[string]string{"A3": b.ID}) {
		t.Fatalf("links of A: %v %v", links, err)
	}
	parents, err := parentsOf(ctx, db, b.ID)
	if err != nil || !reflect.DeepEqual(parents, []parentLink{{Graph: a.ID, Item: "A3"}}) {
		t.Fatalf("parents of B: %v %v", parents, err)
	}

	// A PUT without sub drops the link.
	put := func(snap string, base int64) {
		t.Helper()
		rec := h.call("PUT", "/api/v1/graphs/"+a.ID+"/snapshot", body(map[string]any{"base_rev": base, "snapshot": json.RawMessage(snap)}), bearer(ivan))
		if rec.Code != 200 {
			t.Fatalf("put: %d %s", rec.Code, rec.Body)
		}
	}
	put(snapWithSub(""), 1)
	if links, _ := linksOf(ctx, db, a.ID); len(links) != 0 {
		t.Fatalf("links after PUT without sub: %v", links)
	}

	// A link to a graph that does not exist is kept.
	put(snapWithSub("zzz"), 2)
	if links, _ := linksOf(ctx, db, a.ID); !reflect.DeepEqual(links, map[string]string{"A3": "zzz"}) {
		t.Fatalf("dangling link: %v", links)
	}
	put(snapWithSub(b.ID), 3)

	// Deleting B leaves A's link; deleting A removes its rows.
	if rec := h.call("DELETE", "/api/v1/graphs/"+b.ID, "", bearer(ivan)); rec.Code != 204 {
		t.Fatalf("delete B: %d", rec.Code)
	}
	if links, _ := linksOf(ctx, db, a.ID); !reflect.DeepEqual(links, map[string]string{"A3": b.ID}) {
		t.Fatalf("links after deleting B: %v", links)
	}
	if rec := h.call("DELETE", "/api/v1/graphs/"+a.ID, "", bearer(ivan)); rec.Code != 204 {
		t.Fatalf("delete A: %d", rec.Code)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM subgraph_links WHERE parent_id = ?", a.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows left for A: %d %v", n, err)
	}
}

// subSnap is a snapshot with a task title and the given items (JSON objects).
func subSnap(title string, items ...string) string {
	return `{"version":1,"lang":"en","task":{"key":"K-` + title + `","title":"` + title + `"},"stages":["plan","done"],"items":[` +
		strings.Join(items, ",") + `]}`
}

func subItemJSON(id, status string, stage int, sub string) string {
	s := fmt.Sprintf(`{"id":%q,"title":"title of %s","stage":%d,"status":%q`, id, id, stage, status)
	if status == "wait-me" {
		s += `,"wait":"which?"`
	}
	if sub != "" {
		s += `,"sub":"` + sub + `"`
	}
	return s + "}"
}

// putSnap replaces the snapshot of graph id, whose revision is rev.
func (h *hub) putSnap(tok, id string, rev int64, snap string) {
	h.t.Helper()
	rec := h.call("PUT", "/api/v1/graphs/"+id+"/snapshot", `{"base_rev":`+strconv.FormatInt(rev, 10)+`,"snapshot":`+snap+`}`, bearer(tok))
	if rec.Code != http.StatusOK {
		h.t.Fatalf("put %s: %d %s", id, rec.Code, rec.Body)
	}
}

func (h *hub) tick() {
	h.mu.Lock()
	h.clock = h.clock.Add(time.Minute)
	h.mu.Unlock()
}

type subgraphsAnswer struct {
	Subgraphs []struct {
		Item      string     `json:"item"`
		Graph     string     `json:"graph"`
		Available bool       `json:"available"`
		Cycle     bool       `json:"cycle"`
		Title     *string    `json:"title"`
		Key       *string    `json:"key"`
		Owner     userObject `json:"owner"`
		URL       string     `json:"url"`
		Rev       int64      `json:"rev"`
		UpdatedAt string     `json:"updated_at"`
		Items     itemCount  `json:"items"`
		Status    string     `json:"status"`
	} `json:"subgraphs"`
}

func (h *hub) subgraphs(id string, o opt) subgraphsAnswer {
	h.t.Helper()
	rec := h.call("GET", "/api/v1/graphs/"+id+"/subgraphs", "", o)
	if rec.Code != http.StatusOK {
		h.t.Fatalf("subgraphs of %s: %d %s", id, rec.Code, rec.Body)
	}
	var a subgraphsAnswer
	mustJSON(h.t, rec, &a)
	return a
}

func TestSubgraphsSummary(t *testing.T) {
	h := newHub(t)
	ivan, maria := h.person("ivan"), h.person("maria")
	b := h.publish(maria, subSnap("Bee", subItemJSON("B1", "done", 1, ""), subItemJSON("B2", "wait-me", 0, ""),
		subItemJSON("B3", "todo", -1, "")))
	a := h.publish(ivan, subSnap("Ay", subItemJSON("A1", "doing", 0, ""), subItemJSON("A3", "todo", -1, b.ID)))

	for _, who := range []opt{bearer(ivan), web("maria")} {
		got := h.subgraphs(a.ID, who).Subgraphs
		if len(got) != 1 {
			t.Fatalf("subgraphs: %+v", got)
		}
		s := got[0]
		if s.Item != "A3" || s.Graph != b.ID || !s.Available || s.Cycle || s.Status != "doing" ||
			s.Items != (itemCount{Total: 3, Done: 1, Waiting: 1}) || s.Owner.Login != "maria" ||
			s.URL != base+"/g/"+b.ID || s.Rev != 1 || s.UpdatedAt != b.UpdatedAt ||
			s.Title == nil || *s.Title != "Bee" || s.Key == nil || *s.Key != "K-Bee" {
			t.Fatalf("summary: %+v", s)
		}
	}
	// A graph without subgraphs has an empty list.
	if got := h.subgraphs(b.ID, bearer(ivan)); got.Subgraphs == nil || len(got.Subgraphs) != 0 {
		t.Fatalf("no subgraphs: %+v", got)
	}

	for _, path := range []string{"/subgraphs", "/parents"} {
		if rec := h.call("GET", "/api/v1/graphs/"+a.ID+path, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s anonymous: %d", path, rec.Code)
		}
		if rec := h.call("GET", "/api/v1/graphs/nosuchgraph1"+path, "", bearer(ivan)); rec.Code != http.StatusNotFound ||
			errOf(t, rec).Error.Code != "not_found" {
			t.Fatalf("%s no graph: %d %s", path, rec.Code, rec.Body)
		}
	}
}

func TestSubgraphsNested(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	c := h.publish(ivan, subSnap("Cee", subItemJSON("C1", "done", 1, ""), subItemJSON("C2", "done", 1, "")))
	// B's owner has not synced: its item still says todo, while C is all done.
	b := h.publish(ivan, subSnap("Bee", subItemJSON("B1", "todo", -1, c.ID), subItemJSON("B2", "done", 1, "")))
	a := h.publish(ivan, subSnap("Ay", subItemJSON("A3", "todo", -1, b.ID)))

	s := h.subgraphs(a.ID, bearer(ivan)).Subgraphs[0]
	if s.Status != "done" || s.Cycle || s.Items != (itemCount{Total: 2, Done: 2}) {
		t.Fatalf("nested: %+v", s)
	}
}

func TestSubgraphsCycle(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	a := h.publish(ivan, subSnap("Ay", subItemJSON("A3", "todo", -1, "")))
	b := h.publish(ivan, subSnap("Bee", subItemJSON("B1", "review", 1, a.ID)))
	h.putSnap(ivan, a.ID, 1, subSnap("Ay", subItemJSON("A3", "todo", -1, b.ID)))

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- h.call("GET", "/api/v1/graphs/"+a.ID+"/subgraphs", "", bearer(ivan)) }()
	select {
	case rec := <-done:
		var got subgraphsAnswer
		mustJSON(t, rec, &got)
		if rec.Code != http.StatusOK || len(got.Subgraphs) != 1 {
			t.Fatalf("cycle: %d %s", rec.Code, rec.Body)
		}
		// B1 closes the cycle: it is taken as recorded (review), not as A computed.
		if s := got.Subgraphs[0]; !s.Available || !s.Cycle || s.Status != "review" || s.Graph != b.ID {
			t.Fatalf("cycle: %+v", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer for a cycle")
	}
	// From B's side the same cycle.
	if s := h.subgraphs(b.ID, bearer(ivan)).Subgraphs[0]; !s.Cycle || s.Graph != a.ID || s.Status != "todo" {
		t.Fatalf("cycle from B: %+v", s)
	}

	// A graph that links to itself.
	self := h.publish(ivan, subSnap("Self", subItemJSON("S1", "done", 1, "")))
	h.putSnap(ivan, self.ID, 1, subSnap("Self", subItemJSON("S1", "done", 1, self.ID)))
	if s := h.subgraphs(self.ID, bearer(ivan)).Subgraphs[0]; !s.Available || !s.Cycle || s.Status != "done" {
		t.Fatalf("self: %+v", s)
	}
}

func TestSubgraphsDeep(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	// A chain of 10 graphs: the last one done, every other one's item recorded todo.
	id := h.publish(ivan, subSnap("G9", subItemJSON("X", "done", 1, ""))).ID
	for i := 8; i >= 0; i-- {
		id = h.publish(ivan, subSnap(fmt.Sprintf("G%d", i), subItemJSON("X", "todo", -1, id))).ID
	}
	s := h.subgraphs(id, bearer(ivan)).Subgraphs[0]
	if !s.Cycle || s.Status != "todo" {
		t.Fatalf("deeper than 8: %+v", s)
	}
}

func TestSubgraphsUnavailable(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	b := h.publish(ivan, minimal)
	a := h.publish(ivan, subSnap("Ay", subItemJSON("A3", "todo", -1, b.ID), subItemJSON("A4", "todo", -1, "zzz")))
	if rec := h.call("DELETE", "/api/v1/graphs/"+b.ID, "", bearer(ivan)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	rec := h.call("GET", "/api/v1/graphs/"+a.ID+"/subgraphs", "", bearer(ivan))
	var raw struct {
		Subgraphs []map[string]any `json:"subgraphs"`
	}
	mustJSON(t, rec, &raw)
	want := []map[string]any{
		{"item": "A3", "graph": b.ID, "available": false, "cycle": false},
		{"item": "A4", "graph": "zzz", "available": false, "cycle": false},
	}
	if !reflect.DeepEqual(raw.Subgraphs, want) {
		t.Fatalf("unavailable: %v", raw.Subgraphs)
	}
}

// TestSubgraphsOfArchivedGraph: an archived subgraph, whose snapshots the hub keeps
// compressed, still gives its parents its progress, and an archived parent is still a parent.
func TestSubgraphsOfArchivedGraph(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	long := strings.Replace(subItemJSON("B1", "done", 1, ""), `"status"`, `"summary":"`+strings.Repeat("long text ", 200)+`","status"`, 1)
	b := h.publish(ivan, subSnap("B", long, subItemJSON("B2", "todo", -1, "")))
	a := h.publish(ivan, subSnap("A", subItemJSON("A1", "todo", -1, b.ID)))
	before := h.subgraphs(a.ID, bearer(ivan))
	for _, id := range []string{a.ID, b.ID} {
		if rec := h.call("PUT", "/api/v1/graphs/"+id+"/archive", `{"archived":true}`, web("ivan")); rec.Code != 204 {
			t.Fatalf("archive: %d %s", rec.Code, rec.Body)
		}
	}
	var packed int
	if err := h.st.DB.QueryRow("SELECT count(*) FROM snapshots WHERE graph_id = ? AND packed IS NOT NULL", b.ID).Scan(&packed); err != nil || packed != 1 {
		t.Fatalf("packed snapshots of B: %d %v", packed, err)
	}
	after := h.subgraphs(a.ID, bearer(ivan))
	if len(after.Subgraphs) != 1 || !after.Subgraphs[0].Available || after.Subgraphs[0].Status != "doing" || !reflect.DeepEqual(before, after) {
		t.Fatalf("subgraphs after archiving: %+v, before: %+v", after, before)
	}
	if rec := h.call("GET", "/api/v1/graphs/"+b.ID+"/parents", "", bearer(ivan)); rec.Code != 200 || !strings.Contains(rec.Body.String(), a.ID) {
		t.Fatalf("parents after archiving: %d %s", rec.Code, rec.Body)
	}
}

func TestParents(t *testing.T) {
	h := newHub(t)
	ivan, maria := h.person("ivan"), h.person("maria")
	b := h.publish(maria, minimal)
	var none struct {
		Parents []map[string]any `json:"parents"`
	}
	mustJSON(t, h.call("GET", "/api/v1/graphs/"+b.ID+"/parents", "", bearer(ivan)), &none)
	if none.Parents == nil || len(none.Parents) != 0 {
		t.Fatalf("no parents: %v", none.Parents)
	}

	p1 := h.publish(ivan, subSnap("First", subItemJSON("A3", "todo", -1, b.ID)))
	h.tick()
	p2 := h.publish(maria, subSnap("Second", subItemJSON("Q1", "todo", -1, b.ID)))
	h.tick()
	gone := h.publish(ivan, subSnap("Gone", subItemJSON("Z1", "todo", -1, b.ID)))
	if rec := h.call("DELETE", "/api/v1/graphs/"+gone.ID, "", bearer(ivan)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}

	parents := func() []map[string]any {
		t.Helper()
		var got struct {
			Parents []map[string]any `json:"parents"`
		}
		rec := h.call("GET", "/api/v1/graphs/"+b.ID+"/parents", "", web("maria"))
		if rec.Code != http.StatusOK {
			t.Fatalf("parents: %d %s", rec.Code, rec.Body)
		}
		mustJSON(t, rec, &got)
		return got.Parents
	}
	first := map[string]any{"graph": p1.ID, "item": "A3", "title": "First", "item_title": "title of A3", "url": base + "/g/" + p1.ID}
	second := map[string]any{"graph": p2.ID, "item": "Q1", "title": "Second", "item_title": "title of Q1", "url": base + "/g/" + p2.ID}
	if got := parents(); !reflect.DeepEqual(got, []map[string]any{second, first}) {
		t.Fatalf("parents, newest first: %v", got)
	}
	h.tick()
	h.putSnap(ivan, p1.ID, 1, subSnap("First", subItemJSON("A3", "doing", 0, b.ID)))
	if got := parents(); !reflect.DeepEqual(got, []map[string]any{first, second}) {
		t.Fatalf("parents after a change of the first: %v", got)
	}
}

func TestParentStreamWakesOnSubgraph(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	b := h.publish(ivan, subSnap("Bee", subItemJSON("B1", "todo", -1, "")))
	a := h.publish(ivan, subSnap("Ay", subItemJSON("A3", "todo", -1, b.ID)))
	g := h.publish(ivan, subSnap("Grand", subItemJSON("G1", "todo", -1, a.ID)))
	srv := h.serve(nil)

	streams := map[string]*stream{}
	for _, m := range []metadata{a, b, g} {
		streams[m.ID] = open(t, srv, m.ID, "", http.StatusOK, web("maria"))
		streams[m.ID].start(m.ID, 1)
	}
	h.putSnap(ivan, b.ID, 1, subSnap("Bee", subItemJSON("B1", "done", 1, "")))
	for _, id := range []string{a.ID, g.ID} {
		if e := streams[id].expect("subgraph"); e.data != "{}" {
			t.Fatalf("subgraph event data %q", e.data)
		}
		streams[id].quiet(200 * time.Millisecond) // its own snapshot did not change
	}
	streams[b.ID].expect("snapshot")
	streams[b.ID].quiet(200 * time.Millisecond)

	// The parent's own change is a snapshot event, not a subgraph event, and wakes the grandparent.
	h.putSnap(ivan, a.ID, 1, subSnap("Ay", subItemJSON("A3", "doing", 0, b.ID)))
	streams[a.ID].expect("snapshot")
	streams[g.ID].expect("subgraph")
	streams[b.ID].quiet(200 * time.Millisecond)
}

func TestParentStreamWakesOnSubgraphDelete(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	b := h.publish(ivan, subSnap("Bee", subItemJSON("B1", "done", 1, "")))
	a := h.publish(ivan, subSnap("Ay", subItemJSON("A3", "todo", -1, b.ID)))
	g := h.publish(ivan, subSnap("Grand", subItemJSON("G1", "todo", -1, a.ID)))
	other := h.publish(ivan, subSnap("Other", subItemJSON("O1", "todo", -1, "")))
	srv := h.serve(nil)

	streams := map[string]*stream{}
	for _, m := range []metadata{a, g, other} {
		streams[m.ID] = open(t, srv, m.ID, "", http.StatusOK, web("maria"))
		streams[m.ID].start(m.ID, 1)
	}
	// B is deleted: its parent and the graph above it read their summaries again (B is now
	// unavailable there), though neither snapshot changed; a graph not above B hears nothing.
	if rec := h.call("DELETE", "/api/v1/graphs/"+b.ID, "", bearer(ivan)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	for _, id := range []string{a.ID, g.ID} {
		if e := streams[id].expect("subgraph"); e.data != "{}" {
			t.Fatalf("subgraph event data %q", e.data)
		}
		streams[id].quiet(200 * time.Millisecond)
	}
	streams[other.ID].quiet(200 * time.Millisecond)
	if got := h.subgraphs(a.ID, bearer(ivan)); len(got.Subgraphs) != 1 || got.Subgraphs[0].Available {
		t.Fatalf("after the delete, A's subgraphs = %+v, want B unavailable", got.Subgraphs)
	}
}

func TestSnapItems(t *testing.T) {
	for _, c := range []struct {
		body string
		want []snapItem
	}{
		{`not json`, nil},
		{`{"items":[]}`, []snapItem{}},
		{`{"items":[{"id":"A","title":"a","stage":1,"status":"done","sub":"bbb"},{"id":"B","status":"todo"}]}`, []snapItem{
			{ID: "A", Title: "a", Sub: "bbb", subItem: subItem{Status: "done", Stage: 1}},
			{ID: "B", subItem: subItem{Status: "todo", Stage: -1}}, // a missing stage is -1
		}},
	} {
		if got := snapItems(c.body); !reflect.DeepEqual(got, c.want) {
			t.Errorf("snapItems(%s) = %+v, want %+v", c.body, got, c.want)
		}
	}
}

// subgraphsWithin is h.subgraphs under a time guard: a walk that does not end fails the test
// instead of hanging it.
func (h *hub) subgraphsWithin(id string, o opt, wait time.Duration) subgraphsAnswer {
	h.t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- h.call("GET", "/api/v1/graphs/"+id+"/subgraphs", "", o) }()
	select {
	case rec := <-done:
		var got subgraphsAnswer
		mustJSON(h.t, rec, &got)
		if rec.Code != http.StatusOK {
			h.t.Fatalf("subgraphs: %d %s", rec.Code, rec.Body)
		}
		return got
	case <-time.After(wait):
		h.t.Fatalf("no answer within %s", wait)
	}
	return subgraphsAnswer{}
}

// wideItems is n items that all link to sub.
func wideItems(n int, status string, stage int, sub string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = subItemJSON(fmt.Sprintf("X%d", i), status, stage, sub)
	}
	return out
}

func TestSubgraphsDiamond(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	d := h.publish(ivan, subSnap("Dee", subItemJSON("D1", "done", 1, "")))
	b := h.publish(ivan, subSnap("Bee", subItemJSON("B1", "todo", -1, d.ID)))
	c := h.publish(ivan, subSnap("Cee", subItemJSON("C1", "todo", -1, d.ID)))
	a := h.publish(ivan, subSnap("Ay", subItemJSON("A1", "todo", -1, b.ID), subItemJSON("A2", "todo", -1, c.ID),
		subItemJSON("A3", "todo", -1, b.ID)))
	got := h.subgraphs(a.ID, bearer(ivan)).Subgraphs
	if len(got) != 3 {
		t.Fatalf("diamond: %+v", got)
	}
	for _, s := range got {
		if s.Cycle || !s.Available || s.Status != "done" {
			t.Fatalf("diamond %s: %+v", s.Item, s)
		}
	}
}

func TestSubgraphsWideChain(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	// 8 levels below the top, 20 items of each level linking to the next: 20^8 paths.
	id := h.publish(ivan, subSnap("L8", wideItems(20, "done", 1, "")...)).ID
	for i := 7; i >= 1; i-- {
		id = h.publish(ivan, subSnap(fmt.Sprintf("L%d", i), wideItems(20, "todo", -1, id)...)).ID
	}
	top := h.publish(ivan, subSnap("Top", wideItems(20, "todo", -1, id)...))
	got := h.subgraphsWithin(top.ID, bearer(ivan), 5*time.Second).Subgraphs
	if len(got) != 20 {
		t.Fatalf("wide chain: %d entries", len(got))
	}
	for _, s := range got {
		if s.Cycle || s.Status != "done" {
			t.Fatalf("wide chain %s: %+v", s.Item, s)
		}
	}
}

func TestSubgraphsWideCycleHitsTheBudget(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	// The same, but the last level links back to the first: nothing can be kept in the memo,
	// and the walk stops at maxSubLoads graphs.
	first := h.publish(ivan, subSnap("L1", subItemJSON("X0", "todo", -1, "")))
	id := h.publish(ivan, subSnap("L8", wideItems(20, "todo", -1, first.ID)...)).ID
	for i := 7; i >= 2; i-- {
		id = h.publish(ivan, subSnap(fmt.Sprintf("L%d", i), wideItems(20, "todo", -1, id)...)).ID
	}
	h.putSnap(ivan, first.ID, 1, subSnap("L1", wideItems(20, "todo", -1, id)...))
	top := h.publish(ivan, subSnap("Top", wideItems(20, "todo", -1, first.ID)...))
	got := h.subgraphsWithin(top.ID, bearer(ivan), 10*time.Second).Subgraphs
	if len(got) != 20 {
		t.Fatalf("wide cycle: %d entries", len(got))
	}
	for _, s := range got {
		if !s.Cycle || !s.Available || s.Status != "todo" {
			t.Fatalf("wide cycle %s: %+v", s.Item, s)
		}
	}
}

func TestSubgraphsMemoReadsEachGraphOnce(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	// 7 levels of 3 graphs and a leaf 8 levels down; each graph links to all 3 of the next
	// level: 3^7 paths, 22 graphs.
	next := []string{}
	leaf := h.publish(ivan, subSnap("Leaf", subItemJSON("X0", "done", 1, ""))).ID
	for j := 0; j < 3; j++ {
		next = append(next, leaf)
	}
	for level := 7; level >= 1; level-- {
		cur := []string{}
		for j := 0; j < 3; j++ {
			items := []string{}
			for k, sub := range next {
				items = append(items, subItemJSON(fmt.Sprintf("X%d", k), "todo", -1, sub))
			}
			cur = append(cur, h.publish(ivan, subSnap(fmt.Sprintf("L%d-%d", level, j), items...)).ID)
		}
		next = cur
	}
	w := newSubWalk("top")
	part, err := h.svc.childSummary(context.Background(), h.st.DB, w, next[0], 1)
	if err != nil || part.cycle || part.sum.Status != "done" {
		t.Fatalf("summary: %+v %v", part, err)
	}
	// next[0], the 3 graphs of each of levels 2..7, and the leaf: once each.
	if w.loaded != 1+3*6+1 {
		t.Fatalf("loaded %d graphs", w.loaded)
	}
}

func TestSubgraphsBudget(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	// Three graphs per level linking to all of the next, and the last level back to the first:
	// cycles everywhere, so nothing is kept in the memo, and 3^8 paths.
	links := func(next []string) []string {
		out := []string{}
		for k, sub := range next {
			out = append(out, subItemJSON(fmt.Sprintf("X%d", k), "todo", -1, sub))
		}
		return out
	}
	firsts := []string{h.publish(ivan, minimal).ID, h.publish(ivan, minimal).ID, h.publish(ivan, minimal).ID}
	a0 := firsts[0]
	next := firsts
	for level := 8; level >= 2; level-- {
		cur := []string{}
		for j := 0; j < 3; j++ {
			cur = append(cur, h.publish(ivan, subSnap(fmt.Sprintf("L%d-%d", level, j), links(next)...)).ID)
		}
		next = cur
	}
	for i, id := range firsts {
		h.putSnap(ivan, id, 1, subSnap(fmt.Sprintf("L1-%d", i), links(next)...))
	}
	w := newSubWalk("top")
	part, err := h.svc.childSummary(context.Background(), h.st.DB, w, a0, 1)
	if err != nil || !part.cycle {
		t.Fatalf("summary: %+v %v", part, err)
	}
	if w.loaded > 500 { // maxSubLoads, as the protocol gives it
		t.Fatalf("loaded %d graphs, over %d", w.loaded, maxSubLoads)
	}
}

func TestSubgraphsOneChildLinkedByManyItemsLoadsOnce(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	child := h.publish(ivan, subSnap("Child", subItemJSON("C1", "done", 1, "")))
	top := h.publish(ivan, subSnap("Top", wideItems(1000, "todo", -1, child.ID)...))
	got := h.subgraphsWithin(top.ID, bearer(ivan), 5*time.Second).Subgraphs
	if len(got) != 1000 {
		t.Fatalf("%d entries", len(got))
	}
	for _, s := range got {
		if !s.Available || s.Cycle || s.Status != "done" || *s.Title != "Child" {
			t.Fatalf("%s: %+v", s.Item, s)
		}
	}
	w := newSubWalk(top.ID)
	if _, err := h.svc.childSummary(context.Background(), h.st.DB, w, child.ID, 1); err != nil || w.loaded != 1 {
		t.Fatalf("loaded %d, %v", w.loaded, err)
	}
}

func TestSubgraphsFirstLevelHitsTheBudget(t *testing.T) {
	old := maxSubLoads
	maxSubLoads = 3
	defer func() { maxSubLoads = old }()
	h := newHub(t)
	ivan := h.person("ivan")
	items := []string{}
	for i := 0; i < 10; i++ {
		c := h.publish(ivan, subSnap(fmt.Sprintf("C%d", i), subItemJSON("C", "done", 1, "")))
		items = append(items, subItemJSON(fmt.Sprintf("X%d", i), "todo", -1, c.ID))
	}
	top := h.publish(ivan, subSnap("Top", items...))
	got := h.subgraphs(top.ID, bearer(ivan)).Subgraphs
	if len(got) != 10 {
		t.Fatalf("%d entries", len(got))
	}
	for i, s := range got {
		if s.Available != (i < 3) {
			t.Fatalf("entry %d: %+v", i, s)
		}
	}
}

func TestWakeParentsIsCapped(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	// A chain of 10 graphs above the first: only the nearest maxSubDepth are woken.
	chain := []metadata{h.publish(ivan, subSnap("G0", subItemJSON("X", "todo", -1, "")))}
	for i := 1; i <= 10; i++ {
		chain = append(chain, h.publish(ivan, subSnap(fmt.Sprintf("G%d", i), subItemJSON("X", "todo", -1, chain[i-1].ID))))
	}
	srv := h.serve(nil)
	streams := map[string]*stream{}
	for _, m := range chain[1:] {
		streams[m.ID] = open(t, srv, m.ID, "", http.StatusOK, web("maria"))
		streams[m.ID].start(m.ID, 1)
	}
	h.putSnap(ivan, chain[0].ID, 1, subSnap("G0", subItemJSON("X", "done", 1, "")))
	for i := 1; i <= maxSubDepth; i++ {
		streams[chain[i].ID].expect("subgraph")
	}
	for i := maxSubDepth + 1; i <= 10; i++ {
		streams[chain[i].ID].quiet(200 * time.Millisecond)
	}
}
