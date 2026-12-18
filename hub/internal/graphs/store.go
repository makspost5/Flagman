package graphs

// All the SQL of the snapshot channel. Each function takes a store.Queryer, so it runs on the
// database or inside a transaction of service.go alike.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/makspost5/Flagman/hub/internal/store"
)

func loadGraph(ctx context.Context, q store.Queryer, id string) (graph, error) {
	var g graph
	var name, synced sql.NullString
	var waits string
	err := q.QueryRowContext(ctx, `SELECT g.id, g.created_at, g.rev, g.updated_at, g.owner_synced_at, g.last_seq,
		g.waits, g.archived, u.id, u.login, u.name FROM graphs g JOIN users u ON u.id = g.owner_id WHERE g.id = ?`, id).
		Scan(&g.meta.ID, &g.meta.CreatedAt, &g.meta.Rev, &g.meta.UpdatedAt, &synced, &g.meta.LastSeq, &waits, &g.meta.Archived,
			&g.meta.Owner.ID, &g.meta.Owner.Login, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return graph{}, ErrNotFound
	}
	if err != nil {
		return graph{}, err
	}
	if name.Valid && name.String != "" {
		g.meta.Owner.Name = &name.String
	}
	if synced.Valid {
		g.meta.OwnerSyncedAt = &synced.String
	}
	if err := json.Unmarshal([]byte(waits), &g.waits); err != nil {
		return graph{}, err
	}
	return g, nil
}

// newGraph is the first row of a graph; ownerSyncedAt is nil when not published by fm.
type newGraph struct {
	id, ownerID, at string
	ownerSyncedAt   *string
	waits           map[string]wait
}

func insertGraph(ctx context.Context, q store.Queryer, g newGraph) error {
	waits, err := json.Marshal(g.waits)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO graphs (id, owner_id, created_at, rev, updated_at, owner_synced_at, last_seq, waits)
		VALUES (?, ?, ?, 1, ?, ?, 0, ?)`, g.id, g.ownerID, g.at, g.at, g.ownerSyncedAt, string(waits))
	return err
}

// setRev records that the graph moved to rev.
func setRev(ctx context.Context, q store.Queryer, id string, rev int64, at string, waits map[string]wait) error {
	b, err := json.Marshal(waits)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, "UPDATE graphs SET rev = ?, updated_at = ?, waits = ? WHERE id = ?", rev, at, string(b), id)
	return err
}

// setOwnerSynced records a call of the owner's fm. ownerID is checked again here, so a call
// that started before a hand-over does not mark the graph synced for the new owner. stored
// is false when nothing changed (the graph was handed over or archived meanwhile).
func setOwnerSynced(ctx context.Context, q store.Queryer, id, ownerID, at string) (stored bool, err error) {
	res, err := q.ExecContext(ctx, "UPDATE graphs SET owner_synced_at = ? WHERE id = ? AND owner_id = ? AND archived=0", at, id, ownerID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// setOwner hands graph id to person ownerID. Their fm has not synced it yet.
func setOwner(ctx context.Context, q store.Queryer, id, ownerID string) error {
	_, err := q.ExecContext(ctx, "UPDATE graphs SET owner_id = ?, owner_synced_at = NULL WHERE id = ?", ownerID, id)
	return err
}

// userByLogin finds a person the hub knows by login: their id and who signed them in.
func userByLogin(ctx context.Context, q store.Queryer, login string) (id, issuer string, found bool, err error) {
	err = q.QueryRowContext(ctx, "SELECT id, issuer FROM users WHERE login = ?", login).Scan(&id, &issuer)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	return id, issuer, err == nil, err
}

// deleteGraph removes the graph; its snapshots and its journal go with it (ON DELETE CASCADE).
func deleteGraph(ctx context.Context, q store.Queryer, id string) error {
	_, err := q.ExecContext(ctx, "DELETE FROM graphs WHERE id = ?", id)
	return err
}

func snapshotBody(ctx context.Context, q store.Queryer, id string, rev int64) (string, error) {
	return readBody(q.QueryRowContext(ctx, "SELECT body, packed FROM snapshots WHERE graph_id = ? AND rev = ?", id, rev))
}

func readBody(row *sql.Row) (string, error) {
	var body string
	var packed []byte
	err := row.Scan(&body, &packed)
	if errors.Is(err, sql.ErrNoRows) { // deleted or replaced meanwhile
		return "", ErrNotFound
	}
	if err != nil || packed == nil {
		return body, err
	}
	return unpackSnapshot(packed)
}

func insertSnapshot(ctx context.Context, q store.Queryer, id string, rev int64, body []byte, at string, archived bool) error {
	var packed []byte
	if archived {
		packed = newPacker().pack(body)
		if packed != nil {
			body = nil
		}
	}
	_, err := q.ExecContext(ctx, "INSERT INTO snapshots (graph_id, rev, body, created_at, packed) VALUES (?, ?, ?, ?, ?)",
		id, rev, string(body), at, packed)
	return err
}

// pruneSnapshots keeps the last KeepSnapshots snapshots of a graph whose newest is rev.
func pruneSnapshots(ctx context.Context, q store.Queryer, id string, rev int64) error {
	_, err := q.ExecContext(ctx, "DELETE FROM snapshots WHERE graph_id = ? AND rev <= ?", id, rev-KeepSnapshots)
	return err
}

// idemKey names one Idempotency-Key of one person on one endpoint, with the hash of the
// request body that came with it.
type idemKey struct {
	userID, method, path, key string
	bodyHash                  []byte
}

// reply is an answer kept for a repeat of the same request.
type reply struct {
	status   int
	location string
	body     []byte
}

// findReply returns the answer kept for k: ok is false when there is none, and the error is
// ErrKeyReused when the key came with another body.
func findReply(ctx context.Context, q store.Queryer, k idemKey) (reply, bool, error) {
	var hash []byte
	var r reply
	var location sql.NullString
	var body string
	err := q.QueryRowContext(ctx, `SELECT body_hash, status, location, response FROM idempotency_keys
		WHERE user_id = ? AND method = ? AND path = ? AND key = ?`, k.userID, k.method, k.path, k.key).
		Scan(&hash, &r.status, &location, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return reply{}, false, nil
	}
	if err != nil {
		return reply{}, false, err
	}
	if string(hash) != string(k.bodyHash) {
		return reply{}, false, ErrKeyReused
	}
	r.location, r.body = location.String, []byte(body)
	return r, true, nil
}

func saveReply(ctx context.Context, q store.Queryer, k idemKey, r reply, at string) error {
	_, err := q.ExecContext(ctx, `INSERT INTO idempotency_keys
		(user_id, method, path, key, body_hash, status, location, response, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, k.userID, k.method, k.path, k.key, k.bodyHash, r.status,
		r.location, string(r.body), at)
	return err
}

