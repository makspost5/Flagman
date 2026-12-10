package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"
)

// Audit is the hub's audit log. A record is a row of the audit table and a JSON line on
// stdout ("msg": "audit"), for whoever collects the hub's logs. Both features write to it,
// so it lives here with the database.
type Audit struct {
	db  *sql.DB
	log *slog.Logger
	now func() time.Time
}

// NewAudit returns the audit log on db; log is the hub's stdout logger.
func NewAudit(db *sql.DB, log *slog.Logger, now func() time.Time) *Audit {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if now == nil {
		now = time.Now
	}
	return &Audit{db: db, log: log, now: now}
}

// AuditRecord is one audited action.
type AuditRecord struct {
	Event string
	// Attrs are key and value pairs, as for slog: what was done, by whom, to what. They go
	// to stdout and to the table. "user" and "graph" also fill their own columns.
	Attrs []any
	// Private is kept in the table only and never logged: the text of a hidden entry.
	Private map[string]string
}

// Add stores r inside the caller's transaction, so the record and the action commit
// together. The caller calls Emit once the transaction has committed.
func (a *Audit) Add(ctx context.Context, q Queryer, r AuditRecord) error {
	details := map[string]any{}
	for i := 0; i+1 < len(r.Attrs); i += 2 {
		details[fmt.Sprint(r.Attrs[i])] = r.Attrs[i+1]
	}
	d, err := json.Marshal(details)
	if err != nil {
		return err
	}
	var private any
	if len(r.Private) > 0 {
		p, err := json.Marshal(r.Private)
		if err != nil {
			return err
		}
		private = string(p)
	}
	_, err = q.ExecContext(ctx, `INSERT INTO audit (at, event, user_id, graph_id, details, private)
		VALUES (?, ?, ?, ?, ?, ?)`, Stamp(a.now()), r.Event, column(details["user"]), column(details["graph"]),
		string(d), private)
	return err
}

// Emit writes r to stdout, without its private part.
func (a *Audit) Emit(r AuditRecord) {
	a.log.Info("audit", append([]any{"event", r.Event}, r.Attrs...)...)
}

// Write stores r and writes it to stdout, for an action that has no transaction of its own.
// A record the database refuses is still written to stdout, with the error: the action has
// already happened.
func (a *Audit) Write(ctx context.Context, r AuditRecord) {
	// The record is kept even when the request that caused it was cancelled.
	if err := a.Add(context.WithoutCancel(ctx), a.db, r); err != nil {
		a.log.Error("audit: store record", "event", r.Event, "err", err)
	}
	a.Emit(r)
}

func column(v any) any {
	if s, ok := v.(string); ok && s != "" {
		return s
	}
	return nil
}
