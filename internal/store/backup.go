package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// BackupsKept is how many automatic pre-migration backups are kept next to
// the database; older ones are deleted after a new backup succeeds.
const BackupsKept = 3

// backupTimeLayout is the timestamp in backup file names (UTC, sortable).
const backupTimeLayout = "20060102T150405Z"

// Backup writes a consistent copy of the database to dest with VACUUM INTO
// (safe while other connections read and write; dest must not exist).
func (s *Store) Backup(ctx context.Context, dest string) error {
	if _, err := os.Stat(dest); err == nil {
		return fmt.Errorf("store: backup %s already exists", dest)
	}
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO '`+strings.ReplaceAll(dest, "'", "''")+`'`); err != nil {
		_ = os.Remove(dest)
		return fmt.Errorf("store: backup to %s: %w", dest, err)
	}
	if err := os.Chmod(dest, 0o600); err != nil {
		_ = os.Remove(dest)
		return fmt.Errorf("store: chmod backup %s: %w", dest, err)
	}
	return nil
}

// BackupPath is the name of an automatic pre-migration backup:
// <db>.bak-<schema version before the upgrade>-<UTC time>, for example
// quipu.db.bak-0040-20261130T081500Z.
func BackupPath(dbPath, schemaVersion string, at time.Time) string {
	if schemaVersion == "" {
		schemaVersion = "0000"
	}
	return fmt.Sprintf("%s.bak-%s-%s", dbPath, schemaVersion, at.UTC().Format(backupTimeLayout))
}

// Backups lists the automatic backups of dbPath, newest first.
func Backups(dbPath string) ([]string, error) {
	dir, base := filepath.Split(dbPath)
	if dir == "" {
		dir = "."
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	type entry struct {
		path string
		at   string
	}
	var es []entry
	prefix := base + ".bak-"
	for _, de := range ents {
		if de.IsDir() || !strings.HasPrefix(de.Name(), prefix) {
			continue
		}
		m := filepath.Join(dir, de.Name())
		rest := strings.TrimPrefix(de.Name(), prefix)
		i := strings.LastIndexByte(rest, '-')
		if i < 0 {
			continue
		}
		if _, err := time.Parse(backupTimeLayout, rest[i+1:]); err != nil {
			continue // not one of ours (e.g. a -wal sidecar or a hand-made copy)
		}
		es = append(es, entry{m, rest[i+1:]})
	}
	sort.Slice(es, func(i, j int) bool {
		if es[i].at != es[j].at {
			return es[i].at > es[j].at
		}
		return es[i].path > es[j].path
	})
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.path
	}
	return out, nil
}

// pruneBackups deletes all but the newest keep backups.
func pruneBackups(dbPath string, keep int) error {
	bs, err := Backups(dbPath)
	if err != nil {
		return err
	}
	for i, b := range bs {
		if i < keep {
			continue
		}
		if err := os.Remove(b); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// backupBeforeMigrate copies the database when it already holds data and
// migrations are pending, then prunes old backups. It returns the backup
// path ("" when none was needed).
func (s *Store) backupBeforeMigrate(ctx context.Context) (string, error) {
	cur, err := s.SchemaVersion(ctx)
	if err != nil || cur == "" {
		return "", err // a new database has nothing to protect
	}
	pending, err := s.PendingMigrations(ctx)
	if err != nil || len(pending) == 0 {
		return "", err
	}
	dest := BackupPath(s.path, cur, time.Now())
	if err := s.Backup(ctx, dest); err != nil {
		return "", fmt.Errorf("%w (refusing to migrate without a backup: free disk space, "+
			"or back up the database yourself and run `quipu migrate --no-backup`)", err)
	}
	// Failing to delete an old backup must not block the upgrade.
	_ = pruneBackups(s.path, BackupsKept)
	return dest, nil
}
