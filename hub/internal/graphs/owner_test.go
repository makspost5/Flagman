package graphs

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/makspost5/Flagman/hub/internal/auth"
)

// POST /api/v1/graphs/{id}/owner (protocol): only an admin on the web hands a graph over;
// the previous owner loses the snapshot and the agent's entries, the new one gets them, and
// everyone signed in still reads it.
func TestHandOver(t *testing.T) {
	h := newHub(t)
	ivan, maria, alice := h.person("ivan"), h.person("maria"), h.person("alice")
	g := h.publish(ivan, minimal)
	path := "/api/v1/graphs/" + g.ID
	hand := func(want int, data string, opts ...opt) *metadata {
		t.Helper()
		r := h.call("POST", path+"/owner", data, opts...)
		if r.Code != want {
			t.Fatalf("hand over %s: got %d, want %d: %s", data, r.Code, want, r.Body)
		}
		if want == http.StatusBadRequest {
			if e := errOf(t, r); e.Error.Code != "invalid" || e.Error.Field == nil || *e.Error.Field != "login" {
				t.Fatalf("hand over %s: %s", data, r.Body)
			}
		}
		if want != http.StatusOK {
			return nil
		}
		var m metadata
		mustJSON(t, r, &m)
		return &m
	}
	owner := func() string {
		t.Helper()
		var m metadata
		mustJSON(t, h.call("GET", path, "", bearer(maria)), &m)
		return m.Owner.Login
	}
	audits := func() int {
		t.Helper()
		var n int
		if err := h.st.DB.QueryRow("SELECT count(*) FROM audit WHERE graph_id=? AND event='graph_owner_changed'", g.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// refused: nobody signed in, a member, the owner who is no admin, an admin's token
	toMaria := `{"login":"maria"}`
	hand(http.StatusUnauthorized, toMaria)
	hand(http.StatusForbidden, toMaria, web("maria"))
	hand(http.StatusForbidden, toMaria, web("ivan"))
	hand(http.StatusForbidden, toMaria, bearer(alice))
	// a login the hub does not know, none at all, and the emergency admin, who has no fm
	hand(http.StatusBadRequest, `{"login":"nobody"}`, web("alice"))
	hand(http.StatusBadRequest, `{}`, web("alice"))
	hand(http.StatusBadRequest, `{"login":"  "}`, web("alice"))
	h.session()
	var emergency string
	if err := h.st.DB.QueryRow("SELECT login FROM users WHERE issuer = ?", auth.LocalIssuer).Scan(&emergency); err != nil {
		t.Fatal(err)
	}
	hand(http.StatusBadRequest, body(map[string]any{"login": emergency}), web("alice"))
	if owner() != "ivan" || audits() != 0 {
		t.Fatalf("a refused hand-over changed the graph: owner %s, %d audits", owner(), audits())
	}

	// an open stream learns the new owner from the graph event
	srv := h.serve(nil)
	s := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
	s.start(g.ID, 1)

	m := hand(http.StatusOK, toMaria, web("alice"))
	if m.Owner.Login != "maria" || m.OwnerSyncedAt != nil || m.Rev != g.Rev || m.URL != base+"/g/"+g.ID {
		t.Fatalf("after hand over: %+v", m)
	}
	var ev metadata
	decodeEvent(t, s.expect("graph"), &ev)
	if ev.Owner.Login != "maria" {
		t.Fatalf("graph event owner %q", ev.Owner.Login)
	}
	if audits() != 1 {
		t.Fatalf("%d audits", audits())
	}
	hand(http.StatusOK, toMaria, web("alice")) // a repeat changes nothing
	if audits() != 1 {
		t.Fatal("a repeat was audited")
	}

	// the previous owner: no snapshot, no agent entry, no archive, no delete; still reads
	const snap = `{"base_rev":1,"snapshot":{"version":1,"lang":"en","stages":["plan","done"],"items":[{"id":"a","title":"A","stage":-1,"status":"todo"}]}}`
	note := `{"kind":"decision","body":"use the new owner"}`
	for _, c := range []struct {
		method, path, data string
		o                  opt
	}{
		{"PUT", path + "/snapshot", snap, bearer(ivan)},
		{"POST", path + "/entries", note, bearer(ivan)},
		{"PUT", path + "/archive", `{"archived":true}`, web("ivan")},
		{"DELETE", path, "", bearer(ivan)},
	} {
		if r := h.call(c.method, c.path, c.data, c.o); r.Code != http.StatusForbidden {
			t.Fatalf("previous owner %s %s: %d %s", c.method, c.path, r.Code, r.Body)
		}
	}
	if r := h.call("GET", path+"/snapshot", "", bearer(ivan)); r.Code != http.StatusOK {
		t.Fatalf("previous owner reads: %d", r.Code)
	}
	// the new owner writes both
	if r := h.call("PUT", path+"/snapshot", snap, bearer(maria)); r.Code != http.StatusOK {
		t.Fatalf("new owner snapshot: %d %s", r.Code, r.Body)
	}
	if r := h.call("POST", path+"/entries", note, bearer(maria)); r.Code != http.StatusCreated {
		t.Fatalf("new owner entry: %d %s", r.Code, r.Body)
	}

	// an archived graph is handed over too, and stays archived
	if r := h.call("PUT", path+"/archive", `{"archived":true}`, web("maria")); r.Code != http.StatusNoContent {
		t.Fatalf("archive: %d", r.Code)
	}
	if m := hand(http.StatusOK, `{"login":"ivan"}`, web("alice")); m.Owner.Login != "ivan" || !m.Archived {
		t.Fatalf("archived hand over: %+v", m)
	}
	if r := h.call("POST", "/api/v1/graphs/gnone/owner", toMaria, web("alice")); r.Code != http.StatusNotFound {
		t.Fatalf("no such graph: %d", r.Code)
	}
}

// A call of the previous owner's fm that started before the hand-over does not mark the
// graph synced for the new owner.
func TestOwnerSyncedAfterHandOver(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	h.person("maria")
	h.person("alice")
	g := h.publish(ivan, minimal)
	if r := h.call("POST", "/api/v1/graphs/"+g.ID+"/owner", `{"login":"maria"}`, web("alice")); r.Code != http.StatusOK {
		t.Fatalf("hand over: %d %s", r.Code, r.Body)
	}
	stored, err := setOwnerSynced(context.Background(), h.st.DB, g.ID, g.Owner.ID, "2026-12-18T10:00:00.000Z")
	if err != nil || stored {
		t.Fatalf("the previous owner's sync was stored: %v %v", stored, err)
	}
	var m metadata
	mustJSON(t, h.call("GET", "/api/v1/graphs/"+g.ID, "", web("maria")), &m)
	if m.OwnerSyncedAt != nil {
		t.Fatalf("owner_synced_at %s after the hand-over", *m.OwnerSyncedAt)
	}
}

// A delete checks the owner again under the write lock: the previous owner, holding the graph
// as it was before the hand-over, cannot delete it.
func TestDeleteAfterHandOver(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	h.person("maria")
	h.person("alice")
	g := h.publish(ivan, minimal)
	stale, err := loadGraph(context.Background(), h.st.DB, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r := h.call("POST", "/api/v1/graphs/"+g.ID+"/owner", `{"login":"maria"}`, web("alice")); r.Code != http.StatusOK {
		t.Fatalf("hand over: %d %s", r.Code, r.Body)
	}
	var id string
	if err := h.st.DB.QueryRow("SELECT id FROM users WHERE login = 'ivan'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	who := auth.Identity{Kind: auth.Bearer, User: auth.User{ID: id, Login: "ivan", Role: auth.Member}}
	if err := h.svc.remove(context.Background(), who, stale); !errors.Is(err, ErrNoDelete) {
		t.Fatalf("delete with the stale owner: %v", err)
	}
	if r := h.call("GET", "/api/v1/graphs/"+g.ID, "", web("maria")); r.Code != http.StatusOK {
		t.Fatalf("the graph is gone: %d", r.Code)
	}
}
