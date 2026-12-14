package graphs

// All the SQL of the history of items.

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/makspost5/Flagman/hub/internal/store"
)

// change is one change of an item, as GET history sends it.
type change struct {
	Rev     int64      `json:"rev"`
	At      string     `json:"at"`
	From    *place     `json:"from"`
	To      *place     `json:"to"`
	By      userObject `json:"by"`
	MoveSeq *int64     `json:"move_seq"`
}

// itemChange is a change with its item, as the export lists them.
type itemChange struct {
	Item string `json:"item"`
	change
}

// openMove is a move no change has taken yet.
type openMove struct {
	seq      int64
	authorID string
	move     moveInfo
}

// The moves of an item that can still be open: not hidden, taken by no change, and checked
// against a snapshot no older than the item's newest change (the second ?), the newest
// first. kind is a literal, so that the partial index entries_moves serves the query.
const openMovesQuery = `SELECT e.seq, e.author_id, e.move FROM entries e
	WHERE e.graph_id = ? AND e.item = ? AND e.kind = 'move' AND e.hidden = 0 AND e.move IS NOT NULL
	AND json_extract(e.move, '$.rev') >= ?
	AND NOT EXISTS (SELECT 1 FROM item_changes c WHERE c.graph_id = e.graph_id AND c.move_seq = e.seq)
	ORDER BY e.seq DESC`

// openMoves returns the moves of item that are not hidden, that no change has taken yet and
// that were checked against a snapshot of rev lastChange or later, the newest first.
func openMoves(ctx context.Context, q store.Queryer, graphID, item string, lastChange int64) ([]openMove, error) {
	rows, err := q.QueryContext(ctx, openMovesQuery, graphID, item, lastChange)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []openMove
	for rows.Next() {
		var m openMove
		var move string
		if err := rows.Scan(&m.seq, &m.authorID, &move); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(move), &m.move); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// historyFrom returns the rev from which the history of graph id is complete.
func historyFrom(ctx context.Context, q store.Queryer, graphID string) (int64, error) {
	var rev int64
	err := q.QueryRowContext(ctx, "SELECT history_from FROM graphs WHERE id = ?", graphID).Scan(&rev)
	return rev, err
}

// lastChangeRev returns the rev of the newest change of item, 0 when it has none.
func lastChangeRev(ctx context.Context, q store.Queryer, graphID, item string) (int64, error) {
	var rev int64
	err := q.QueryRowContext(ctx, "SELECT COALESCE(MAX(rev), 0) FROM item_changes WHERE graph_id = ? AND item = ?",
		graphID, item).Scan(&rev)
	return rev, err
}

// moveState is where the newest move of an item stands, as GET snapshot sends it.
type moveState struct {
	Seq      int64  `json:"seq"`
	Open     bool   `json:"open"`
	TakenRev *int64 `json:"taken_rev"`
}

// The newest move of each item that is not hidden, with the rev of the change that took it
// and the rev of the item's newest change: one pass over the graph's moves (index
// entries_moves), then two lookups by index for each item.
const moveStatesQuery = `SELECT m.item, m.seq, m.move,
	(SELECT c.rev FROM item_changes c WHERE c.graph_id = m.graph_id AND c.move_seq = m.seq),
	(SELECT COALESCE(MAX(c.rev), 0) FROM item_changes c WHERE c.graph_id = m.graph_id AND c.item = m.item)
	FROM (SELECT e.graph_id, e.item, e.seq, e.move,
		row_number() OVER (PARTITION BY e.item ORDER BY e.seq DESC) AS n
		FROM entries e WHERE e.graph_id = ? AND e.kind = 'move' AND e.hidden = 0 AND e.move IS NOT NULL) m
	WHERE m.n = 1`

// moveStates returns, for every item with a move that is not hidden, where its newest such
// move stands.
func moveStates(ctx context.Context, q store.Queryer, graphID string) (map[string]moveState, error) {
	rows, err := q.QueryContext(ctx, moveStatesQuery, graphID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]moveState{}
	for rows.Next() {
		var item, move string
		var st moveState
		var taken sql.NullInt64
		var last int64
		if err := rows.Scan(&item, &st.Seq, &move, &taken, &last); err != nil {
			return nil, err
		}
		var m moveInfo
		if err := json.Unmarshal([]byte(move), &m); err != nil {
			return nil, err
		}
		if taken.Valid {
			st.TakenRev = &taken.Int64
		}
		st.Open = moveOpen(m, taken.Valid, last)
		out[item] = st
	}
	return out, rows.Err()
}

// insertChange records d as a change of snapshot rev, by person byID, taken from move moveSeq.
func insertChange(ctx context.Context, q store.Queryer, graphID string, d diff, rev int64, at, byID string, moveSeq *int64) error {
	var fromStatus, toStatus *string
	var fromStage, toStage *int64
	if d.from != nil {
		fromStatus, fromStage = &d.from.Status, &d.from.Stage
	}
	if d.to != nil {
		toStatus, toStage = &d.to.Status, &d.to.Stage
	}
	_, err := q.ExecContext(ctx, `INSERT INTO item_changes
		(graph_id, item, rev, at, from_status, from_stage, to_status, to_stage, by_id, move_seq)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, graphID, d.item, rev, at, fromStatus, fromStage, toStatus, toStage,
		byID, moveSeq)
	return err
}

const changeColumns = `c.item, c.rev, c.at, c.from_status, c.from_stage, c.to_status, c.to_stage, u.id, u.login, u.name,
	c.move_seq FROM item_changes c JOIN users u ON u.id = c.by_id`

func scanChange(row interface{ Scan(...any) error }) (itemChange, error) {
	var c itemChange
	var fromStatus, toStatus, name sql.NullString
	var fromStage, toStage, moveSeq sql.NullInt64
	err := row.Scan(&c.Item, &c.Rev, &c.At, &fromStatus, &fromStage, &toStatus, &toStage, &c.By.ID, &c.By.Login,
		&name, &moveSeq)
	if err != nil {
		return itemChange{}, err
	}
	if fromStatus.Valid {
		c.From = &place{Status: fromStatus.String, Stage: fromStage.Int64}
	}
	if toStatus.Valid {
		c.To = &place{Status: toStatus.String, Stage: toStage.Int64}
	}
	if name.Valid && name.String != "" {
		c.By.Name = &name.String
	}
	if moveSeq.Valid {
		c.MoveSeq = &moveSeq.Int64
	}
	return c, nil
}

func queryChanges(ctx context.Context, q store.Queryer, query string, args ...any) ([]itemChange, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+changeColumns+" "+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []itemChange{}
	for rows.Next() {
		c, err := scanChange(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// listChanges returns at most limit changes of item, the newest first.
func listChanges(ctx context.Context, q store.Queryer, graphID, item string, limit int) ([]change, error) {
	list, err := queryChanges(ctx, q, "WHERE c.graph_id = ? AND c.item = ? ORDER BY c.rev DESC LIMIT ?", graphID, item, limit)
	if err != nil {
		return nil, err
	}
	out := make([]change, len(list))
	for i, c := range list {
		out[i] = c.change
	}
	return out, nil
}

// allChanges returns every change of the graph, the oldest first.
func allChanges(ctx context.Context, q store.Queryer, graphID string) ([]itemChange, error) {
	return queryChanges(ctx, q, "WHERE c.graph_id = ? ORDER BY c.rev, c.item", graphID)
}
