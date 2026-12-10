package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

// TestBackupWhileWriting copies a database that another connection keeps writing to. The
// copy must be one consistent moment: every row that is in it is whole, and it opens as a
// hub database with all its data, the way a restore would open it.
func TestBackupWhileWriting(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.DB.Exec("CREATE TABLE probe (n INTEGER NOT NULL, twice INTEGER NOT NULL) STRICT"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 500; i++ {
		if _, err := s.DB.Exec("INSERT INTO probe VALUES (?, ?)", i, 2*i); err != nil {
			t.Fatal(err)
		}
	}

	// A writer that keeps changing both columns of a row in one transaction.
	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; !stop.Load(); i++ {
			if _, err := s.DB.Exec("UPDATE probe SET n = n + 1, twice = twice + 2 WHERE n % 7 = ?", i%7); err != nil {
				t.Error(err)
				return
			}
		}
	}()

	dest := filepath.Join(t.TempDir(), "copies", "hub-backup.db")
	b, err := MakeBackup(ctx, dir, dest)
	stop.Store(true)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if b.Path != dest || b.Bytes <= 0 || b.Schema != Latest() {
		t.Fatalf("backup = %+v, want %s, size > 0, schema %d", b, dest, Latest())
	}
	for _, leftover := range []string{dest + ".partial", dest + "-wal", dest + "-shm"} {
		if _, err := os.Stat(leftover); err == nil {
			t.Errorf("%s is left next to the backup", filepath.Base(leftover))
		}
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(dest); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("backup mode: %v %v, want 600", fi.Mode().Perm(), err)
		}
	}

	// Restore: the backup becomes the database of a new data directory.
	restored := t.TempDir()
	if err := os.Rename(dest, filepath.Join(restored, FileName)); err != nil {
		t.Fatal(err)
	}
	r, err := Open(ctx, restored)
	if err != nil {
		t.Fatalf("open the restored backup: %v", err)
	}
	defer r.Close()
	if r.Applied != 0 {
		t.Fatalf("the restored backup needed %d migrations", r.Applied)
	}
	var rows, broken int
	if err := r.DB.QueryRow("SELECT count(*), count(*) FILTER (WHERE twice != 2 * n) FROM probe").Scan(&rows, &broken); err != nil {
		t.Fatal(err)
	}
	if rows != 500 || broken != 0 {
		t.Fatalf("restored backup: %d rows, %d of them half-updated", rows, broken)
	}
	if got := pragma(t, r.DB, "journal_mode"); got != "wal" {
		t.Fatalf("the restored database runs in %s mode, want wal", got)
	}
}

