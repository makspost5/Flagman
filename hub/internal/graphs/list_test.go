package graphs

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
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

func TestGraphPreviews(t *testing.T) {
	h := newHub(t)
	token := h.person("owner")
	graph := h.publish(token, `{"version":1,"lang":"en","stages":["plan","done"],"items":[
        {"id":"A","title":"private task","status":"doing","stage":0,"deps":[{"id":"B"}]},
        {"id":"B","title":"b","status":"review","stage":0,"deps":[{"id":"A"}]},
        {"id":"C","title":"c","status":"done","stage":1}],
        "conflicts":[{"a":"A","b":"B","why":"overlap"},{"a":"B","b":"C","why":"resolved"}]}`)
	path := "/api/v1/graphs/" + graph.ID + "/entries"
	if r := h.call("POST", path, `{"kind":"comment","body":"private note"}`, web("owner")); r.Code != 201 {
		t.Fatal(r.Body)
	}
	if r := h.call("POST", path+"/1/hide", `{}`, web("owner")); r.Code != 200 {
		t.Fatal(r.Body)
	}
	for _, query := range []string{"", "?preview=1"} {
		var got struct {
			Graphs []listEntry `json:"graphs"`
		}
		r := h.call("GET", "/api/v1/graphs"+query, "", web("owner"))
		mustJSON(t, r, &got)
		if len(got.Graphs) != 1 || strings.Contains(r.Body.String(), "private") {
			t.Fatalf("unexpected list: %s", r.Body)
		}
		p := got.Graphs[0].Preview
		if query == "" {
			if p != nil {
				t.Fatal("default list included a preview")
			}
			continue
		}
		if p == nil || p.Notes != 1 || p.Partial || strings.Join(p.Statuses, ",") != "doing,review,done" ||
			len(p.Edges) != 2 || p.Edges[0] != [2]int{1, 0} || len(p.Conflicts) != 1 || p.Conflicts[0] != [2]int{0, 1} {
			t.Fatalf("preview: %+v", p)
		}
	}
}

func TestBoundedPreview(t *testing.T) {
	items := make([]previewItem, previewItems+1)
	for i := range items {
		items[i].ID = strconv.Itoa(i)
	}
	if p := makePreview(items, nil, nil); !p.Partial || len(p.Statuses) != previewItems {
		t.Fatal(p)
	}
	var conflicts []previewConflict
	for i := 0; i < previewItems; i++ {
		for j := 0; j < i; j++ {
			conflicts = append(conflicts, previewConflict{items[i].ID, items[j].ID})
		}
	}
	if p := makePreview(items[:previewItems], conflicts, nil); !p.Partial || len(p.Conflicts) != previewLinks {
		t.Fatal(p)
	}
}

// The small drawing has no frames, so a wave that waits for another is told by arrows from the
// items the first one ends with to those the second one starts with.
func TestPreviewOfWaves(t *testing.T) {
	const items = `"items":[
		{"id":"a","group":"1","deps":[]},{"id":"b","group":"1","deps":[{"id":"a"}]},{"id":"c","group":"1"},
		{"id":"d","group":"2"},{"id":"e","group":"2"},{"id":"f","group":"2","deps":[{"id":"d"},{"id":"e"}]},
		{"id":"g","group":"3","deps":[{"id":"h"}]},{"id":"h","group":"3","deps":[{"id":"g"}]},{"id":"i","group":null}]`
	for _, c := range []struct{ name, groups, want string }{
		{"no frames", `{"id":"1"},{"id":"2"}`, "[[0 1] [3 5] [4 5] [7 6] [6 7]]"},
		{"two waves", `{"id":"1","frame":1},{"id":"2","frame":1,"after":["1"]}`, "[[0 1] [3 5] [4 5] [7 6] [6 7] [2 3] [1 3] [1 4]]"},
		{"a cycle inside, an empty frame, itself", `{"id":"2","frame":1},{"id":"0","frame":1},{"id":"3","frame":1,"after":["2","0","3"]}`,
			"[[0 1] [3 5] [4 5] [7 6] [6 7] [5 6] [5 7]]"},
	} {
		s := summarize([]byte(`{"task":{"title":"T"},"groups":[` + c.groups + `],` + items + `}`))
		if got := fmt.Sprint(s.preview.Edges); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
