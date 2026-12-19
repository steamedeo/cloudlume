package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	backupDir    = "backups" // next to the database
	backupPrefix = "cloudlume-"
	// backupDay is the local date; names sort oldest first.
	backupDay = "2006-01-02"
)

// Backup copies the database at path into a backups folder next to it,
// once per day, and deletes the oldest copies beyond keep. The day's first
// copy is never overwritten, so it still has whatever is deleted by
// mistake later that day. Call it before Open, so the copy predates any
// migration. It does nothing when there is no database yet or keep is not
// positive. Old backups are only deleted once the new one is complete.
func Backup(ctx context.Context, path string, keep int) error {
	return backupAt(ctx, path, keep, time.Now())
}

func backupAt(ctx context.Context, path string, keep int, now time.Time) error {
	if keep <= 0 {
		return nil
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("back up database: %w", err)
	}

	dir := filepath.Join(filepath.Dir(path), backupDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("back up database: %w", err)
	}
	dest := filepath.Join(dir, backupPrefix+now.Format(backupDay)+".db")
	if _, err := os.Stat(dest); err == nil {
		return pruneBackups(dir, keep) // already done today; keep may have changed
	}
	partial := dest + ".partial"
	_ = os.Remove(partial) // left by a run that was killed midway
	if err := copyDatabase(ctx, path, partial); err != nil {
		_ = os.Remove(partial)
		return fmt.Errorf("back up database: %w", err)
	}
	if err := os.Rename(partial, dest); err != nil {
		_ = os.Remove(partial)
		return fmt.Errorf("back up database: %w", err)
	}
	return pruneBackups(dir, keep)
}

// copyDatabase writes a consistent copy of src to dest. Copying the file
// itself could miss writes still in the WAL or catch one halfway.
func copyDatabase(ctx context.Context, src, dest string) error {
	conn, err := sql.Open("sqlite", "file:"+filepath.ToSlash(src)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	_, err = conn.ExecContext(ctx, `VACUUM INTO ?`, dest)
	return err
}

// pruneBackups deletes the oldest backups until keep are left. It only
// considers files named like backups, so anything else in dir is safe.
func pruneBackups(dir string, keep int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("list backups: %w", err)
	}
	var names []string
	for _, e := range entries {
		if _, err := time.Parse(backupPrefix+backupDay+".db", e.Name()); err == nil && !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for len(names) > keep {
		if err := os.Remove(filepath.Join(dir, names[0])); err != nil {
			return fmt.Errorf("delete old backup: %w", err)
		}
		names = names[1:]
	}
	return nil
}
