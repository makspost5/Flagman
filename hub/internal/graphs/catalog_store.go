package graphs

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/makspost5/Flagman/hub/internal/store"
)

// A successful snapshot and its summary commit together. The journal owns notes.
func saveCard(ctx context.Context, q store.Queryer, id string, sum summary) error {
	drawing, err := json.Marshal(sum.preview)
	if err != nil {
		return err
	}
	var search string
	if sum.key != nil {
		search = *sum.key
	}
	if sum.title != nil {
		search += " " + *sum.title
	}
	_, err = q.ExecContext(ctx, `INSERT INTO graph_catalog(graph_id, task_key, title, search, total, done, waiting, drawing)
    VALUES(?, ?, ?, ?, ?, ?, ?, ?)
    ON CONFLICT(graph_id) DO UPDATE SET task_key=excluded.task_key, title=excluded.title,
      search=excluded.search, total=excluded.total, done=excluded.done,
      waiting=excluded.waiting, drawing=excluded.drawing`,
		id, sum.key, sum.title, strings.ToLower(search), sum.total, sum.done, sum.waiting, string(drawing))
	if err != nil {
		return err
	}
	// The catalog indexes need the completion flag on the same row as the
	// owner and update time. Only write it on transitions (including backfill).
	done := sum.total > 0 && sum.done == sum.total
	_, err = q.ExecContext(ctx, "UPDATE graphs SET completed=? WHERE id=? AND completed<>?", done, id, done)
	return err
}

func missingCards(ctx context.Context, q store.Queryer) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM graphs g WHERE NOT EXISTS
    (SELECT 1 FROM graph_catalog c WHERE c.graph_id=g.id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func currentBody(ctx context.Context, q store.Queryer, id string) (string, error) {
	return readBody(q.QueryRowContext(ctx, `SELECT s.body,s.packed FROM graphs g JOIN snapshots s ON s.graph_id=g.id AND s.rev=g.rev WHERE g.id=?`, id))
}

func countExistingNotes(ctx context.Context, q store.Queryer, id string) error {
	_, err := q.ExecContext(ctx, `UPDATE graph_catalog SET notes=(SELECT COUNT(*) FROM entries WHERE graph_id=? AND kind<>'hide') WHERE graph_id=?`, id, id)
	return err
}

// Use a literal predicate to match the partial indexes on unfinished graphs.
func (o listOptions) completionFilter() string {
	if o.hideDone {
		return " AND completed=0"
	}
	return ""
}

// SQLite's built-in lower() only handles ASCII. Match names in Go so search
// also works for Cyrillic, without storing a stale copy of the user's profile.
func matchingOwners(ctx context.Context, q store.Queryer, query string, opts listOptions) (string, error) {
	rows, err := q.QueryContext(ctx, `SELECT id,login,coalesce(name,'') FROM users WHERE id IN (SELECT DISTINCT owner_id FROM graphs WHERE archived=?`+opts.completionFilter()+`)`, opts.archived)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id, login, name string
		if err := rows.Scan(&id, &login, &name); err != nil {
			return "", err
		}
		if strings.Contains(strings.ToLower(name+" @"+login), query) {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	b, err := json.Marshal(ids)
	return string(b), err
}

func catalogCounts(ctx context.Context, q store.Queryer, user string, opts listOptions) (*filterCounts, error) {
	var c filterCounts
	filter := opts.completionFilter()
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM graphs WHERE archived=?`+filter+`),
    (SELECT COUNT(*) FROM graphs WHERE archived=? AND owner_id=?`+filter+`),
    (SELECT COUNT(*) FROM graphs WHERE archived=? AND waits <> '{}')`, opts.archived, opts.archived, user, opts.archived).Scan(&c.All, &c.Mine, &c.Waiting)
	return &c, err
}

// List queries never join snapshots or journal entries. Read one extra row to
// decide whether the page needs a Show more button.
func listGraphs(ctx context.Context, q store.Queryer, user string, opts listOptions) ([]listEntry, error) {
	stmt := `SELECT g.id, g.created_at, g.rev, g.updated_at, g.owner_synced_at, g.last_seq,
    u.id, u.login, NULLIF(u.name,''), c.task_key, c.title, c.total, c.done, c.waiting,
    CASE WHEN ? THEN c.drawing ELSE '' END, c.notes
    FROM graphs g JOIN users u ON u.id=g.owner_id JOIN graph_catalog c ON c.graph_id=g.id WHERE g.archived=?` + opts.completionFilter()
	args := []any{opts.preview, opts.archived}
	switch opts.scope {
	case "mine":
		stmt += " AND g.owner_id=?"
		args = append(args, user)
	case "waiting":
		stmt += " AND g.waits <> '{}'"
	}
	if opts.query != "" {
		owners, err := matchingOwners(ctx, q, opts.query, opts)
		if err != nil {
			return nil, err
		}
		stmt += " AND (instr(c.search,?)>0 OR g.owner_id IN (SELECT value FROM json_each(?)))"
		args = append(args, opts.query, owners)
	}
	stmt += " ORDER BY g.updated_at DESC, g.id"
	if opts.preview {
		stmt += " LIMIT ? OFFSET ?"
		args = append(args, opts.limit+1, opts.offset)
	}
	rows, err := q.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []listEntry{}
	for rows.Next() {
		var g listEntry
		g.Archived = opts.archived
		var drawing string
		var notes int64
		if err := rows.Scan(&g.ID, &g.CreatedAt, &g.Rev, &g.UpdatedAt, &g.OwnerSyncedAt, &g.LastSeq,
			&g.Owner.ID, &g.Owner.Login, &g.Owner.Name, &g.Key, &g.Title, &g.Items.Total, &g.Items.Done, &g.Items.Waiting,
			&drawing, &notes); err != nil {
			return nil, err
		}
		if opts.preview && len(out) < opts.limit {
			var card preview
			if err := json.Unmarshal([]byte(drawing), &card); err != nil {
				return nil, err
			}
			card.Notes = notes
			g.Preview = &card
		}
		out = append(out, g)
	}
	return out, rows.Err()
}
