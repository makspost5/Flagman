package graphs

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestCatalogPages(t *testing.T) {
	h := newHub(t)
	ivan, olga := h.person("ivan"), h.person("olga")
	const path = "/api/v1/graphs?preview=1"
	for i := 0; i < 26; i++ {
		h.mu.Lock()
		h.clock = h.clock.Add(time.Minute)
		h.mu.Unlock()
		h.publish(ivan, fmt.Sprintf(`{"version":1,"lang":"en","task":{"key":"G-%02d","title":"Граф"},"stages":["one","two"]}`, i))
	}
	g := h.publish(olga, `{"version":1,"lang":"en","task":{"title":"Проект"},"stages":["one","two"],"items":[{"id":"one","title":"Task","stage":0,"status":"wait-me","wait":"?"}]}`)
	// Simulate an existing installation. After the first backfill, list requests
	// and subsequent startups must work without reading either large table.
	notes := "/api/v1/graphs/" + g.ID + "/entries"
	if r := h.call("POST", notes, `{"kind":"comment","body":"first"}`, web("olga")); r.Code != 201 {
		t.Fatal(r.Body)
	}
	if _, err := h.st.DB.Exec("DELETE FROM graph_catalog"); err != nil {
		t.Fatal(err)
	}
	if err := PrepareCatalog(context.Background(), h.st.DB); err != nil {
		t.Fatal(err)
	}
	first := h.call("GET", path, "", web("olga"))
	var page graphList
	mustJSON(t, first, &page)
	if len(page.Graphs) != 24 || !page.More || page.Counts == nil || *page.Counts != (filterCounts{All: 27, Mine: 1, Waiting: 1}) {
		t.Fatalf("first page: %+v", page.Counts)
	}
	tag := first.Header().Get("ETag")
	if tag == "" {
		t.Fatal("missing validator")
	}
	if r := h.call("GET", path, "", web("olga"), header("If-None-Match", tag)); r.Code != 304 || r.Body.Len() != 0 {
		t.Errorf("revalidation: %d", r.Code)
	}
	if r := h.call("GET", path, "", header("If-None-Match", tag)); r.Code != 401 {
		t.Errorf("anonymous validation: %d", r.Code)
	}
	if r := h.call("POST", notes, `{"kind":"comment","body":"second"}`, web("olga")); r.Code != 201 {
		t.Fatal(r.Body)
	}
	if r := h.call("GET", path, "", web("olga"), header("If-None-Match", tag)); r.Code != 200 || r.Header().Get("ETag") == tag {
		t.Fatal("stale notes")
	}
	for _, q := range []string{"limit=0", "limit=61", "offset=-1", "scope=other"} {
		if r := h.call("GET", path+"&"+q, "", web("olga")); r.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, r.Code)
		}
	}
	for _, table := range []string{"snapshots", "entries"} {
		if _, err := h.st.DB.Exec("ALTER TABLE " + table + " RENAME TO unused_" + table); err != nil {
			t.Fatal(err)
		}
	}
	if err := PrepareCatalog(context.Background(), h.st.DB); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]int{"offset=24": 3, "scope=mine": 1, "scope=waiting": 1, "q=G-00": 1, "q=ОЛЬГА": 0, "q=ПРОЕКТ": 1, "q=IVAN&limit=2": 2} {
		var p graphList
		r := h.call("GET", path+"&"+query, "", web("olga"))
		mustJSON(t, r, &p)
		if r.Code != 200 || len(p.Graphs) != want {
			t.Fatalf("%s: status %d, got %d graphs", query, r.Code, len(p.Graphs))
		}
		if query == "scope=mine" && (p.Graphs[0].ID != g.ID || p.Graphs[0].Preview.Notes != 2) {
			t.Fatal("wrong notes or owner")
		}
	}
}

func TestCatalogChangeAndDeletion(t *testing.T) {
	h := newHub(t)
	tok := h.person("ivan")
	g := h.publish(tok, minimal)
	path := "/api/v1/graphs/" + g.ID
	if r := h.call("POST", path+"/entries", `{"kind":"comment","body":"first"}`, web("ivan")); r.Code != 201 {
		t.Fatal(r.Body)
	}
	const list = "/api/v1/graphs?preview=1"
	tag := h.call("GET", list, "", web("ivan")).Header().Get("ETag")
	change := `{"base_rev":1,"snapshot":{"version":1,"lang":"en","task":{"title":"Changed"},"stages":["one","two"],"items":[{"id":"one","title":"Task","stage":1,"status":"done"}]}}`
	if r := h.call("PUT", path+"/snapshot", change, bearer(tok)); r.Code != 200 {
		t.Fatal(r.Body)
	}
	r := h.call("GET", list, "", web("ivan"), header("If-None-Match", tag))
	var page graphList
	mustJSON(t, r, &page)
	if r.Code != 200 || len(page.Graphs) != 1 || page.Graphs[0].Preview.Notes != 1 || page.Graphs[0].Items.Done != 1 || page.Graphs[0].Preview.Statuses[0] != "done" {
		t.Fatal("outdated summary or lost notes")
	}
	if r = h.call("DELETE", path, "", bearer(tok)); r.Code != 204 {
		t.Fatal(r.Body)
	}
	var count int
	if err := h.st.DB.QueryRow("SELECT COUNT(*) FROM graph_catalog").Scan(&count); err != nil || count != 0 {
		t.Fatalf("catalog after deletion: %d %v", count, err)
	}
}
