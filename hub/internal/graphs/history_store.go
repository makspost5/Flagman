package graphs

// All the SQL of the history of items.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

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

// lastOpenMove returns the newest move of item that is not hidden and that no change has
// taken yet; found is false when there is none.
func lastOpenMove(ctx context.Context, q store.Queryer, graphID, item string) (openMove, bool, error) {
	var m openMove
	var move string
	err := q.QueryRowContext(ctx, `SELECT e.seq, e.author_id, e.move FROM entries e
		WHERE e.graph_id = ? AND e.item = ? AND e.kind = ? AND e.hidden = 0 AND e.move IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM item_changes c WHERE c.graph_id = e.graph_id AND c.move_seq = e.seq)
		ORDER BY e.seq DESC LIMIT 1`, graphID, item, kindMove).Scan(&m.seq, &m.authorID, &move)
	if errors.Is(err, sql.ErrNoRows) {
		return openMove{}, false, nil
	}
	if err != nil {
		return openMove{}, false, err
	}
	if err := json.Unmarshal([]byte(move), &m.move); err != nil {
		return openMove{}, false, err
	}
	return m, true, nil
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
