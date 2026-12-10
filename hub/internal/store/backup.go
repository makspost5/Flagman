package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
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

// Restored is the result of Restore.
type Restored struct {
	Schema int
	// Previous is where the database that was replaced went; empty if there was none.
	Previous string
}

// Restore puts the backup at src in place of the database in dataDir. The hub must be
// stopped: a database in use has its -wal and -shm files next to it, and Restore refuses
// then. The backup is checked first (integrity, a schema this hub knows); the database it
// replaces is kept as hub.db.before-restore-<UTC time>. The hub migrates an older backup when
// it starts.
func Restore(ctx context.Context, dataDir, src string, now time.Time) (Restored, error) {
	if _, err := os.Stat(src); err != nil {
		return Restored{}, err
	}
	if _, err := os.Lstat(src + "-wal"); err == nil {
		return Restored{}, fmt.Errorf("%s-wal exists: %s is a database in use, not a backup; "+
			"make a backup with flagman-hub backup", src, src)
	}
	dest := filepath.Join(dataDir, FileName)
	for _, side := range []string{dest + "-wal", dest + "-shm"} {
		if _, err := os.Lstat(side); err == nil {
			return Restored{}, fmt.Errorf("%s exists: the hub is running, or it did not stop cleanly. "+
				"Stop it; if it is stopped, start and stop it once, then restore", side)
		}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return Restored{}, err
	}

	// Copy first and check the copy: what is checked is exactly what goes in place.
	tmp := dest + ".restoring"
	if err := copyNew(src, tmp); err != nil {
		return Restored{}, err
	}
	ok := false
	defer func() {
		if !ok {
			for _, f := range []string{tmp, tmp + "-journal", tmp + "-wal", tmp + "-shm"} {
				os.Remove(f)
			}
		}
	}()
	schema, err := checkCopy(ctx, tmp)
	if err != nil {
		return Restored{}, err
	}
	if schema > Latest() {
		return Restored{}, fmt.Errorf("the backup has schema %d, newer than this flagman-hub knows (%d); "+
			"restore it with the hub that made it", schema, Latest())
	}
	var previous string
	if _, err := os.Lstat(dest); err == nil {
		previous = dest + ".before-restore-" + now.UTC().Format("20060102-150405")
		if _, err := os.Lstat(previous); err == nil {
			return Restored{}, fmt.Errorf("%s exists: one restore a second; try again", previous)
		}
		if err := os.Rename(dest, previous); err != nil {
			return Restored{}, err
		}
	}
	if err := os.Rename(tmp, dest); err != nil {
		if previous != "" {
			os.Rename(previous, dest)
		}
		return Restored{}, err
	}
	ok = true
	return Restored{Schema: schema, Previous: previous}, syncDir(dataDir)
}

// checkCopy checks a database file without changing it and returns its schema version.
func checkCopy(ctx context.Context, path string) (int, error) {
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=ro")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return 0, fmt.Errorf("%s is not a hub database: %w", path, err)
	}
	if result != "ok" {
		return 0, fmt.Errorf("%s failed its integrity check: %s", path, result)
	}
	var meta int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name = 'hub_meta'").Scan(&meta); err != nil || meta != 1 {
		return 0, fmt.Errorf("%s is not a hub database", path)
	}
	return Version(ctx, db)
}

// copyNew copies src to a new file dst with mode 0600 and syncs it.
func copyNew(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s exists: another restore is running, or one was interrupted (then remove the file)", dst)
	}
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}
