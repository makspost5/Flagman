package graphs

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/auth"
)

func TestArchiveCatalog(t *testing.T) {
	h := newHub(t)
	ivan, olga, alice := h.person("ivan"), h.person("olga"), h.person("alice")
	h.publish(olga, minimal)
	const waiting = `{"version":1,"lang":"en","task":{"title":"First"},"stages":["one","two"],"items":[{"id":"one","title":"Task","stage":0,"status":"wait-me","wait":"?"}]}`
	g := h.publish(ivan, waiting)
	path := "/api/v1/graphs/" + g.ID
	const list = "/api/v1/graphs?preview=1"
	const archive = `{"archived":true}`
	change := func(want int, data string, opts ...opt) {
		t.Helper()
		r := h.call("PUT", path+"/archive", data, opts...)
		if r.Code != want || (want == 204 && r.Body.Len() != 0) {
			t.Fatalf("archive: got %d, want %d: %s", r.Code, want, r.Body)
		}
	}
	change(401, archive)
	change(403, archive, bearer(olga))
	change(403, archive, bearer(alice))
	change(400, `{}`, web("ivan"))
	change(400, `{"archived":null}`, web("ivan"))
	change(400, `{"archived":"false"}`, web("ivan"))
	tag := h.call("GET", list, "", web("ivan")).Header().Get("ETag")
	st := sent{owner: g.Owner.ID, rev: g.Rev, graphAt: h.clock}
	var examples map[string]struct {
		Status int `json:"status"`
	}
	readFixture(t, "responses.json", &examples)
	change(examples["PUT /api/v1/graphs/{id}/archive"].Status, archive, web("ivan"))
	change(204, archive, bearer(ivan))
	var audits int
	if err := h.st.DB.QueryRow("SELECT count(*) FROM audit WHERE graph_id=? AND event='graph_archived'", g.ID).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("archive audits: %d %v", audits, err)
	}
	events, _, err := h.svc.changes(context.Background(), g.ID, base, &st, h.clock)
	if err != nil || len(events) != 1 || !bytes.Contains(events[0], []byte(`"archived":true`)) {
		t.Fatalf("archive stream: %s %v", events, err)
	}
	if r := h.call("GET", list, "", web("ivan"), header("If-None-Match", tag)); r.Code != 200 || r.Header().Get("ETag") == tag {
		t.Fatal("stale active list")
	}
	for _, q := range []string{"archived=2", "show_completed=no"} {
		if r := h.call("GET", list+"&"+q, "", web("ivan")); r.Code != 400 {
			t.Fatalf("invalid %s: %d", q, r.Code)
		}
	}
	check := func(query string, n int, want filterCounts) {
		t.Helper()
		var p graphList
		r := h.call("GET", list+query, "", web("ivan"))
		mustJSON(t, r, &p)
		if r.Code != 200 || len(p.Graphs) != n || p.Counts == nil || *p.Counts != want {
			t.Fatalf("%s: %s", query, r.Body)
		}
		if strings.Contains(query, "archived=1") && n > 0 && (!p.Graphs[0].Archived || p.Graphs[0].ID != g.ID) {
			t.Fatal("not the archived graph")
		}
	}
	check("&scope=waiting", 0, filterCounts{All: 1})
	check("&q=ivan", 0, filterCounts{All: 1})
	check("&archived=1&scope=mine&q=IVAN", 1, filterCounts{1, 1, 1})
	check("&archived=1&scope=waiting&show_completed=0", 1, filterCounts{1, 1, 1})
	h.mu.Lock()
	h.clock = h.clock.Add(time.Hour)
	h.mu.Unlock()
	var meta metadata
	mustJSON(t, h.call("GET", path, "", bearer(ivan)), &meta)
	if !meta.Archived || *meta.OwnerSyncedAt != *g.OwnerSyncedAt {
		t.Fatal("archive heartbeat changed")
	}
	const done = `{"version":1,"lang":"en","stages":["one","two"],"items":[{"id":"one","title":"Task","stage":1,"status":"done"}]}`
	put := func(rev int, snap string) {
		t.Helper()
		r := h.call("PUT", path+"/snapshot", fmt.Sprintf(`{"base_rev":%d,"snapshot":%s}`, rev, snap), bearer(ivan))
		if r.Code != 200 {
			t.Fatal(r.Body)
		}
	}
	put(1, done)
	check("&archived=1", 1, filterCounts{All: 1, Mine: 1})
	check("&archived=1&show_completed=0", 0, filterCounts{})
	change(204, `{"archived":false}`, web("alice"))
	check("&archived=1", 0, filterCounts{})
	check("", 2, filterCounts{All: 2, Mine: 1})
	check("&show_completed=0", 1, filterCounts{All: 1}) // the empty graph
	check("&show_completed=0&scope=mine", 0, filterCounts{All: 1})
	put(2, waiting)
	check("&show_completed=0", 2, filterCounts{2, 1, 1})
}

