package backup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
)

var sqliteHeader = []byte("SQLite format 3\x00")

// RestoreOptions configures Restore.
type RestoreOptions struct {
	// Source is the path to the backup file (.db, .db.gz, .tar, or .tar.gz).
	Source string
	// CheckServer is an optional probe (e.g. HTTP /healthz) that reports
	// whether a Quipu server is running against this deployment.
	CheckServer func(ctx context.Context) (running bool, detail string)
	// NoPreBackup skips creating the automatic pre-restore safety backup of
	// the existing database.
	NoPreBackup bool
	// Now overrides the clock (defaults to time.Now).
	Now func() time.Time
}

// RestoreResult describes a completed restore.
type RestoreResult struct {
	Source              string   `json:"source"`
	Format              Format   `json:"format"`
	Database            string   `json:"database"`
	PreRestoreBackup    string   `json:"pre_restore_backup,omitempty"`
	SecretKeyRestored   bool     `json:"secret_key_restored"`
	SecretKeyBackup     string   `json:"secret_key_backup,omitempty"`
	SecretKeyEnvWarning bool     `json:"secret_key_env_warning,omitempty"`
	SchemaVersionBefore string   `json:"schema_version_before"`
	SchemaVersionAfter  string   `json:"schema_version_after"`
	MigrationsApplied   []string `json:"migrations_applied"`
	QdrantBackend       bool     `json:"qdrant_backend"`
	DurationMS          int64    `json:"duration_ms"`
}

