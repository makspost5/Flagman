package store

import (
	"context"
	"database/sql"
	"time"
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

// TimeLayout is how times are kept in the database and sent in the protocol: UTC with
// milliseconds, so the text sorts in time order.
const TimeLayout = "2006-01-02T15:04:05.000Z"

// Stamp formats t in TimeLayout.
func Stamp(t time.Time) string { return t.UTC().Format(TimeLayout) }

// ParseStamp reads a time written by Stamp; a bad value gives the zero time.
func ParseStamp(s string) time.Time {
	t, _ := time.Parse(TimeLayout, s)
	return t
}
