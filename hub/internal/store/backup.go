package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// Backup is a finished copy of the database.
type Backup struct {
	Path   string
	Bytes  int64
	Schema int
}

// BackupName is the file a backup goes to when no path is given: backups/hub-<UTC time>.db in
// the data directory.
func BackupName(dataDir string, now time.Time) string {
	return filepath.Join(dataDir, "backups", "hub-"+now.UTC().Format("20060102-150405")+".db")
}

// MakeBackup copies the database in dataDir to dest while the hub keeps serving. SQLite's
// VACUUM INTO reads one consistent snapshot of the database and writes it compacted; writers
// do not wait for it (WAL). The copy is checked with integrity_check, switched from WAL to a
// plain rollback journal so that it is one self-contained file, synced to disk, and only then
// given its name: a file at dest is always a whole backup. MakeBackup never overwrites a file
// and never changes the schema of the database it copies.
func MakeBackup(ctx context.Context, dataDir, dest string) (Backup, error) {
	src := filepath.Join(dataDir, FileName)
	if _, err := os.Stat(src); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Backup{}, fmt.Errorf("no database at %s: is %s the hub's data directory?", src, dataDir)
		}
		return Backup{}, err
	}
	if _, err := os.Lstat(dest); err == nil {
		return Backup{}, fmt.Errorf("%s already exists; give the backup a new name", dest)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Backup{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return Backup{}, fmt.Errorf("backup directory: %w", err)
	}

	// The temporary file is created here, empty and only for this run: a second backup to
	// the same name stops instead of writing into it. VACUUM INTO fills an empty file.
	tmp := dest + ".partial"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return Backup{}, fmt.Errorf("%s exists: another backup to this name is running, or one was "+
			"interrupted (then remove the file)", tmp)
	}
	if err != nil {
		return Backup{}, err
	}
	f.Close()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()

	db, err := sql.Open("sqlite", dsn(src))
	if err != nil {
		return Backup{}, err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return Backup{}, fmt.Errorf("copy the database: %w", err)
	}

	schema, err := checkBackup(ctx, tmp)
	if err != nil {
		return Backup{}, err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return Backup{}, err
	}
	if err := syncFile(tmp); err != nil {
		return Backup{}, err
	}
	if err := publish(tmp, dest); err != nil {
		return Backup{}, err
	}
	ok = true
	fi, err := os.Stat(dest)
	if err != nil {
		return Backup{}, err
	}
	return Backup{Path: dest, Bytes: fi.Size(), Schema: schema}, nil
}

// checkBackup switches the copy to a rollback journal, so it needs no -wal or -shm file
// next to it, checks its integrity and returns its schema version.
func checkBackup(ctx context.Context, path string) (int, error) {
	db, err := sql.Open("sqlite", fileURI(path)+"?_pragma=journal_mode(DELETE)")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return 0, fmt.Errorf("check the backup: %w", err)
	}
	if result != "ok" {
		return 0, fmt.Errorf("the backup failed its integrity check: %s", result)
	}
	schema, err := Version(ctx, db)
	if err != nil {
		return 0, err
	}
	return schema, db.Close()
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// publish gives the finished copy its name without replacing a file that appeared there in
// the meantime: a hard link fails if dest exists, where a rename would replace it. Where the
// file system has no hard links, it checks and renames. Then it syncs the directory, so the
// name survives a power loss.
func publish(tmp, dest string) error {
	err := os.Link(tmp, dest)
	switch {
	case err == nil:
		os.Remove(tmp)
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("%s already exists; give the backup a new name", dest)
	default:
		if _, err := os.Lstat(dest); err == nil {
			return fmt.Errorf("%s already exists; give the backup a new name", dest)
		}
		if err := os.Rename(tmp, dest); err != nil {
			return err
		}
	}
	return syncDir(filepath.Dir(dest))
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil // directories cannot be opened for syncing there
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	// Some shared and network file systems cannot sync a directory; the copy is whole anyway.
	if err := d.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	return nil
}