func TestArchiveCatchesConcurrentSync(t *testing.T) {
	h := newHub(t)
	tok := h.person("ivan")
	g := h.publish(tok, minimal)
	ctx := context.Background()
	stale, err := loadGraph(ctx, h.st.DB, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The owner syncs again after the archive handler read the metadata.
	snap := withItems(`{"id":"A1","title":"Task","stage":0,"status":"doing","summary":"` + strings.Repeat("data", 300) + `"}`)
	h.put(g.ID, 1, snap, tok)
	who := auth.Identity{Kind: auth.Web, User: auth.User{ID: g.Owner.ID}}
	if err := h.svc.setArchive(ctx, who, stale, true); err != nil {
		t.Fatal(err)
	}
	var packed bool
	if err := h.st.DB.QueryRow("SELECT packed IS NOT NULL FROM snapshots WHERE graph_id=? AND rev=2", g.ID).Scan(&packed); err != nil || !packed {
		t.Fatalf("latest revision left unpacked: %v", err)
	}
}

func TestArchiveSnapshotStorage(t *testing.T) {
	h := newHub(t)
	tok := h.person("ivan")
	g := h.publish(tok, minimal)
	path := "/api/v1/graphs/" + g.ID
	if r := h.call("POST", path+"/entries", `{"kind":"comment","body":"remember"}`, web("ivan")); r.Code != 201 {
		t.Fatal(r.Body)
	}
	const n = 20
	for rev := 1; rev < n; rev++ {
		snap := fmt.Sprintf(`{"version":1,"lang":"en","task":{"title":"Revision %d"},"stages":["plan","done"],"items":[{"id":"one","title":"Task","stage":0,"status":"doing","summary":"%s"}]}`, rev, strings.Repeat("Long description. ", 100))
		r := h.call("PUT", path+"/snapshot", fmt.Sprintf(`{"base_rev":%d,"snapshot":%s}`, rev, snap), bearer(tok))
		if r.Code != 200 {
			t.Fatal(r.Body)
		}
	}
	ctx := context.Background()
	history := func() string {
		var all strings.Builder
		for i := 1; i <= n; i++ {
			b, err := snapshotBody(ctx, h.st.DB, g.ID, int64(i))
			if err != nil {
				t.Fatal(err)
			}
			all.WriteString(b)
		}
		return all.String()
	}
	before := history()
	read := func(suffix string) string {
		r := h.call("GET", path+suffix, "", web("ivan"))
		if r.Code != 200 {
			t.Fatal(r.Body)
		}
		return r.Body.String()
	}
	snap, entries := read("/snapshot"), read("/entries")
	for _, v := range []string{"true", "false"} {
		r := h.call("PUT", path+"/archive", `{"archived":`+v+`}`, web("ivan"))
		if r.Code != 204 {
			t.Fatal(r.Body)
		}
		if history() != before || snap != read("/snapshot") || entries != read("/entries") || !strings.Contains(read("/export"), "remember") {
			t.Fatal("archive changed graph contents")
		}
		if _, err := h.st.DB.Exec("DELETE FROM graph_catalog"); err != nil {
			t.Fatal(err)
		}
		if err := PrepareCatalog(ctx, h.st.DB); err != nil {
			t.Fatal(err)
		}
	}
	var size int
	if err := h.st.DB.QueryRow("SELECT SUM(length(CAST(body AS BLOB))+coalesce(length(packed),0)) FROM snapshots WHERE graph_id=?", g.ID).Scan(&size); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d revisions: %d bytes -> %d bytes", n, len(before), size)
	if size >= len(before)/2 {
		t.Fatal("expected substantial compression")
	}
	if _, err := unpackSnapshot([]byte("broken")); err == nil {
		t.Fatal("corrupt snapshot accepted")
	}
}
