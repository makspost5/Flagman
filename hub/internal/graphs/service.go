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
	if now := s.now(); !g.meta.Archived && who.Kind == auth.Bearer && who.User.ID == g.meta.Owner.ID && syncedDue(g.meta.OwnerSyncedAt, now) {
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
		bodyBytes := canonical(snap)
		if err := insertSnapshot(ctx, tx, g.id, 1, bodyBytes, at, false); err != nil {
			return err
		}
		if err := saveCard(ctx, tx, g.id, summarize(bodyBytes)); err != nil {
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

// Archiving changes the catalog, never the revision or journal. Keep packed
// revisions on restore so that bringing a graph back is a metadata update.
func (s *Service) setArchive(ctx context.Context, who auth.Identity, g graph, archived bool) error {
	id := g.meta.ID
	latest := g.meta.Rev
	var packedThrough int64
	if g.meta.Archived {
		packedThrough = latest
	}
	for {
		if archived && packedThrough < latest {
			if err := packHistory(ctx, s.db, id, packedThrough, latest); err != nil {
				return err
			}
			packedThrough = latest
		}
		var record *store.AuditRecord
		err := store.InTx(ctx, s.db, func(tx *sql.Tx) error {
			cur, err := loadGraph(ctx, tx, id)
			if err != nil {
				return err
			}
			if who.User.ID != cur.meta.Owner.ID && !who.Admin() {
				return ErrNoArchive
			}
			if cur.meta.Archived == archived {
				return nil
			}
			// A sync may have added revisions during compression. Release the
			// write lock and pack just those revisions before changing the flag.
			if archived && cur.meta.Rev > packedThrough {
				latest = cur.meta.Rev
				return nil
			}
			if err := markArchived(ctx, tx, id, archived); err != nil {
				return err
			}
			event := "graph_restored"
			if archived {
				event = "graph_archived"
			}
			record = &store.AuditRecord{Event: event, Attrs: []any{"graph", id, "user", who.User.ID, "owner", cur.meta.Owner.ID, "admin", who.Admin()}}
			return s.audit.Add(ctx, tx, *record)
		})
		if err != nil {
			return err
		}
		if latest > packedThrough && archived {
			continue
		}
		if record != nil {
			s.audit.Emit(*record)
			s.streams.notify(id)
		}
		return nil
	}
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
		if err := insertSnapshot(ctx, tx, id, rev, sent, now, cur.meta.Archived); err != nil {
			return err
		}
		if err := saveCard(ctx, tx, id, summarize(sent)); err != nil {
			return err
		}
		if err := pruneSnapshots(ctx, tx, id, rev); err != nil {
			return err
		}
		if err := recordChanges(ctx, tx, id, cur.meta.Owner.ID, []byte(stored), sent, rev, now); err != nil {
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

// PrepareCatalog backfills old installations before serving requests. Each
// graph commits independently, so interruption does not restart the whole job.
func PrepareCatalog(ctx context.Context, db *sql.DB) error {
	ids, err := missingCards(ctx, db)
	if err != nil {
		return err
	}
	for _, id := range ids {
		err := store.InTx(ctx, db, func(tx *sql.Tx) error {
			body, err := currentBody(ctx, tx, id)
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := saveCard(ctx, tx, id, summarize([]byte(body))); err != nil {
				return err
			}
			return countExistingNotes(ctx, tx, id)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) list(ctx context.Context, who auth.Identity, base string, opts listOptions) (graphList, error) {
	var out graphList
	rows, err := listGraphs(ctx, s.db, who.User.ID, opts)
	if err != nil {
		return out, err
	}
	if opts.preview {
		if len(rows) > opts.limit {
			out.More = true
			rows = rows[:opts.limit]
		}
		out.Counts, err = catalogCounts(ctx, s.db, who.User.ID, opts)
		if err != nil {
			return out, err
		}
	}
	for i := range rows {
		rows[i].Mine = rows[i].Owner.ID == who.User.ID
		rows[i].URL = base + "/g/" + rows[i].ID
	}
	out.Graphs = rows
	return out, nil
}
