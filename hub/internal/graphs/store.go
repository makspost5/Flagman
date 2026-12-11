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
		g.waits, u.id, u.login, u.name FROM graphs g JOIN users u ON u.id = g.owner_id WHERE g.id = ?`, id).
		Scan(&g.meta.ID, &g.meta.CreatedAt, &g.meta.Rev, &g.meta.UpdatedAt, &synced, &g.meta.LastSeq, &waits,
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

func setOwnerSynced(ctx context.Context, q store.Queryer, id, at string) error {
	_, err := q.ExecContext(ctx, "UPDATE graphs SET owner_synced_at = ? WHERE id = ?", at, id)
	return err
}

// deleteGraph removes the graph; its snapshots and its journal go with it (ON DELETE CASCADE).
func deleteGraph(ctx context.Context, q store.Queryer, id string) error {
	_, err := q.ExecContext(ctx, "DELETE FROM graphs WHERE id = ?", id)
	return err
}

func snapshotBody(ctx context.Context, q store.Queryer, id string, rev int64) (string, error) {
	var body string
	err := q.QueryRowContext(ctx, "SELECT body FROM snapshots WHERE graph_id = ? AND rev = ?", id, rev).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) { // deleted or replaced meanwhile
		return "", ErrNotFound
	}
	return body, err
}

func insertSnapshot(ctx context.Context, q store.Queryer, id string, rev int64, body []byte, at string) error {
	_, err := q.ExecContext(ctx, "INSERT INTO snapshots (graph_id, rev, body, created_at) VALUES (?, ?, ?, ?)",
		id, rev, string(body), at)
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

// listedGraph is one graph of the list: its row, its owner and the body of its current snapshot.
type listedGraph struct {
	meta metadata
	body string
}

// listGraphs returns every graph with its current snapshot, the newest change first.
func listGraphs(ctx context.Context, q store.Queryer) ([]listedGraph, error) {
	rows, err := q.QueryContext(ctx, `SELECT g.id, g.created_at, g.rev, g.updated_at, g.owner_synced_at, g.last_seq,
		u.id, u.login, u.name, s.body FROM graphs g JOIN users u ON u.id = g.owner_id
		JOIN snapshots s ON s.graph_id = g.id AND s.rev = g.rev ORDER BY g.updated_at DESC, g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listedGraph
	for rows.Next() {
		var l listedGraph
		var name, synced sql.NullString
		if err := rows.Scan(&l.meta.ID, &l.meta.CreatedAt, &l.meta.Rev, &l.meta.UpdatedAt, &synced, &l.meta.LastSeq,
			&l.meta.Owner.ID, &l.meta.Owner.Login, &name, &l.body); err != nil {
			return nil, err
		}
		if name.Valid && name.String != "" {
			l.meta.Owner.Name = &name.String
		}
		if synced.Valid {
			l.meta.OwnerSyncedAt = &synced.String
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