// Restore validates a backup file, ensures the target database is not in use,
// backs up the existing database alongside, swaps in the restored database,
// and runs roll-forward migrations.
func Restore(ctx context.Context, cfg *config.Config, opts RestoreOptions) (*RestoreResult, error) {
	if cfg == nil {
		return nil, errors.New("restore: config is nil")
	}
	if strings.TrimSpace(opts.Source) == "" {
		return nil, errors.New("restore: source path is required")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	start := nowFn().UTC()

	// 1. Refuse immediately if the caller's server probe detects a running server.
	if opts.CheckServer != nil {
		if running, detail := opts.CheckServer(ctx); running {
			if detail != "" {
				return nil, fmt.Errorf("%w: Quipu server is running (%s); stop `quipu serve` before restoring", ErrDatabaseInUse, detail)
			}
			return nil, fmt.Errorf("%w: Quipu server is running; stop `quipu serve` before restoring", ErrDatabaseInUse)
		}
	}

	dbPath := cfg.DBPath()
	dbDir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dbDir, 0o700); err != nil {
		return nil, fmt.Errorf("restore: create database directory %s: %w", dbDir, err)
	}

	// 2. Stage and validate the backup before touching the live database.
	stageDir, err := os.MkdirTemp(dbDir, ".quipu-restore-*")
	if err != nil {
		return nil, fmt.Errorf("restore: create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()
	if err := os.Chmod(stageDir, 0o700); err != nil {
		return nil, fmt.Errorf("restore: chmod staging directory: %w", err)
	}

	stagedDB, stagedKey, format, err := extractBackup(opts.Source, stageDir)
	if err != nil {
		return nil, err
	}

	schemaBefore, err := validateStagedDB(ctx, stagedDB)
	if err != nil {
		return nil, err
	}
	if stagedKey != "" {
		if _, err := provider.LoadSecretBox(stageDir, func(string) string { return "" }, false); err != nil {
			return nil, fmt.Errorf("restore: invalid secret.key in backup archive: %w", err)
		}
	}

	// 3. Verify the target database is not open/locked, and back it up alongside.
	var preBackupPath string
	if _, statErr := os.Stat(dbPath); statErr == nil {
		if err := checkDatabaseNotInUse(ctx, dbPath); err != nil {
			return nil, err
		}
		if !opts.NoPreBackup {
			preBackupPath = uniqueTimestampedPath(dbDir, filepath.Base(dbPath)+".pre-restore", start, "")
			if err := backupLiveForRestore(ctx, dbPath, preBackupPath); err != nil {
				return nil, fmt.Errorf("restore: pre-restore backup failed (live database untouched): %w", err)
			}
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("restore: stat %s: %w", dbPath, statErr)
	}

	// 4. Remove stale WAL/SHM sidecar files and swap in the restored database.
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	if err := os.Chmod(stagedDB, 0o600); err != nil {
		return nil, fmt.Errorf("restore: chmod staged database: %w", err)
	}
	if err := os.Rename(stagedDB, dbPath); err != nil {
		return nil, fmt.Errorf("restore: replace %s: %w", dbPath, err)
	}
	if err := os.Chmod(dbPath, 0o600); err != nil {
		return nil, fmt.Errorf("restore: chmod %s: %w", dbPath, err)
	}

	// 5. Restore secret.key if the backup was a bundle.
	var (
		secretRestored bool
		secretBackup   string
		secretEnvWarn  bool
	)
	if stagedKey != "" {
		if err := os.MkdirAll(cfg.Home, 0o700); err != nil {
			return nil, fmt.Errorf("restore: create home directory: %w", err)
		}
		keyDest := filepath.Join(cfg.Home, provider.SecretKeyFile)
		if _, err := os.Stat(keyDest); err == nil {
			secretBackup = uniqueTimestampedPath(cfg.Home, provider.SecretKeyFile+".pre-restore", start, "")
			if err := copyFilePrivate(keyDest, secretBackup); err != nil {
				return nil, fmt.Errorf("restore: back up existing %s: %w", keyDest, err)
			}
		}
		if err := replaceFilePrivate(stagedKey, keyDest); err != nil {
			return nil, fmt.Errorf("restore: install %s: %w", keyDest, err)
		}
		secretRestored = true
		secretEnvWarn = strings.TrimSpace(os.Getenv(provider.SecretKeyEnv)) != ""
	}

	// 6. Open the restored database to run roll-forward migrations and re-enable WAL.
	st, err := store.Open(ctx, dbPath, store.Options{
		SkipBackup:  true,
		BusyTimeout: cfg.Database.BusyTimeout.D(),
	})
	if err != nil {
		return nil, fmt.Errorf("restore: migrate restored database: %w", err)
	}
	applied := st.OpenReport().Applied
	if applied == nil {
		applied = []string{}
	}
	schemaAfter, err := st.SchemaVersion(ctx)
	if closeErr := st.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, fmt.Errorf("restore: verify restored database: %w", err)
	}

	dur := time.Since(start)
	if opts.Now != nil {
		dur = opts.Now().UTC().Sub(start)
	}
	if dur < 0 {
		dur = 0
	}

	return &RestoreResult{
		Source:              opts.Source,
		Format:              format,
		Database:            dbPath,
		PreRestoreBackup:    preBackupPath,
		SecretKeyRestored:   secretRestored,
		SecretKeyBackup:     secretBackup,
		SecretKeyEnvWarning: secretEnvWarn,
		SchemaVersionBefore: schemaBefore,
		SchemaVersionAfter:  schemaAfter,
		MigrationsApplied:   applied,
		QdrantBackend:       cfg.Index.Backend == "qdrant",
		DurationMS:          dur.Milliseconds(),
	}, nil
}

// extractBackup detects the backup format (.db, .db.gz, .tar, .tar.gz) and
// writes the extracted database (and optional secret.key) into stageDir.
func extractBackup(srcPath, stageDir string) (stagedDB, stagedKey string, format Format, err error) {
	f, err := os.Open(srcPath)
	if err != nil {
		return "", "", "", fmt.Errorf("restore: open %s: %w", srcPath, err)
	}
	defer f.Close()

	br := bufio.NewReaderSize(f, 32*1024)
	head, err := br.Peek(2)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", "", "", fmt.Errorf("restore: read %s: %w", srcPath, err)
	}
	if len(head) < 2 {
		return "", "", "", fmt.Errorf("%w: %s is empty or truncated", ErrNotQuipuDB, srcPath)
	}

	isGzip := head[0] == 0x1f && head[1] == 0x8b
	var stream io.Reader = br
	if isGzip {
		gr, err := gzip.NewReader(br)
		if err != nil {
			return "", "", "", fmt.Errorf("%w: invalid gzip archive %s: %v", ErrNotQuipuDB, srcPath, err)
		}
		defer gr.Close()
		stream = gr
	}

	inner := bufio.NewReaderSize(stream, 32*1024)
	magic, err := inner.Peek(len(sqliteHeader))
	if err != nil && !errors.Is(err, io.EOF) {
		return "", "", "", fmt.Errorf("%w: read %s: %v", ErrNotQuipuDB, srcPath, err)
	}

	stagedDB = filepath.Join(stageDir, bundleDBName)
	if bytes.HasPrefix(magic, sqliteHeader) {
		if err := copyReaderPrivate(inner, stagedDB); err != nil {
			return "", "", "", fmt.Errorf("restore: extract database: %w", err)
		}
		if isGzip {
			return stagedDB, "", FormatGzip, nil
		}
		return stagedDB, "", FormatSQLite, nil
	}

	// Otherwise treat as a tar bundle created by `quipu backup --include-secret-key`.
	stagedDB, stagedKey, err = extractTarBundle(inner, stageDir)
	if err != nil {
		return "", "", "", err
	}
	if isGzip {
		return stagedDB, stagedKey, FormatBundleGzip, nil
	}
	return stagedDB, stagedKey, FormatBundle, nil
}

func extractTarBundle(r io.Reader, stageDir string) (stagedDB, stagedKey string, err error) {
	tr := tar.NewReader(r)
	var gotDB bool
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", "", fmt.Errorf("%w: invalid backup file: %v", ErrNotQuipuDB, err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return "", "", fmt.Errorf("%w: unsupported archive entry type for %q", ErrNotQuipuDB, hdr.Name)
		}
		clean := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") || strings.Contains(clean, "/") {
			return "", "", fmt.Errorf("%w: invalid archive entry name %q", ErrNotQuipuDB, hdr.Name)
		}
		switch clean {
		case bundleDBName:
			if gotDB {
				return "", "", fmt.Errorf("%w: duplicate %s in archive", ErrNotQuipuDB, bundleDBName)
			}
			stagedDB = filepath.Join(stageDir, bundleDBName)
			if err := copyReaderPrivate(tr, stagedDB); err != nil {
				return "", "", fmt.Errorf("restore: extract %s: %w", bundleDBName, err)
			}
			gotDB = true
		case bundleKeyName:
			const maxKeyBytes = 4 * 1024
			if hdr.Size > maxKeyBytes {
				return "", "", fmt.Errorf("%w: %s exceeds maximum size", ErrNotQuipuDB, bundleKeyName)
			}
			stagedKey = filepath.Join(stageDir, bundleKeyName)
			if err := copyReaderPrivate(io.LimitReader(tr, maxKeyBytes+1), stagedKey); err != nil {
				return "", "", fmt.Errorf("restore: extract %s: %w", bundleKeyName, err)
			}
		case bundleManifest:
			const maxManifestBytes = 64 * 1024
			if _, err := io.Copy(io.Discard, io.LimitReader(tr, maxManifestBytes)); err != nil {
				return "", "", fmt.Errorf("%w: read %s: %v", ErrNotQuipuDB, bundleManifest, err)
			}
		default:
			return "", "", fmt.Errorf("%w: unexpected archive entry %q", ErrNotQuipuDB, hdr.Name)
		}
	}
	if !gotDB {
		return "", "", fmt.Errorf("%w: backup archive does not contain %s", ErrNotQuipuDB, bundleDBName)
	}
	return stagedDB, stagedKey, nil
}