// sweepReplies forgets the keys created at or before the given time.
func sweepReplies(ctx context.Context, q store.Queryer, before string) error {
	_, err := q.ExecContext(ctx, "DELETE FROM idempotency_keys WHERE created_at <= ?", before)
	return err
}

// replaceLinks makes links the subgraph links of parent, dropping the ones it had.
func replaceLinks(ctx context.Context, q store.Queryer, parent string, links map[string]string) error {
	if _, err := q.ExecContext(ctx, "DELETE FROM subgraph_links WHERE parent_id = ?", parent); err != nil {
		return err
	}
	for item, child := range links {
		if _, err := q.ExecContext(ctx, "INSERT INTO subgraph_links (parent_id, item_id, child_id) VALUES (?, ?, ?)",
			parent, item, child); err != nil {
			return err
		}
	}
	return nil
}

// linksOf is the subgraph links of parent: item id to graph id.
func linksOf(ctx context.Context, q store.Queryer, parent string) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT item_id, child_id FROM subgraph_links WHERE parent_id = ?", parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var item, child string
		if err := rows.Scan(&item, &child); err != nil {
			return nil, err
		}
		out[item] = child
	}
	return out, rows.Err()
}

// parentLink is an item of a graph that links to another graph.
type parentLink struct{ Graph, Item string }

// parentsOf lists the items that link to child, in a stable order.
func parentsOf(ctx context.Context, q store.Queryer, child string) ([]parentLink, error) {
	rows, err := q.QueryContext(ctx, "SELECT parent_id, item_id FROM subgraph_links WHERE child_id = ? ORDER BY parent_id, item_id", child)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []parentLink
	for rows.Next() {
		var p parentLink
		if err := rows.Scan(&p.Graph, &p.Item); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
