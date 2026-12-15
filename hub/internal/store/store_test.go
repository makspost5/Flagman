package store

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

func openRaw(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dsn(filepath.Join(dir, FileName)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func pragma(t *testing.T, db *sql.DB, name string) string {
	t.Helper()
	var v string
	if err := db.QueryRow("PRAGMA " + name).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOpenCreatesAndMigrates(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "nested", "data")
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := os.Stat(filepath.Join(dir, FileName)); err != nil {
		t.Fatalf("database file: %v", err)
	}
	if v, _ := Version(ctx, s.DB); v != Latest() || v < 1 || s.Schema != v || s.Applied != v {
		t.Fatalf("schema version %d, latest %d, store %d/%d", v, Latest(), s.Schema, s.Applied)
	}
	if got := pragma(t, s.DB, "journal_mode"); got != "wal" {
		t.Fatalf("journal_mode = %s", got)
	}
	if got := pragma(t, s.DB, "foreign_keys"); got != "1" {
		t.Fatalf("foreign_keys = %s", got)
	}
	if got := pragma(t, s.DB, "secure_delete"); got != "1" {
		t.Fatalf("secure_delete = %s", got)
	}
	var created string
	if err := s.DB.QueryRow("SELECT value FROM hub_meta WHERE key = 'created_at'").Scan(&created); err != nil || created == "" {
		t.Fatalf("hub_meta.created_at: %q %v", created, err)
	}
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}

func TestReopenKeepsData(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("INSERT INTO hub_meta (key, value) VALUES ('probe', 'kept')"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(ctx, dir)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer s.Close()
	if s.Applied != 0 {
		t.Fatalf("second open applied %d migrations", s.Applied)
	}
	var v string
	if err := s.DB.QueryRow("SELECT value FROM hub_meta WHERE key = 'probe'").Scan(&v); err != nil || v != "kept" {
		t.Fatalf("data after reopen: %q %v", v, err)
	}
}

func TestRefusesNewerDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db := openRaw(t, dir)
	if _, err := db.Exec("PRAGMA user_version = 999"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	_, err := Open(ctx, dir)
	if err == nil || !strings.Contains(err.Error(), "newer than this flagman-hub") {
		t.Fatalf("error = %v", err)
	}
}

func TestFailedMigrationRollsBack(t *testing.T) {
	ctx := context.Background()
	db := openRaw(t, t.TempDir())
	migrations := fstest.MapFS{
		"0001_ok.sql":     {Data: []byte("CREATE TABLE a (x INTEGER) STRICT;")},
		"0002_broken.sql": {Data: []byte("CREATE TABLE b (x INTEGER) STRICT; INSERT INTO missing VALUES (1);")},
	}
	_, err := Migrate(ctx, db, migrations)
	if err == nil || !strings.Contains(err.Error(), "0002_broken.sql") {
		t.Fatalf("error = %v", err)
	}
	if v, _ := Version(ctx, db); v != 1 {
		t.Fatalf("version after failure = %d, want 1", v)
	}
	var n int
	db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name = 'b'").Scan(&n)
	if n != 0 {
		t.Fatal("table from the failed migration was left behind")
	}

	// fixed migration applies on the next start
	migrations["0002_broken.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE b (x INTEGER) STRICT;")}
	if n, err := Migrate(ctx, db, migrations); err != nil || n != 1 {
		t.Fatalf("applied %d, err %v", n, err)
	}
	if v, _ := Version(ctx, db); v != 2 {
		t.Fatalf("version = %d, want 2", v)
	}
}

// Migration 0006 starts the history of items of every graph at the rev it has then; a
// graph created later starts it at its first rev.
func TestHistoryFromMigration(t *testing.T) {
	ctx := context.Background()
	db := openRaw(t, t.TempDir())
	before := fstest.MapFS{}
	list, err := listMigrations(Migrations)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range list {
		if name >= "0006" {
			continue
		}
		data, err := fs.ReadFile(Migrations, name)
		if err != nil {
			t.Fatal(err)
		}
		before[name] = &fstest.MapFile{Data: data}
	}
	if _, err := Migrate(ctx, db, before); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO users (id, issuer, subject, login, role, created_at, last_seen_at) VALUES ('u1', 'i', 's', 'ivan', 'member', 'x', 'x')",
		"INSERT INTO graphs (id, owner_id, created_at, rev, updated_at) VALUES ('g1', 'u1', 'x', 7, 'x')",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Migrate(ctx, db, Migrations); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO graphs (id, owner_id, created_at, rev, updated_at) VALUES ('g2', 'u1', 'x', 1, 'x')"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int64{"g1": 7, "g2": 1} {
		var got int64
		if err := db.QueryRow("SELECT history_from FROM graphs WHERE id = ?", id).Scan(&got); err != nil || got != want {
			t.Errorf("history_from of %s: %d %v, want %d", id, got, err, want)
		}
	}
}

func TestMigrationNumbering(t *testing.T) {
	gap := fstest.MapFS{
		"0001_a.sql": {Data: []byte("SELECT 1;")},
		"0003_c.sql": {Data: []byte("SELECT 1;")},
	}
	if _, err := listMigrations(gap); err == nil || !strings.Contains(err.Error(), "0003_c.sql") {
		t.Fatalf("gap not caught: %v", err)
	}
	if _, err := listMigrations(Migrations); err != nil {
		t.Fatalf("built-in migrations: %v", err)
	}
}

func TestSpecialCharactersInDataDir(t *testing.T) {
	names := []string{"a#b", "a%41b", "with space"}
	if runtime.GOOS != "windows" {
		names = append(names, "a?b")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, name)
			s, err := Open(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if got := pragma(t, s.DB, "journal_mode"); got != "wal" {
				t.Fatalf("journal_mode = %s: the pragmas were cut off", got)
			}
			if _, err := s.DB.Exec("INSERT INTO hub_meta (key, value) VALUES ('w', 'x')"); err != nil {
				t.Fatal(err)
			}
			// a cut path makes SQLite create its files next to the data directory
			entries, _ := os.ReadDir(parent)
			if len(entries) != 1 || entries[0].Name() != name {
				var list []string
				for _, e := range entries {
					list = append(list, e.Name())
				}
				t.Fatalf("database is not in the data directory; parent holds %v", list)
			}
			if _, err := os.Stat(filepath.Join(dir, FileName+"-wal")); err != nil {
				t.Fatalf("no WAL file in the data directory: %v", err)
			}
		})
	}
}

