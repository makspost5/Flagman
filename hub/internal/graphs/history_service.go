package graphs

// The history of items: written with each snapshot the owner stores, read by anyone signed in.

import (
	"context"
	"database/sql"
)

// recordChanges writes a change for every item whose status or stage differs between the
// stored snapshot old and cur, stored as rev. A change is the author's of the newest open
// move of its item that asked for it (see movedBy), and the owner's otherwise.
func recordChanges(ctx context.Context, tx *sql.Tx, graphID, ownerID string, old, cur []byte, rev int64, at string) error {
	before, _, err := placesOf(old)
	if err != nil {
		return err
	}
	after, _, err := placesOf(cur)
	if err != nil {
		return err
	}
	for _, d := range itemChanges(before, after) {
		m, found, err := creditedMove(ctx, tx, graphID, d, rev)
		if err != nil {
			return err
		}
		by, seq := ownerID, (*int64)(nil)
		if found {
			by, seq = m.authorID, &m.seq
		}
		if err := insertChange(ctx, tx, graphID, d, rev, at, by, seq); err != nil {
			return err
		}
	}
	return nil
}

// creditedMove returns the newest open move of d's item that asked for change d, stored as rev.
func creditedMove(ctx context.Context, tx *sql.Tx, graphID string, d diff, rev int64) (openMove, bool, error) {
	if d.from == nil || d.to == nil {
		return openMove{}, false, nil
	}
	last, err := lastChangeRev(ctx, tx, graphID, d.item)
	if err != nil {
		return openMove{}, false, err
	}
	moves, err := openMoves(ctx, tx, graphID, d.item, last)
	if err != nil {
		return openMove{}, false, err
	}
	for _, m := range moves {
		if movedBy(m.move, d, rev, last) {
			return m, true, nil
		}
	}
	return openMove{}, false, nil
}

type historyAnswer struct {
	Changes []change `json:"changes"`
	More    bool     `json:"more"`
}

// history returns at most limit changes of item of graph id, the newest first.
func (s *Service) history(ctx context.Context, id, item string, limit int) (historyAnswer, error) {
	list, err := listChanges(ctx, s.db, id, item, limit+1)
	if err != nil {
		return historyAnswer{}, err
	}
	if len(list) > limit {
		return historyAnswer{Changes: list[:limit], More: true}, nil
	}
	return historyAnswer{Changes: list}, nil
}
