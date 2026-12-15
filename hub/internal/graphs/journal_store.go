package graphs

// All the SQL of the journal.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/makspost5/Flagman/hub/internal/store"
)

// entry is a journal entry as the protocol sends it ("Entry").
type entry struct {
	Seq       int64      `json:"seq"`
	Item      *string    `json:"item"`
	Kind      string     `json:"kind"`
	Body      *string    `json:"body"`
	ReplyTo   *int64     `json:"reply_to"`
	Author    userObject `json:"author"`
	Via       string     `json:"via"`
	CreatedAt string     `json:"created_at"`
	Hidden    bool       `json:"hidden"`
	Move      *moveInfo  `json:"move"`
}

const entryColumns = `e.seq, e.item, e.kind, e.body, e.reply_to, u.id, u.login, u.name, e.via, e.created_at, e.hidden,
	e.move FROM entries e JOIN users u ON u.id = e.author_id`

func scanEntry(row interface{ Scan(...any) error }) (entry, error) {
	var e entry
	var item, body, name, move sql.NullString
	var reply sql.NullInt64
	err := row.Scan(&e.Seq, &item, &e.Kind, &body, &reply, &e.Author.ID, &e.Author.Login, &name, &e.Via,
		&e.CreatedAt, &e.Hidden, &move)
	if err != nil {
		return entry{}, err
	}
	if move.Valid {
		e.Move = &moveInfo{}
		if err := json.Unmarshal([]byte(move.String), e.Move); err != nil {
			return entry{}, err
		}
	}
	if item.Valid {
		e.Item = &item.String
	}
	if body.Valid {
		e.Body = &body.String
	}
	if reply.Valid {
		e.ReplyTo = &reply.Int64
	}
	if name.Valid && name.String != "" {
		e.Author.Name = &name.String
	}
	return e, nil
}

// loadEntry returns entry seq of the graph, or ErrNoEntry.
func loadEntry(ctx context.Context, q store.Queryer, graphID string, seq int64) (entry, error) {
	e, err := scanEntry(q.QueryRowContext(ctx, "SELECT "+entryColumns+" WHERE e.graph_id = ? AND e.seq = ?", graphID, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return entry{}, ErrNoEntry
	}
	return e, err
}

// listEntries returns at most limit entries after seq since, oldest first; limit < 0 is all.
func listEntries(ctx context.Context, q store.Queryer, graphID string, since int64, limit int) ([]entry, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+entryColumns+" WHERE e.graph_id = ? AND e.seq > ? ORDER BY e.seq LIMIT ?",
		graphID, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []entry{}
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// newEntry is a row to append; the hub sets seq.
type newEntry struct {
	item     *string
	kind     string
	body     *string
	replyTo  *int64
	authorID string
	via      string
	at       string
	move     *moveInfo // a move's change; nil in other kinds
}

// appendEntry adds e as entry seq and moves the graph's last_seq to it.
func appendEntry(ctx context.Context, q store.Queryer, graphID string, seq int64, e newEntry) error {
	var move *string
	if e.move != nil {
		b, err := json.Marshal(e.move)
		if err != nil {
			return err
		}
		m := string(b)
		move = &m
	}
	_, err := q.ExecContext(ctx, `INSERT INTO entries (graph_id, seq, item, kind, body, reply_to, author_id, via, created_at, move)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, graphID, seq, e.item, e.kind, e.body, e.replyTo, e.authorID, e.via, e.at, move)
	if err != nil {
		return err
	}
	if e.kind != "hide" {
		if _, err = q.ExecContext(ctx, "UPDATE graph_catalog SET notes=notes+1 WHERE graph_id=?", graphID); err != nil {
			return err
		}
	}
	_, err = q.ExecContext(ctx, "UPDATE graphs SET last_seq = ? WHERE id = ?", seq, graphID)
	return err
}

// setHidden drops the body of an entry and marks it hidden.
func setHidden(ctx context.Context, q store.Queryer, graphID string, seq int64) error {
	_, err := q.ExecContext(ctx, "UPDATE entries SET body = NULL, hidden = 1 WHERE graph_id = ? AND seq = ?", graphID, seq)
	return err
}

// hideRecord returns the first hide record of entry seq.
func hideRecord(ctx context.Context, q store.Queryer, graphID string, seq int64) (entry, error) {
	e, err := scanEntry(q.QueryRowContext(ctx, "SELECT "+entryColumns+
		" WHERE e.graph_id = ? AND e.kind = ? AND e.reply_to = ? ORDER BY e.seq LIMIT 1", graphID, kindHide, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return entry{}, errors.New("a hidden entry without its hide record")
	}
	return e, err
}
