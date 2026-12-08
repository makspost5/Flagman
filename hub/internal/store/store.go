// Package store owns the hub's SQLite database: opening it in WAL mode and applying the
// schema migrations that are built into the binary.
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	_ "modernc.org/sqlite" // pure Go driver, registered as "sqlite"; no CGO
)

// FileName is the database file inside the data directory.
const FileName = "hub.db"

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations are the schema migrations built into this binary.
var Migrations fs.FS = mustSub(migrationFiles, "migrations")

// Store is an open hub database.
type Store struct {
	DB *sql.DB
}

// Open opens (creating if needed) the database in dataDir and brings its schema up to date.
// It refuses a database whose schema is newer than this binary knows.
func Open(ctx context.Context, dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("data directory: %w", err)
	}
	db, err := sql.Open("sqlite", dsn(filepath.Join(dataDir, FileName)))
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := Migrate(ctx, db, Migrations); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{DB: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.DB.Close() }

// Ping checks that the database answers a query.
func (s *Store) Ping(ctx context.Context) error {
	var one int
	return s.DB.QueryRowContext(ctx, "SELECT 1").Scan(&one)
}

// dsn builds the connection string. Pragmas are set per connection by the driver, so every
// connection in the pool gets them:
//   - WAL lets readers work while one writer writes;
//   - busy_timeout makes a second writer wait instead of failing at once;
//   - temp_store=MEMORY keeps temporary tables off disk (the container root is read-only).
//
// _txlock=immediate takes the write lock at BEGIN, so two write transactions never both
// read and then fail to upgrade their lock.
func dsn(path string) string {
	q := url.Values{}
	for _, p := range []string{
		"journal_mode(WAL)",
		"busy_timeout(5000)",
		"foreign_keys(ON)",
		"synchronous(NORMAL)",
		"temp_store(MEMORY)",
	} {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	return "file:" + filepath.ToSlash(path) + "?" + q.Encode()
}

// Migrate applies pending migrations from dir. Files are named NNNN_name.sql and numbered
// from 1 without gaps; the schema version is kept in PRAGMA user_version. Each migration runs
// in its own transaction together with the version bump, so a failed one leaves the database
// at the previous version.
func Migrate(ctx context.Context, db *sql.DB, dir fs.FS) error {
	list, err := listMigrations(dir)
	if err != nil {
		return err
	}
	current, err := Version(ctx, db)
	if err != nil {
		return err
	}
	if current > len(list) {
		return fmt.Errorf("database schema version %d is newer than this flagman-hub knows (%d); "+
			"run the newer flagman-hub or restore a backup made for this version", current, len(list))
	}
	for i := current; i < len(list); i++ {
		body, err := fs.ReadFile(dir, list[i])
		if err != nil {
			return err
		}
		if err := apply(ctx, db, i+1, string(body)); err != nil {
			return fmt.Errorf("migration %s: %w", list[i], err)
		}
	}
	return nil
}

// Latest is the schema version this binary migrates to.
func Latest() int {
	list, err := listMigrations(Migrations)
	if err != nil {
		panic(err)
	}
	return len(list)
}

// Version returns the schema version of the database.
func Version(ctx context.Context, db *sql.DB) (int, error) {
	var v int
	err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v)
	return v, err
}

func apply(ctx context.Context, db *sql.DB, version int, body string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, body); err != nil {
		return err
	}
	// PRAGMA does not take parameters; version is an int we produced.
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(version)); err != nil {
		return err
	}
	return tx.Commit()
}

func listMigrations(dir fs.FS) ([]string, error) {
	names, err := fs.Glob(dir, "*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	for i, name := range names {
		num, _, ok := strings.Cut(name, "_")
		n, err := strconv.Atoi(num)
		if !ok || err != nil || n != i+1 {
			return nil, fmt.Errorf("migration %s: expected number %04d", name, i+1)
		}
	}
	return names, nil
}

func mustSub(f fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(f, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