func TestBackupRefusesToOverwrite(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	dest := filepath.Join(t.TempDir(), "keep.db")
	if err := os.WriteFile(dest, []byte("an older backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := MakeBackup(ctx, dir, dest); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("backup over an existing file: %v", err)
	}
	if got, _ := os.ReadFile(dest); string(got) != "an older backup" {
		t.Fatalf("the existing file was changed: %q", got)
	}
}

func TestBackupWithoutDatabase(t *testing.T) {
	dir := t.TempDir()
	_, err := MakeBackup(context.Background(), dir, filepath.Join(t.TempDir(), "x.db"))
	if err == nil || !strings.Contains(err.Error(), "no database at") {
		t.Fatalf("backup of an empty directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); err == nil {
		t.Fatal("backup created a database in the data directory")
	}
}

// A backup made by a hub of an older schema keeps that schema: backup never migrates.
func TestBackupDoesNotMigrate(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db := openRaw(t, dir)
	if _, err := Migrate(ctx, db, oneMigration()); err != nil {
		t.Fatal(err)
	}
	db.Close()
	b, err := MakeBackup(ctx, dir, filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	if b.Schema != 1 {
		t.Fatalf("backup schema %d, want 1", b.Schema)
	}
	db = openRaw(t, dir)
	if v, _ := Version(ctx, db); v != 1 {
		t.Fatalf("the source database is now at schema %d", v)
	}
}

func TestBackupName(t *testing.T) {
	got := BackupName("data", time.Date(2026, 12, 10, 9, 5, 7, 0, time.FixedZone("MSK", 3*3600)))
	if want := filepath.Join("data", "backups", "hub-20261210-060507.db"); got != want {
		t.Fatalf("BackupName = %s, want %s", got, want)
	}
}

func oneMigration() fstest.MapFS {
	return fstest.MapFS{"0001_first.sql": {Data: []byte("CREATE TABLE first (id INTEGER) STRICT;")}}
}

// Two backups to one name: the second stops at the first one's temporary file and leaves it.
func TestBackupToANameInProgress(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	dest := filepath.Join(t.TempDir(), "x.db")
	if err := os.WriteFile(dest+".partial", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := MakeBackup(ctx, dir, dest); err == nil || !strings.Contains(err.Error(), "another backup") {
		t.Fatalf("backup over a running one: %v", err)
	}
	if _, err := os.Stat(dest + ".partial"); err != nil {
		t.Fatal("the other backup's file was removed")
	}
}

func backupOf(t *testing.T, mark string) (dataDir, file string) {
	t.Helper()
	ctx := context.Background()
	dataDir = t.TempDir()
	s, err := Open(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("INSERT INTO hub_meta (key, value) VALUES ('mark', ?)", mark); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(t.TempDir(), "b.db")
	if _, err := MakeBackup(ctx, dataDir, file); err != nil {
		t.Fatal(err)
	}
	s.Close()
	return dataDir, file
}

func markOf(t *testing.T, dataDir string) string {
	t.Helper()
	s, err := Open(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v string
	if err := s.DB.QueryRow("SELECT value FROM hub_meta WHERE key = 'mark'").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRestoreReplacesAndKeepsThePrevious(t *testing.T) {
	ctx := context.Background()
	_, file := backupOf(t, "from the backup")
	dataDir, _ := backupOf(t, "current")
	r, err := Restore(ctx, dataDir, file, time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if r.Schema != Latest() || r.Previous != filepath.Join(dataDir, FileName+".before-restore-20261210-120000") {
		t.Fatalf("Restore = %+v", r)
	}
	if got := markOf(t, dataDir); got != "from the backup" {
		t.Fatalf("after restore the database holds %q", got)
	}
	prev := t.TempDir()
	if err := os.Rename(r.Previous, filepath.Join(prev, FileName)); err != nil {
		t.Fatal(err)
	}
	if got := markOf(t, prev); got != "current" {
		t.Fatalf("the kept database holds %q", got)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(dataDir, FileName)); fi.Mode().Perm() != 0o600 {
			t.Fatalf("restored database mode %o", fi.Mode().Perm())
		}
	}
}

func TestRestoreIntoEmptyDirectory(t *testing.T) {
	_, file := backupOf(t, "x")
	dataDir := filepath.Join(t.TempDir(), "new")
	r, err := Restore(context.Background(), dataDir, file, time.Now())
	if err != nil || r.Previous != "" {
		t.Fatalf("Restore = %+v, %v", r, err)
	}
	if got := markOf(t, dataDir); got != "x" {
		t.Fatalf("restored %q", got)
	}
}

func TestRestoreRefuses(t *testing.T) {
	ctx := context.Background()
	_, file := backupOf(t, "x")

	t.Run("hub running", func(t *testing.T) {
		dataDir := t.TempDir()
		s, err := Open(ctx, dataDir) // an open database has its -wal and -shm
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if _, err := s.DB.Exec("INSERT INTO hub_meta (key, value) VALUES ('w', 'x')"); err != nil {
			t.Fatal(err)
		}
		if _, err := Restore(ctx, dataDir, file, time.Now()); err == nil || !strings.Contains(err.Error(), "the hub is running") {
			t.Fatalf("restore under a running hub: %v", err)
		}
	})
	t.Run("a database in use", func(t *testing.T) {
		live := t.TempDir()
		s, err := Open(ctx, live)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if _, err := s.DB.Exec("INSERT INTO hub_meta (key, value) VALUES ('w', 'x')"); err != nil {
			t.Fatal(err)
		}
		dataDir := t.TempDir()
		if _, err := Restore(ctx, dataDir, filepath.Join(live, FileName), time.Now()); err == nil ||
			!strings.Contains(err.Error(), "not a backup") {
			t.Fatalf("restored a database in use: %v", err)
		}
		if left, _ := os.ReadDir(dataDir); len(left) != 0 {
			t.Fatalf("a refused restore left %d files", len(left))
		}
	})
	t.Run("not a database", func(t *testing.T) {
		junk := filepath.Join(t.TempDir(), "junk.db")
		os.WriteFile(junk, []byte("not sqlite at all, just text that is long enough to have a header"), 0o600)
		dataDir := t.TempDir()
		if _, err := Restore(ctx, dataDir, junk, time.Now()); err == nil {
			t.Fatal("restored a file that is not a database")
		}
		if left, _ := os.ReadDir(dataDir); len(left) != 0 {
			t.Fatalf("a refused restore left %d files", len(left))
		}
	})
	t.Run("not a hub database", func(t *testing.T) {
		other := t.TempDir()
		db := openRaw(t, other)
		if _, err := db.Exec("CREATE TABLE x (a INTEGER)"); err != nil {
			t.Fatal(err)
		}
		db.Close()
		if _, err := Restore(ctx, t.TempDir(), filepath.Join(other, FileName), time.Now()); err == nil ||
			!strings.Contains(err.Error(), "not a hub database") {
			t.Fatalf("restored a foreign database: %v", err)
		}
	})
	t.Run("newer schema", func(t *testing.T) {
		newer := filepath.Join(t.TempDir(), "newer.db")
		data, _ := os.ReadFile(file)
		os.WriteFile(newer, data, 0o600)
		db, err := sql.Open("sqlite", fileURI(newer))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", Latest()+1)); err != nil {
			t.Fatal(err)
		}
		db.Close()
		dataDir := t.TempDir()
		if _, err := Restore(ctx, dataDir, newer, time.Now()); err == nil || !strings.Contains(err.Error(), "newer") {
			t.Fatalf("restored a newer schema: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dataDir, FileName)); err == nil {
			t.Fatal("a refused restore left a database")
		}
	})
}
