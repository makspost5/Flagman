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
	"sort"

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
		if stored, err := setOwnerSynced(ctx, s.db, g.meta.ID, who.User.ID, at); err != nil {
			s.log.Error("owner synced", "err", err) // the request itself still works
		} else if stored {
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
	var created string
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
		created = g.id
		record = &store.AuditRecord{Event: "graph_published", Attrs: []any{"graph", g.id, "user", who.User.ID}}
		return s.audit.Add(ctx, tx, *record)
	})
	if err == nil && record != nil {
		s.audit.Emit(*record)
		// A new id has no parents yet; the walk keeps the rule simple: every new snapshot wakes them.
		s.wakeParents(ctx, created)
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

// remove deletes a graph: its owner may, and an admin on the web. The owner is read again
// under the write lock: a graph handed over meanwhile is no longer the previous owner's.
func (s *Service) remove(ctx context.Context, who auth.Identity, g graph) error {
	if who.User.ID != g.meta.Owner.ID && !who.Admin() {
		return ErrNoDelete
	}
	var record store.AuditRecord
	err := store.InTx(ctx, s.db, func(tx *sql.Tx) error {
		cur, err := loadGraph(ctx, tx, g.meta.ID)
		if err != nil {
			return err
		}
		if who.User.ID != cur.meta.Owner.ID && !who.Admin() {
			return ErrNoDelete
		}
		record = store.AuditRecord{Event: "graph_deleted", Attrs: []any{"graph", g.meta.ID, "user", who.User.ID,
			"owner", cur.meta.Owner.ID, "admin", who.Admin()}}
		if err := deleteGraph(ctx, tx, g.meta.ID); err != nil {
			return err
		}
		return s.audit.Add(ctx, tx, record)
	})
	if err == nil {
		s.audit.Emit(record)
		s.streams.notify(g.meta.ID)   // open streams get deleted and end
		s.wakeParents(ctx, g.meta.ID) // their summaries show the subgraph unavailable
	}
	return err
}

// handOver gives graph id to the person with login, for an admin on the web. The new owner's
// fm has not synced the graph yet, so owner_synced_at starts again; the previous owner's next
// snapshot or agent entry gets 403. Handing a graph to its owner changes nothing.
func (s *Service) handOver(ctx context.Context, who auth.Identity, id, login string) (metadata, error) {
	if !who.Admin() {
		return metadata{}, ErrNoHandOver
	}
	var record *store.AuditRecord
	var meta metadata
	err := store.InTx(ctx, s.db, func(tx *sql.Tx) error {
		cur, err := loadGraph(ctx, tx, id)
		if err != nil {
			return err
		}
		to, issuer, found, err := userByLogin(ctx, tx, login)
		if err != nil {
			return err
		}
		switch {
		case !found:
			return ErrUnknownLogin
		case issuer == auth.LocalIssuer:
			return ErrLocalOwner
		case to == cur.meta.Owner.ID:
			meta = cur.meta
			return nil
		}
		from := cur.meta.Owner.ID
		if err := setOwner(ctx, tx, id, to); err != nil {
			return err
		}
		if cur, err = loadGraph(ctx, tx, id); err != nil {
			return err
		}
		meta = cur.meta
		record = &store.AuditRecord{Event: "graph_owner_changed", Attrs: []any{"graph", id, "user", who.User.ID,
			"from", from, "to", to}}
		return s.audit.Add(ctx, tx, *record)
	})
	if err != nil {
		return metadata{}, err
	}
	if record != nil {
		s.audit.Emit(*record)
		s.streams.notify(id) // open streams send the graph event with the new owner
	}
	return meta, nil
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
		if err := replaceLinks(ctx, tx, id, subLinks(snap)); err != nil {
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
		s.wakeParents(ctx, id)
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

// Bounds of the subgraph summary walk (design "Levels and cycles"): how many levels it
// follows, and how many graphs one request may load. Snapshots of anyone may link to anything,
// so without the second bound a few graphs whose many items link to the same next graph, level
// after level, would make one request read the database for minutes.
const maxSubDepth = 8

// maxSubLoads is a variable only so that a test can lower it.
var maxSubLoads = 500

// subWalk is the state of one request's walk down the subgraphs.
type subWalk struct {
	seen   map[string]bool         // the graphs on the way down from the parent
	memo   map[string]subgraphPart // graphs whose summary does not depend on the way to them
	loaded int                     // graphs visited so far, against maxSubLoads
	cache  map[string]subLoad      // graphs read from the database in this request, each once
}

// subLoad is a graph with its current snapshot as the walk read it; found is false when the
// graph or its snapshot is not there (any more).
type subLoad struct {
	g     graph
	body  string
	found bool
}

// subgraphPart is what childSummary found for one graph.
type subgraphPart struct {
	sum              subSummary
	available, cycle bool
}

func newSubWalk(parent string) *subWalk {
	return &subWalk{seen: map[string]bool{parent: true}, memo: map[string]subgraphPart{}, cache: map[string]subLoad{}}
}

// stop reports whether a link to id is not followed: it comes back to a graph on the way down,
// goes deeper than maxSubDepth, or the walk has loaded its share of graphs.
func (w *subWalk) stop(id string, depth int) bool {
	return w.seen[id] || depth > maxSubDepth || w.loaded >= maxSubLoads
}

// load reads graph id and its snapshot once per request.
func (w *subWalk) load(ctx context.Context, q store.Queryer, id string) (subLoad, error) {
	if l, ok := w.cache[id]; ok {
		return l, nil
	}
	l := subLoad{}
	g, err := loadGraph(ctx, q, id)
	if err == nil {
		var body string
		body, err = snapshotBody(ctx, q, id, g.meta.Rev)
		if err == nil {
			l = subLoad{g: g, body: body, found: true}
		}
	}
	if err != nil && !errors.Is(err, ErrNotFound) { // not found: deleted, or replaced meanwhile
		return subLoad{}, err
	}
	w.cache[id] = l
	return l, nil
}

// childSummary is the state of graph id as an item of its parent shows it: the status rule over
// its current snapshot, where an item linked to a subgraph of its own counts with that
// subgraph's computed status, so a deep hierarchy is fresh even while owners in between are
// offline. A link that w does not follow (subWalk.stop) counts as recorded, and cycle is true;
// when id itself is such a graph, all its items count as recorded. available is false when the
// graph does not exist (any more). The walk follows the path, not every graph it met: two items
// reaching the same subgraph are not a cycle. A summary without cycle depends on nothing above
// it, so it is kept in w.memo and each graph is read once.
func (s *Service) childSummary(ctx context.Context, q store.Queryer, w *subWalk, id string, depth int) (subgraphPart, error) {
	if p, ok := w.memo[id]; ok {
		return p, nil
	}
	w.loaded++
	l, err := w.load(ctx, q, id)
	if err != nil {
		return subgraphPart{}, err
	}
	if !l.found {
		return subgraphPart{}, nil
	}
	body := l.body
	items := snapItems(body)
	list := make([]subItem, len(items))
	for i, it := range items {
		list[i] = it.subItem
	}
	if w.seen[id] || depth > maxSubDepth {
		return subgraphPart{sum: subStatus(list), available: true, cycle: true}, nil
	}
	w.seen[id] = true
	defer delete(w.seen, id)
	cycle := false
	here := map[string]subgraphPart{} // the same link twice in one snapshot is followed once
	for i, it := range items {
		if it.Sub == "" {
			continue
		}
		child, ok := here[it.Sub]
		if !ok {
			if _, known := w.memo[it.Sub]; !known && w.stop(it.Sub, depth+1) {
				child = subgraphPart{available: false, cycle: true} // counts as recorded
			} else if child, err = s.childSummary(ctx, q, w, it.Sub, depth+1); err != nil {
				return subgraphPart{}, err
			}
			here[it.Sub] = child
		}
		cycle = cycle || child.cycle
		if child.available {
			list[i].Status = child.sum.Status
		}
	}
	p := subgraphPart{sum: subStatus(list), available: true, cycle: cycle}
	if !cycle {
		w.memo[id] = p
	}
	return p, nil
}

// subgraphs lists the items of graph g that link to a subgraph, in the order of its snapshot,
// each with the subgraph's summary.
func (s *Service) subgraphs(ctx context.Context, g graph, base string) ([]subgraphInfo, error) {
	body, err := snapshotBody(ctx, s.db, g.meta.ID, g.meta.Rev)
	if err != nil {
		return nil, err
	}
	out := []subgraphInfo{}
	walk := newSubWalk(g.meta.ID)
	details := map[string]subgraphInfo{} // the same graph linked by many items is described once
	for _, it := range snapItems(body) {
		if it.Sub == "" {
			continue
		}
		info := subgraphInfo{Item: it.ID, Graph: it.Sub}
		if d, ok := details[it.Sub]; ok {
			d.Item = it.ID
			out = append(out, d)
			continue
		}
		var part subgraphPart
		if _, known := walk.memo[it.Sub]; !known && walk.loaded >= maxSubLoads {
			part = subgraphPart{available: false, cycle: true} // past the budget: counts as recorded
		} else if part, err = s.childSummary(ctx, s.db, walk, it.Sub, 1); err != nil {
			return nil, err
		}
		if l := walk.cache[it.Sub]; part.available && l.found {
			sum := part.sum
			task := summarize([]byte(l.body))
			info.Available, info.Cycle = true, part.cycle
			info.subgraphDetail = &subgraphDetail{Title: task.title, Key: task.key, Owner: l.g.meta.Owner,
				URL: base + "/g/" + it.Sub, Rev: l.g.meta.Rev, UpdatedAt: l.g.meta.UpdatedAt,
				Items: itemCount{Total: sum.Total, Done: sum.Done, Waiting: sum.Waiting}, Status: sum.Status}
		}
		details[it.Sub] = info
		out = append(out, info)
	}
	return out, nil
}

// parents lists the items of other graphs that link to graph id, the most recently updated
// graph first. A link from a graph that no longer exists is left out.
func (s *Service) parents(ctx context.Context, id, base string) ([]parentInfo, error) {
	links, err := parentsOf(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	out := []parentInfo{}
	for _, l := range links {
		p, err := loadGraph(ctx, s.db, l.Graph)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		body, err := snapshotBody(ctx, s.db, l.Graph, p.meta.Rev)
		if errors.Is(err, ErrNotFound) { // deleted meanwhile
			continue
		}
		if err != nil {
			return nil, err
		}
		info := parentInfo{Graph: l.Graph, Item: l.Item, Title: summarize([]byte(body)).title, URL: base + "/g/" + l.Graph,
			updatedAt: p.meta.UpdatedAt}
		for _, it := range snapItems(body) {
			if it.ID == l.Item {
				info.ItemTitle = it.Title
				break
			}
		}
		out = append(out, info)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].updatedAt > out[j].updatedAt })
	return out, nil
}

// wakeParents sends the subgraph wake-up to the streams of every graph above id: its parents,
// their parents and so on, each once, up to maxSubDepth levels and maxSubLoads graphs (the
// links of anyone may form a huge or endless web; a hierarchy that deep is not woken above that). It runs after the commit of a change to id's snapshot,
// like streams.notify. A failure is only logged: the change itself is stored.
func (s *Service) wakeParents(ctx context.Context, id string) {
	ctx = context.WithoutCancel(ctx) // the change is committed even if the caller has gone
	seen := map[string]bool{id: true}
	level := []string{id}
	for depth := 1; depth <= maxSubDepth && len(level) > 0 && len(seen) <= maxSubLoads; depth++ {
		var next []string
		for _, cur := range level {
			links, err := parentsOf(ctx, s.db, cur)
			if err != nil {
				s.log.Error("wake parents", "graph", id, "err", err)
				return
			}
			for _, l := range links {
				if !seen[l.Graph] && len(seen) <= maxSubLoads {
					seen[l.Graph] = true
					s.streams.notifySubgraph(l.Graph)
					next = append(next, l.Graph)
				}
			}
		}
		level = next
	}
}