// Two hubs started on one database (a rolling update, a second replica) must both come up.
func TestConcurrentOpen(t *testing.T) {
	ctx := context.Background()
	for round := 0; round < 10; round++ {
		dir := t.TempDir()
		var wg sync.WaitGroup
		errs := make(chan error, 3)
		for i := 0; i < 3; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s, err := Open(ctx, dir)
				if err == nil {
					s.Close()
				}
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
	}
}

func TestConcurrentMigrate(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	migrations := fstest.MapFS{
		"0001_a.sql": {Data: []byte("CREATE TABLE a (x INTEGER) STRICT;")},
		"0002_b.sql": {Data: []byte("CREATE TABLE b (x INTEGER) STRICT;")},
	}
	// The database exists and is in WAL mode already (the WAL switch race is Open's job):
	// this is a hub update meeting a pending migration.
	if err := openRaw(t, dir).Ping(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	total := make(chan int, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			db := openRaw(t, dir)
			n, err := Migrate(ctx, db, migrations)
			if err != nil {
				t.Error(err)
			}
			total <- n
		}()
	}
	wg.Wait()
	close(total)
	sum := 0
	for n := range total {
		sum += n
	}
	if sum != 2 {
		t.Fatalf("migrations applied %d times in total, want each once (2)", sum)
	}
}

func TestDatabaseFilesOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix file modes")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.DB.Exec("INSERT INTO hub_meta (key, value) VALUES ('w', 'x')"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{FileName, FileName + "-wal", FileName + "-shm"} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if mode := fi.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s mode %o, want 600", name, mode)
		}
	}
}

// A database left with group or other bits (a restore, an older hub) is tightened.
func TestExistingDatabaseIsTightened(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix file modes")
	}
	dir := t.TempDir()
	s, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	db := filepath.Join(dir, FileName)
	if err := os.Chmod(db, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err = Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	fi, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}
	if mode := fi.Mode().Perm(); mode != 0o600 {
		t.Fatalf("mode %o after open, want 600", mode)
	}
	if len(s.Warnings) != 0 {
		t.Fatalf("warnings: %v", s.Warnings)
	}
}

// A read-only database file would make SQLite fall back to read-only without a word; Open
// makes it writable again (or fails), so the first write after start does not fail.
func TestReadOnlyDatabaseIsMadeWritable(t *testing.T) {
	for _, mode := range []os.FileMode{0o444, 0o400} {
		dir := t.TempDir()
		s, err := Open(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		db := filepath.Join(dir, FileName)
		// A clean close removes -wal and -shm; leave them behind as a crash would. They must
		// not be empty: SQLite fixes the mode of an empty file it opens by itself, which would
		// hide a fault here when tests run as root. Zeros carry no WAL header, so SQLite
		// ignores the content.
		for _, p := range []string{db + "-wal", db + "-shm"} {
			if err := os.WriteFile(p, make([]byte, 32768), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range []string{db, db + "-wal", db + "-shm"} {
			if err := os.Chmod(p, mode); err != nil {
				t.Fatal(err)
			}
		}
		s, err = Open(context.Background(), dir)
		if err != nil {
			t.Fatalf("mode %o: %v", mode, err)
		}
		t.Cleanup(func() { s.Close() })
		if len(s.Warnings) != 0 {
			t.Fatalf("mode %o: warnings %v", mode, s.Warnings)
		}
		// Check the mode, not only the write: root writes a 0444 file anyway, so the write
		// alone would pass without the fix when tests run as root.
		for _, p := range []string{db, db + "-wal", db + "-shm"} {
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm()&0o200 == 0 {
				t.Fatalf("mode %o: %s still read-only (%o)", mode, filepath.Base(p), fi.Mode().Perm())
			}
		}
		if _, err := s.DB.Exec("INSERT INTO hub_meta (key, value) VALUES ('w', 'x')"); err != nil {
			t.Fatalf("mode %o: write after open: %v", mode, err)
		}
	}
}
