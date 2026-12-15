package graphs

// The journal's operations: appending entries, hiding them, reading them.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/makspost5/Flagman/hub/internal/auth"
	"github.com/makspost5/Flagman/hub/internal/store"
)

// entryRequest is a checked POST entries body: kind is set, and body unless it is a move
// without a note; the references are checked against the graph in addEntry. A move has
// baseRev, and status or stage.
type entryRequest struct {
	kind    string
	body    *string
	item    *string
	replyTo *int64
	status  *string
	stage   *int64
	baseRev *int64
}

// addEntry appends an entry by who to graph id. With an Idempotency-Key a repeat gets the
// entry back as it is now: the key keeps only the entry's seq, so a text hidden later is
// neither kept with the key nor sent again.
func (s *Service) addEntry(ctx context.Context, who auth.Identity, id string, req entryRequest, key idemKey) (reply, error) {
	now := s.now()
	at := store.Stamp(now)
	var out reply
	var record *store.AuditRecord
	err := store.InTx(ctx, s.db, func(tx *sql.Tx) error {
		kept, found, err := s.replayed(ctx, tx, key, now)
		if err != nil {
			return err
		}
		if found {
			var first struct {
				Seq int64 `json:"seq"`
			}
			if err := json.Unmarshal(kept.body, &first); err != nil {
				return err
			}
			if _, err := loadGraph(ctx, tx, id); err != nil { // deleted meanwhile
				return err
			}
			e, err := loadEntry(ctx, tx, id, first.Seq)
			if err != nil {
				return err
			}
			out.status = kept.status
			out.body, err = json.Marshal(e)
			return err
		}
		// Read again under the write lock: the owner, the snapshot and last_seq are final.
		cur, err := loadGraph(ctx, tx, id)
		if err != nil {
			return err
		}
		via := channel(who)
		if via == viaAgent && cur.meta.Owner.ID != who.User.ID {
			return ErrAgentNotOwner
		}
		var move *moveInfo
		if req.kind == kindMove {
			snap, err := snapshotBody(ctx, tx, id, cur.meta.Rev)
			if err != nil {
				return err
			}
			places, stages, err := placesOf([]byte(snap))
			if err != nil {
				return err
			}
			// before the item: the person saw another graph, and the item may differ in it
			if err := checkBaseRev(ctx, tx, id, *req.item, *req.baseRev, cur.meta.Rev, []byte(snap), places); err != nil {
				return err
			}
			// an item linked to a subgraph gets its status and stage from it (design
			// "Subgraphs"): neither is moved by hand, as fm refuses them too
			if linkedItem(snap, *req.item) {
				return ErrSubgraphMove
			}
			from, to, p := decideMove(places, stages, *req.item, req.status, req.stage)
			if p != nil {
				return p
			}
			move = &moveInfo{From: from, To: to, Rev: cur.meta.Rev}
		} else if req.item != nil {
			snap, err := snapshotBody(ctx, tx, id, cur.meta.Rev)
			if err != nil {
				return err
			}
			ids, err := itemIDs(snap)
			if err != nil {
				return err
			}
			if !ids[*req.item] {
				return &Problem{Code: "invalid", Field: "item"}
			}
		}
		if req.replyTo != nil {
			to, err := loadEntry(ctx, tx, id, *req.replyTo)
			if errors.Is(err, ErrNoEntry) || err == nil && (to.Hidden || to.Kind == kindHide) {
				return &Problem{Code: "invalid", Field: "reply_to"}
			}
			if err != nil {
				return err
			}
		}
		seq := cur.meta.LastSeq + 1
		err = appendEntry(ctx, tx, id, seq, newEntry{item: req.item, kind: req.kind, body: req.body,
			replyTo: req.replyTo, authorID: who.User.ID, via: via, at: at, move: move})
		if err != nil {
			return err
		}
		if move != nil {
			record = &store.AuditRecord{Event: "item_moved", Attrs: []any{"graph", id, "user", who.User.ID,
				"login", who.User.Login, "seq", seq, "item", *req.item, "from", move.From, "to", move.To}}
			if err := s.audit.Add(ctx, tx, *record); err != nil {
				return err
			}
		}
		e, err := loadEntry(ctx, tx, id, seq)
		if err != nil {
			return err
		}
		body, err := json.Marshal(e)
		if err != nil {
			return err
		}
		out = reply{status: http.StatusCreated, body: body}
		if key.key != "" {
			return saveReply(ctx, tx, key, reply{status: out.status, body: []byte(fmt.Sprintf(`{"seq":%d}`, seq))}, at)
		}
		return nil
	})
	if err == nil {
		if record != nil {
			s.audit.Emit(*record)
		}
		s.streams.notify(id) // a repeat wakes the streams for nothing, and they send nothing
	}
	return out, err
}

// checkBaseRev returns a RevConflict unless a move of item based on snapshot baseRev may be
// taken against the current one, rev, whose items are at places: baseRev is rev, or an older
// snapshot the hub still keeps, from which the history of the graph is complete, with the
// same stages, in which the item is as it is now and has not changed since.
func checkBaseRev(ctx context.Context, tx *sql.Tx, id, item string, baseRev, rev int64, cur []byte, places map[string]place) error {
	conflict := &RevConflict{Rev: rev, BaseRev: baseRev}
	if baseRev == rev {
		return nil
	}
	if baseRev > rev {
		return conflict
	}
	from, err := historyFrom(ctx, tx, id)
	if err != nil {
		return err
	}
	if baseRev < from { // the item may have changed with no change recorded
		return conflict
	}
	old, err := snapshotBody(ctx, tx, id, baseRev)
	if errors.Is(err, ErrNotFound) { // pruned, or never there
		return conflict
	}
	if err != nil {
		return err
	}
	then, _, err := placesOf([]byte(old))
	if err != nil {
		return err
	}
	same, err := sameStages([]byte(old), cur)
	if err != nil {
		return err
	}
	last, err := lastChangeRev(ctx, tx, id, item)
	if err != nil {
		return err
	}
	if !staleMoveOK(then, places, item, same, last > baseRev) {
		return conflict
	}
	return nil
}

