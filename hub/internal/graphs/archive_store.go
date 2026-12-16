package graphs

import (
	"context"
	"database/sql"
	"errors"

	"github.com/makspost5/Flagman/hub/internal/store"
)

func markArchived(ctx context.Context, q store.Queryer, id string, archived bool) error {
	_, err := q.ExecContext(ctx, "UPDATE graphs SET archived=? WHERE id=?", archived, id)
	return err
}

// Snapshot revisions are immutable. Read and compress outside the write lock,
// then swap representations in one short statement per revision. An interrupted
// pass leaves every revision readable and the next attempt skips packed rows.
func packHistory(ctx context.Context, db *sql.DB, id string, latest int64) error {
	p := newPacker()
	var rev int64
	for rev < latest {
		var body []byte
		err := db.QueryRowContext(ctx, `SELECT rev,body FROM snapshots
			WHERE graph_id=? AND rev>? AND rev<=? AND packed IS NULL ORDER BY rev LIMIT 1`, id, rev, latest).Scan(&rev, &body)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		packed := p.pack(body)
		if packed == nil {
			continue
		}
		if _, err := db.ExecContext(ctx, `UPDATE snapshots SET body='',packed=?
			WHERE graph_id=? AND rev=? AND packed IS NULL`, packed, id, rev); err != nil {
			return err
		}
	}
	return nil
}
