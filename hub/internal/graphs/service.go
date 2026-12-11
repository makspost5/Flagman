package graphs

// The graph's operations: who may do what, transactions, audit. Requests and
// answers are http.go's business; the one HTTP notion here is the answer an Idempotency-Key
// keeps for a repeat.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/makspost5/Flagman/hub/internal/auth"
	"github.com/makspost5/Flagman/hub/internal/store"
)

// find returns a graph for a signed-in person, and moves owner_synced_at when the owner's fm
// (a bearer token) calls it.
func (s *Service) find(ctx context.Context, who auth.Identity, id string) (graph, error) {
	if !graphID.MatchString(id) {
		return graph{}, ErrNotFound
	}
	g, err := loadGraph(ctx, s.db, id)
	if err != nil {
		return graph{}, err
	}
	if now := s.now(); who.Kind == auth.Bearer && who.User.ID == g.meta.Owner.ID && syncedDue(g.meta.OwnerSyncedAt, now) {
		at := store.Stamp(now)
		if err := setOwnerSynced(ctx, s.db, g.meta.ID, at); err != nil {
			s.log.Error("owner synced", "err", err) // the request itself still works
		} else {
			g.meta.OwnerSyncedAt = &at
			s.streams.notify(g.meta.ID)
		}
	}
	return g, nil
}

// publish creates a graph owned by who with its first snapshot. With an Idempotency-Key
// (key.key not empty) a repeat gets the first answer back, in the same transaction.
func (s *Service) publish(ctx context.Context, who auth.Identity, snap any, key idemKey, base string) (reply, error) {
	now := s.now()
	at := store.Stamp(now)
	var out reply
	var record *store.AuditRecord
	err := store.InTx(ctx, s.db, func(tx *sql.Tx) error {
		if r, found, err := s.replayed(ctx, tx, key, now); err != nil || found {
			out = r
			return err
		}
		g := newGraph{id: newGraphID(), ownerID: who.User.ID, at: at, waits: nextWaits(nil, snap, 0)}
		if who.Kind == auth.Bearer {
			g.ownerSyncedAt = &at
		}
		if err := insertGraph(ctx, tx, g); err != nil {
			return err
		}
		if err := insertSnapshot(ctx, tx, g.id, 1, canonical(snap), at); err != nil {
			return err
		}
		if err := replaceLinks(ctx, tx, g.id, subLinks(snap)); err != nil {
			return err
		}
		fresh, err := loadGraph(ctx, tx, g.id)
		if err != nil {
			return err
		}
		fresh.meta.URL = base + "/g/" + g.id
		body, err := json.Marshal(fresh.meta)
		if err != nil {
			return err
		}
		out = reply{status: http.StatusCreated, location: "/api/v1/graphs/" + g.id, body: body}
		if key.key != "" {
			if err := saveReply(ctx, tx, key, out, at); err != nil {
				return err
			}
		}
		record = &store.AuditRecord{Event: "graph_published", Attrs: []any{"graph", g.id, "user", who.User.ID}}
		return s.audit.Add(ctx, tx, *record)
	})
	if err == nil && record != nil {
		s.audit.Emit(*record)
	}
	return out, err
}

// remove deletes a graph: its owner may, and an admin on the web.
func (s *Service) remove(ctx context.Context, who auth.Identity, g graph) error {
	if who.User.ID != g.meta.Owner.ID && !who.Admin() {
		return ErrNoDelete
	}
	record := store.AuditRecord{Event: "graph_deleted", Attrs: []any{"graph", g.meta.ID, "user", who.User.ID,
		"owner", g.meta.Owner.ID, "admin", who.Admin()}}
	err := store.InTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := deleteGraph(ctx, tx, g.meta.ID); err != nil {
			return err
		}
		return s.audit.Add(ctx, tx, record)
	})
	if err == nil {
		s.audit.Emit(record)
		s.streams.notify(g.meta.ID) // open streams get deleted and end
	}
	return err
}

func (s *Service) snapshot(ctx context.Context, g graph) (string, error) {
	return snapshotBody(ctx, s.db, g.meta.ID, g.meta.Rev)
}

type putAnswer struct {
	Rev       int64            `json:"rev"`
	UpdatedAt string           `json:"updated_at"`
	Changed   bool             `json:"changed"`
	WaitSince map[string]int64 `json:"wait_since"`
}

// put replaces the snapshot of graph id by its owner, on revision baseRev.
func (s *Service) put(ctx context.Context, who auth.Identity, id string, baseRev int64, snap any) (putAnswer, error) {
	sent := canonical(snap)
	now := store.Stamp(s.now())
	var out putAnswer
	err := store.InTx(ctx, s.db, func(tx *sql.Tx) error {
		// Read again under the write lock: the owner and the revision are final from here.
		cur, err := loadGraph(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.meta.Owner.ID != who.User.ID { // handed over meanwhile
			return ErrNotOwner
		}
		stored, err := snapshotBody(ctx, tx, id, cur.meta.Rev)
		if errors.Is(err, ErrNotFound) { // the graph is there, so its current snapshot must be
			return fmt.Errorf("graph %s has no snapshot rev %d", id, cur.meta.Rev)
		}
		if err != nil {
			return err
		}
		switch decideWrite([]byte(stored), sent, cur.meta.Rev, baseRev) {
		case writeSame:
			out = putAnswer{Rev: cur.meta.Rev, UpdatedAt: cur.meta.UpdatedAt, WaitSince: waitSince(cur.waits)}
			return nil
		case writeConflict:
			return &RevConflict{Rev: cur.meta.Rev, BaseRev: baseRev}
		}
		rev := cur.meta.Rev + 1
		waits := nextWaits(cur.waits, snap, cur.meta.LastSeq)
		if err := insertSnapshot(ctx, tx, id, rev, sent, now); err != nil {
			return err
		}
		if err := replaceLinks(ctx, tx, id, subLinks(snap)); err != nil {
			return err
		}
		if err := pruneSnapshots(ctx, tx, id, rev); err != nil {
			return err
		}
		if err := setRev(ctx, tx, id, rev, now, waits); err != nil {
			return err
		}
		out = putAnswer{Rev: rev, UpdatedAt: now, Changed: true, WaitSince: waitSince(waits)}
		return nil
	})
	if err == nil && out.Changed {
		s.streams.notify(id)
	}
	return out, err
}

// newGraphID is a random id of 12 letters and digits.
func newGraphID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 12)
	for i := 0; i < len(b); {
		var c [1]byte
		if _, err := rand.Read(c[:]); err != nil {
			panic(err)
		}
		if int(c[0]) < 256-256%len(alphabet) {
			b[i] = alphabet[int(c[0])%len(alphabet)]
			i++
		}
	}
	return string(b)
}

// list returns the graphs who can open (today all of them), the most recently updated first.
// The items waiting on a person come from the graph's stored waits (nextWaits), the rest from
// its current snapshot.
func (s *Service) list(ctx context.Context, who auth.Identity, base string) ([]listEntry, error) {
	out := []listEntry{}
	err := listGraphs(ctx, s.db, func(m metadata, waits, body string) error {
		var w map[string]wait
		if err := json.Unmarshal([]byte(waits), &w); err != nil {
			return err
		}
		sum := summarize(body)
		m.URL = base + "/g/" + m.ID
		out = append(out, listEntry{metadata: m, Key: sum.key, Title: sum.title, Mine: m.Owner.ID == who.User.ID,
			Items: itemCount{Total: sum.total, Done: sum.done, Waiting: len(w)}})
		return nil
	})
	return out, err
}