// validateStagedDB verifies that stagedDB is an intact Quipu SQLite database
// whose schema is no newer than the current binary and whose applied migration
// checksums match. It leaves stagedDB in DELETE journal mode with no sidecars.
func validateStagedDB(ctx context.Context, stagedDB string) (string, error) {
	f, err := os.Open(stagedDB)
	if err != nil {
		return "", fmt.Errorf("restore: open staged database: %w", err)
	}
	hdr := make([]byte, len(sqliteHeader))
	_, readErr := io.ReadFull(f, hdr)
	f.Close()
	if readErr != nil || !bytes.Equal(hdr, sqliteHeader) {
		return "", fmt.Errorf("%w: file is not a SQLite 3 database", ErrNotQuipuDB)
	}

	// Inspect read-only first so a non-Quipu SQLite DB is never modified.
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(2000)")
	roDSN := "file:" + filepath.ToSlash(stagedDB) + "?" + q.Encode()
	roDB, err := sql.Open("sqlite", roDSN)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNotQuipuDB, err)
	}
	roDB.SetMaxOpenConns(1)
	defer roDB.Close()

	var quickCheck string
	if err := roDB.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&quickCheck); err != nil || quickCheck != "ok" {
		return "", fmt.Errorf("%w: SQLite integrity check failed (%q, %v)", ErrNotQuipuDB, quickCheck, err)
	}

	for _, table := range []string{"schema_migrations", "users", "projects", "memories"} {
		var name string
		err := roDB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
		if err != nil {
			return "", fmt.Errorf("%w: missing required Quipu table %q", ErrNotQuipuDB, table)
		}
	}
	var migCount int
	if err := roDB.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&migCount); err != nil || migCount == 0 {
		return "", fmt.Errorf("%w: schema_migrations has no applied migrations", ErrNotQuipuDB)
	}
	roDB.Close()

	// Validate schema versions and checksums against this binary's migrations.
	st, err := store.Open(ctx, stagedDB, store.Options{SkipMigrate: true, MaxOpenConns: 1})
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNotQuipuDB, err)
	}
	_, unknown, err := st.MigrationStatus(ctx)
	if err != nil {
		st.Close()
		return "", fmt.Errorf("restore: inspect migrations: %w", err)
	}
	if len(unknown) > 0 {
		st.Close()
		return "", fmt.Errorf("%w: unknown migration(s) %s (upgrade quipu before restoring this backup)",
			ErrNewerSchema, strings.Join(unknown, ", "))
	}
	if _, err := st.PendingMigrations(ctx); err != nil {
		st.Close()
		return "", fmt.Errorf("restore: validate migration checksums: %w", err)
	}
	ver, err := st.SchemaVersion(ctx)
	if err != nil {
		st.Close()
		return "", fmt.Errorf("restore: read schema version: %w", err)
	}
	// Flatten WAL back into the single staged DB file before renaming it into place.
	_, _ = st.DB().ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	_, _ = st.DB().ExecContext(ctx, `PRAGMA journal_mode(DELETE)`)
	if err := st.Close(); err != nil {
		return "", fmt.Errorf("restore: close staged database: %w", err)
	}
	_ = os.Remove(stagedDB + "-wal")
	_ = os.Remove(stagedDB + "-shm")
	return ver, nil
}

