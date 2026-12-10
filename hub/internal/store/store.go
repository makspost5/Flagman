// Package store owns the hub's SQLite database: opening it in WAL mode and applying the
// schema migrations that are built into the binary.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite" // pure Go driver, registered as "sqlite"; no CGO
	sqlite3 "modernc.org/sqlite/lib"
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
	// Path is the database file.
	Path string
	// Schema is the schema version after Open; Applied is how many migrations Open ran.
	Schema, Applied int
	// Warnings are problems Open worked around; the caller logs them.
	Warnings []string
}

// Open opens (creating if needed) the database in dataDir and brings its schema up to date.
// It refuses a database whose schema is newer than this binary knows.
func Open(ctx context.Context, dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("data directory: %w", err)
	}
	path := filepath.Join(dataDir, FileName)
	warnings, err := restrictFiles(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, err
	}

	// Two hubs starting on one new database race to switch it to WAL; the loser gets
	// SQLITE_BUSY at once (busy_timeout does not cover that step). Retry a few times.
	var applied int
	for attempt := 1; ; attempt++ {
		err = db.PingContext(ctx)
		if err == nil {
			var n int
			n, err = Migrate(ctx, db, Migrations)
			applied += n
		}
		if err == nil || !isBusy(err) || attempt == 10 {
			break
		}
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-time.After(time.Duration(attempt) * 50 * time.Millisecond):
			continue
		}
		break
	}
	if err != nil {
		db.Close()
		if isAccess(err) {
			return nil, fmt.Errorf("open database %s: %w%s", path, err, writableHint)
		}
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	version, err := Version(ctx, db)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{DB: db, Path: path, Schema: version, Applied: applied, Warnings: warnings}, nil
}

const writableHint = " (is the directory writable by the user the hub runs as? In the image that is uid 65532)"

// restrictFiles keeps the database away from other users. A new database file is created
// with mode 0600, and SQLite gives the -wal and -shm files the mode of the database file, so
// that covers all three. Files with group or other bits, or without owner read and write
// (left by an older hub, a restore or a first run as another user), are set to 0600; when the
// hub may not change the mode but can still write the file, it says so in a warning and
// starts.
//
// Every existing file must also open for writing. SQLite would otherwise fall back to
// read-only without a word, and the hub would start and then fail on its first write.
func restrictFiles(path string) ([]string, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	switch {
	case err == nil:
		f.Close()
	case !errors.Is(err, fs.ErrExist):
		return nil, fmt.Errorf("create database %s: %w%s", path, err, writableHint)
	}
	var warnings []string
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("database file: %w%s", err, writableHint)
		}
		// Windows has no group or other bits (the directory's ACL applies) but does have
		// read-only files, which chmod 600 makes writable.
		mode := fi.Mode().Perm()
		if mode&0o600 != 0o600 || (runtime.GOOS != "windows" && mode&0o077 != 0) {
			if err := os.Chmod(p, 0o600); err != nil {
				warnings = append(warnings, fmt.Sprintf("database file has mode %o and the hub cannot "+
					"change it to 600: %v", mode, err))
			} else {
				mode = 0o600
			}
		}
		w, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			return nil, fmt.Errorf("database file is not writable: %w (mode %o; the hub's user must "+
				"own it or be allowed to write it, and the volume must not be read-only; in the image "+
				"the user is uid 65532)", err, mode)
		}
		w.Close()
	}
	return warnings, nil
}

// isAccess reports errors that mean the hub may not open or write the database files.
func isAccess(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqlite3.SQLITE_CANTOPEN, sqlite3.SQLITE_READONLY, sqlite3.SQLITE_PERM:
			return true
		}
	}
	return errors.Is(err, fs.ErrPermission)
}

func isBusy(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_BUSY
}

// Close closes the database.
func (s *Store) Close() error { return s.DB.Close() }

// Size is the bytes the database takes on disk: the database file and its write-ahead log.
func (s *Store) Size() (int64, error) {
	var total int64
	for _, p := range []string{s.Path, s.Path + "-wal"} {
		fi, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) && p != s.Path {
			continue
		}
		if err != nil {
			return 0, err
		}
		total += fi.Size()
	}
	return total, nil
}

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
//
// The path is percent-encoded where SQLite's URI syntax needs it, so a data directory with
// %, ? or # in its name is used as is instead of being cut at that character.
func dsn(path string) string {
	q := url.Values{}
	for _, p := range []string{
		"journal_mode(WAL)",
		"busy_timeout(5000)",
		"foreign_keys(ON)",
		"synchronous(NORMAL)",
		"temp_store(MEMORY)",
		// Deleted and replaced content is overwritten with zeros, so the text of a hidden
		// entry does not stay in free pages of the file (protocol "Hiding").
		"secure_delete(ON)",
	} {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	return fileURI(path) + "?" + q.Encode()
}

// fileURI is path as an SQLite file: URI, without a query.
func fileURI(path string) string {
	p := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(filepath.ToSlash(path))
	if strings.HasPrefix(p, "//") {
		// a Windows UNC path: keep //server out of the URI authority, which must be empty
		p = "//" + p
	}
	return "file:" + p
}

// Migrate applies pending migrations from dir and returns how many it applied. Files are
// named NNNN_name.sql and numbered from 1 without gaps; the schema version is kept in PRAGMA
// user_version. Each migration runs in its own write transaction together with the version
// bump, so a failed one leaves the database at the previous version, and a hub that lost the
// race to another one starting on the same database skips what the other already applied.
func Migrate(ctx context.Context, db *sql.DB, dir fs.FS) (int, error) {
	list, err := listMigrations(dir)
	if err != nil {
		return 0, err
	}
	current, err := Version(ctx, db)
	if err != nil {
		return 0, err
	}
	if current > len(list) {
		return 0, fmt.Errorf("database schema version %d is newer than this flagman-hub knows (%d); "+
			"run the newer flagman-hub or restore a backup made for this version", current, len(list))
	}
	applied := 0
	for i := current; i < len(list); i++ {
		body, err := fs.ReadFile(dir, list[i])
		if err != nil {
			return applied, err
		}
		done, err := apply(ctx, db, i+1, string(body))
		if err != nil {
			return applied, fmt.Errorf("migration %s: %w", list[i], err)
		}
		if done {
			applied++
		}
	}
	return applied, nil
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

// apply runs one migration. The transaction takes the write lock at BEGIN (_txlock=immediate),
// so the version read inside it is final: if another hub got there first, skip.
func apply(ctx context.Context, db *sql.DB, version int, body string) (applied bool, err error) {
	err = InTx(ctx, db, func(tx *sql.Tx) error {
		var current int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
			return err
		}
		if current >= version {
			return nil
		}
		if _, err := tx.ExecContext(ctx, body); err != nil {
			return err
		}
		// PRAGMA does not take parameters; version is an int we produced.
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(version)); err != nil {
			return err
		}
		applied = true
		return nil
	})
	return applied && err == nil, err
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
