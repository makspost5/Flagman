package store

import (
	"context"
	"database/sql"
)

// Queryer runs SQL on the database or inside a transaction: *sql.DB and *sql.Tx both
// fit, so one store function serves both.
type Queryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// InTx runs fn in one transaction and commits it if fn returns nil. The database is opened
// with _txlock=immediate, so the transaction holds the write lock from its start: what fn
// reads cannot change before it writes.
func InTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