// checkDatabaseNotInUse verifies that no other process or open connection is
// currently using dbPath. It fails immediately (busy_timeout=0) with
// ErrDatabaseInUse if another connection holds a lock or open WAL handle.
func checkDatabaseNotInUse(ctx context.Context, dbPath string) error {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(0)")
	dsn := "file:" + filepath.ToSlash(dbPath) + "?" + q.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("restore: open %s for lock check: %w", dbPath, err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("restore: connect %s for lock check: %w", dbPath, err)
	}
	defer conn.Close()

	var curJournal string
	if err := conn.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&curJournal); err != nil {
		return fmt.Errorf("%w: cannot access %s (%v); stop `quipu serve` and close any open database connections before restoring", ErrDatabaseInUse, dbPath, err)
	}

	var lockMode string
	if err := conn.QueryRowContext(ctx, `PRAGMA locking_mode = EXCLUSIVE`).Scan(&lockMode); err != nil || !strings.EqualFold(lockMode, "exclusive") {
		return fmt.Errorf("%w: could not acquire exclusive lock on %s; stop `quipu serve` before restoring", ErrDatabaseInUse, dbPath)
	}
	if _, err := conn.ExecContext(ctx, `BEGIN EXCLUSIVE`); err != nil {
		return fmt.Errorf("%w: %s is locked by another connection; stop `quipu serve` before restoring", ErrDatabaseInUse, dbPath)
	}
	_, _ = conn.ExecContext(ctx, `COMMIT`)

	// In WAL mode, an idle open connection holds the shared DMS lock on the
	// -shm file even when no transaction is active. Switching journal_mode off
	// WAL fails with SQLITE_BUSY if any other connection has the database open.
	if strings.EqualFold(curJournal, "wal") {
		var newJournal string
		if err := conn.QueryRowContext(ctx, `PRAGMA journal_mode = DELETE`).Scan(&newJournal); err != nil || !strings.EqualFold(newJournal, "delete") {
			return fmt.Errorf("%w: %s is open in another process (stop `quipu serve` before restoring)", ErrDatabaseInUse, dbPath)
		}
	}
	return nil
}

func backupLiveForRestore(ctx context.Context, dbPath, dest string) error {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(2000)")
	dsn := "file:" + filepath.ToSlash(dbPath) + "?" + q.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	if _, err := db.ExecContext(ctx, `VACUUM INTO '`+strings.ReplaceAll(dest, "'", "''")+`'`); err != nil {
		_ = os.Remove(dest)
		return err
	}
	if err := os.Chmod(dest, 0o600); err != nil {
		_ = os.Remove(dest)
		return err
	}
	return nil
}

func copyReaderPrivate(r io.Reader, dest string) error {
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		_ = os.Remove(dest)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(dest)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(dest)
		return err
	}
	return os.Chmod(dest, 0o600)
}

func copyFilePrivate(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return copyReaderPrivate(in, dest)
}

func replaceFilePrivate(src, dest string) error {
	dir := filepath.Dir(dest)
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.%s.tmp", filepath.Base(dest), randomHex(8)))
	if err := copyFilePrivate(src, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Chmod(dest, 0o600)
}