// replayed returns the answer kept for an Idempotency-Key (none when key.key is empty), and
// forgets the keys older than idempotencyTTL.
func (s *Service) replayed(ctx context.Context, q store.Queryer, key idemKey, now time.Time) (reply, bool, error) {
	if key.key == "" {
		return reply{}, false, nil
	}
	if err := sweepReplies(ctx, q, store.Stamp(now.Add(-idempotencyTTL))); err != nil {
		return reply{}, false, err
	}
	return findReply(ctx, q, key)
}

// hideable returns entry seq of graph g if who may hide it: its author may, and an admin on the web.
func (s *Service) hideable(ctx context.Context, who auth.Identity, g graph, seq int64) (entry, error) {
	e, err := loadEntry(ctx, s.db, g.meta.ID, seq)
	if err != nil {
		return entry{}, err
	}
	if e.Author.ID != who.User.ID && !who.Admin() {
		return entry{}, ErrNoHide
	}
	return e, nil
}

// hide hides entry seq of graph id and appends the hide record, which it returns. An entry
// already hidden gets its first hide record back, and nothing changes. The hidden text and
// the reason go to the audit table only.
func (s *Service) hide(ctx context.Context, who auth.Identity, id string, seq int64, reason string) (entry, error) {
	at := store.Stamp(s.now())
	var out entry
	var record *store.AuditRecord
	err := store.InTx(ctx, s.db, func(tx *sql.Tx) error {
		cur, err := loadGraph(ctx, tx, id)
		if err != nil {
			return err
		}
		e, err := loadEntry(ctx, tx, id, seq)
		if err != nil {
			return err
		}
		switch {
		case e.Author.ID != who.User.ID && !who.Admin():
			return ErrNoHide
		case e.Kind == kindHide:
			return ErrHideRecord
		case e.Hidden:
			out, err = hideRecord(ctx, tx, id, seq)
			return err
		}
		next := cur.meta.LastSeq + 1
		if err := setHidden(ctx, tx, id, seq); err != nil {
			return err
		}
		err = appendEntry(ctx, tx, id, next, newEntry{kind: kindHide, replyTo: &seq, authorID: who.User.ID,
			via: channel(who), at: at})
		if err != nil {
			return err
		}
		private := map[string]string{"body": orEmpty(e.Body)}
		if reason != "" {
			private["reason"] = reason
		}
		record = &store.AuditRecord{Event: "entry_hidden", Attrs: []any{"graph", id, "user", who.User.ID,
			"login", who.User.Login, "seq", seq, "author", e.Author.ID, "hide_seq", next, "admin", who.Admin()},
			Private: private}
		if err := s.audit.Add(ctx, tx, *record); err != nil {
			return err
		}
		out, err = loadEntry(ctx, tx, id, next)
		return err
	})
	if err == nil && record != nil {
		s.audit.Emit(*record)
		s.streams.notify(id)
	}
	return out, err
}

func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

type entriesAnswer struct {
	Entries []entry `json:"entries"`
	More    bool    `json:"more"`
}

// entries returns at most limit entries of graph id after seq since.
func (s *Service) entries(ctx context.Context, id string, since int64, limit int) (entriesAnswer, error) {
	list, err := listEntries(ctx, s.db, id, since, limit+1)
	if err != nil {
		return entriesAnswer{}, err
	}
	if len(list) > limit {
		return entriesAnswer{Entries: list[:limit], More: true}, nil
	}
	return entriesAnswer{Entries: list}, nil
}

// exportDoc is GET export (protocol "GET /api/v1/graphs/{id}/export").
type exportDoc struct {
	Format   string         `json:"format"`
	Version  int            `json:"version"`
	Graph    metadata       `json:"graph"`
	Snapshot snapshotAnswer `json:"snapshot"`
	Entries  []entry        `json:"entries"`
	Changes  []itemChange   `json:"item_changes"`
}

// export returns the graph, its snapshot and its whole journal as of one moment, and
// records the export in the audit log. base is the hub's URL for the graph's link.
func (s *Service) export(ctx context.Context, who auth.Identity, id, base string) (exportDoc, error) {
	var out exportDoc
	record := store.AuditRecord{Event: "graph_exported", Attrs: []any{"graph", id, "user", who.User.ID,
		"login", who.User.Login}}
	err := store.InTx(ctx, s.db, func(tx *sql.Tx) error {
		g, err := loadGraph(ctx, tx, id)
		if err != nil {
			return err
		}
		snap, err := snapshotBody(ctx, tx, id, g.meta.Rev)
		if err != nil {
			return err
		}
		list, err := listEntries(ctx, tx, id, 0, -1)
		if err != nil {
			return err
		}
		changes, err := allChanges(ctx, tx, id)
		if err != nil {
			return err
		}
		moves, err := moveStates(ctx, tx, id)
		if err != nil {
			return err
		}
		g.meta.URL = base + "/g/" + id
		out = exportDoc{Format: "flagman-hub-export", Version: 1, Graph: g.meta, Entries: list, Changes: changes,
			Snapshot: snapshotAnswer{Rev: g.meta.Rev, UpdatedAt: g.meta.UpdatedAt, WaitSince: waitSince(g.waits),
				Moves: moves, Snapshot: json.RawMessage(snap)}}
		return s.audit.Add(ctx, tx, record)
	})
	if err == nil {
		s.audit.Emit(record)
	}
	return out, err
}
