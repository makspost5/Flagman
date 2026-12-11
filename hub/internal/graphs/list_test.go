package graphs

import (
	"net/http"
	"testing"
	"time"
)

func TestListGraphs(t *testing.T) {
	h := newHub(t)
	bob, carol := h.person("bob"), h.person("carol")

	var empty struct {
		Graphs []listEntry `json:"graphs"`
	}
	rec := h.call("GET", "/api/v1/graphs", "", bearer(bob))
	mustJSON(t, rec, &empty)
	if rec.Code != http.StatusOK || empty.Graphs == nil || len(empty.Graphs) != 0 {
		t.Fatalf("no graphs: %d %s", rec.Code, rec.Body)
	}

	first := h.publish(bob, `{"version":1,"lang":"en","task":{"key":"T-1","title":"Bob's task"},"stages":["plan","done"],
		"items":[{"id":"A","title":"a","stage":1,"status":"done"},{"id":"B","title":"b","stage":-1,"status":"wait-me","wait":"which?"},
		{"id":"C","title":"c","stage":0,"status":"doing"}]}`)
	h.mu.Lock()
	h.clock = h.clock.Add(time.Minute)
	h.mu.Unlock()
	second := h.publish(carol, minimal)

	for _, who := range []opt{bearer(bob), web("bob")} {
		var got struct {
			Graphs []listEntry `json:"graphs"`
		}
		rec := h.call("GET", "/api/v1/graphs", "", who)
		mustJSON(t, rec, &got)
		if rec.Code != http.StatusOK || len(got.Graphs) != 2 {
			t.Fatalf("list: %d %s", rec.Code, rec.Body)
		}
		// the newest change first
		c, b := got.Graphs[0], got.Graphs[1]
		if c.ID != second.ID || b.ID != first.ID {
			t.Fatalf("order: %s, %s", c.ID, b.ID)
		}
		if !b.Mine || c.Mine || b.Owner.Login != "bob" || c.Owner.Login != "carol" {
			t.Fatalf("owners: %+v %+v", b, c)
		}
		if b.Title == nil || *b.Title != "Bob's task" || b.Key == nil || *b.Key != "T-1" ||
			b.Items != (itemCount{Total: 3, Done: 1, Waiting: 1}) || b.URL != base+"/g/"+first.ID || b.Rev != 1 {
			t.Fatalf("bob's graph: %+v", b)
		}
		if c.Title != nil || c.Key != nil || c.Items != (itemCount{}) {
			t.Fatalf("a graph without a task: %+v", c)
		}
	}

	// a new snapshot is what the list shows, and moves the graph to the top
	h.mu.Lock()
	h.clock = h.clock.Add(time.Minute)
	h.mu.Unlock()
	rec = h.call("PUT", "/api/v1/graphs/"+first.ID+"/snapshot", `{"base_rev":1,"snapshot":{"version":1,"lang":"en",
		"task":{"title":""},"stages":["plan","done"],"items":[{"id":"A","title":"a","stage":1,"status":"done"}]}}`, bearer(bob))
	if rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		Graphs []listEntry `json:"graphs"`
	}
	mustJSON(t, h.call("GET", "/api/v1/graphs", "", bearer(carol)), &got)
	if got.Graphs[0].ID != first.ID || got.Graphs[0].Mine || got.Graphs[0].Title != nil ||
		got.Graphs[0].Items != (itemCount{Total: 1, Done: 1}) || got.Graphs[0].Rev != 2 {
		t.Fatalf("after put: %+v", got.Graphs[0])
	}

	// signed in only
	if rec := h.call("GET", "/api/v1/graphs", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	if rec := h.call("GET", "/api/v1/graphs", "", bearer("tok-nobody")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", rec.Code)
	}
}

func TestSummarize(t *testing.T) {
	if s := summarize("not json"); s.title != nil || s.items != (itemCount{}) {
		t.Fatalf("not json: %+v", s)
	}
	s := summarize(`{"task":{"key":"","title":"T"},"items":[{"status":"review"},{"status":"done"},{"status":"wait-me"},{}]}`)
	if s.key != nil || s.title == nil || *s.title != "T" || s.items != (itemCount{Total: 4, Done: 1, Waiting: 1}) {
		t.Fatalf("summary: %+v", s)
	}
}
