package graphs

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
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
