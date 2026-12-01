package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Sentinel errors returned by Backup and Restore.
var (
	// ErrDatabaseInUse is returned by Restore when the target database is
	// open or locked by another process (such as `quipu serve`).
	ErrDatabaseInUse = errors.New("database is in use")
	// ErrNotQuipuDB is returned by Restore when the source file is not a
	// valid Quipu SQLite database or backup archive.
	ErrNotQuipuDB = errors.New("not a valid Quipu database")
	// ErrNewerSchema is returned by Restore when the backup contains
	// migrations unknown to the current Quipu binary.
	ErrNewerSchema = errors.New("backup schema is newer than this quipu binary")
	// ErrSecretKeyMissing is returned by Backup when IncludeSecretKey is
	// requested but <home>/secret.key does not exist.
	ErrSecretKeyMissing = errors.New("secret.key not found")
	// ErrDestinationExists is returned by Backup when an explicit output file
	// already exists and Overwrite is false.
	ErrDestinationExists = errors.New("backup destination already exists")
)

// Format identifies the backup artifact encoding.
type Format string

const (
	FormatSQLite     Format = "sqlite"
	FormatGzip       Format = "sqlite+gzip"
	FormatBundle     Format = "bundle"
	FormatBundleGzip Format = "bundle+gzip"
)

const (
	fileTimeLayout = "20060102T150405Z"
	bundleFormatV1 = "quipu-backup-v1"
	bundleDBName   = "quipu.db"
	bundleKeyName  = provider.SecretKeyFile
	bundleManifest = "manifest.json"
)

type bundleMetadata struct {
	Format            string    `json:"format"`
	CreatedAt         time.Time `json:"created_at"`
	SchemaVersion     string    `json:"schema_version"`
	IncludesSecretKey bool      `json:"includes_secret_key"`
}

// BackupOptions configures Backup.
type BackupOptions struct {
	// Store reuses an already-open store (e.g. from `quipu serve`). When nil,
	// Backup opens cfg.DBPath() with SkipMigrate: true.
	Store *store.Store
	// Out is the output file path, a directory path (writes a timestamped
	// filename inside it), or empty (writes a timestamped filename into
	// cfg.BackupDir()).
	Out string
	// Compress gzip-compresses the backup output.
	Compress bool
	// IncludeSecretKey bundles <home>/secret.key alongside the database in a
	// tar (or tar.gz) archive. Default is false: keep secret.key backed up
	// separately whenever possible.
	IncludeSecretKey bool
	// Overwrite allows replacing an existing file at an explicit Out path.
	Overwrite bool
	// RecordStatus updates <home>/backup-status.json on completion.
	RecordStatus bool
	// Source identifies the backup trigger ("manual" by default, or "scheduled").
	Source string
	// NamePrefix overrides the generated filename prefix when Out is empty or
	// a directory (defaults to "quipu").
	NamePrefix string
	// Now overrides the clock (defaults to time.Now).
	Now func() time.Time
}

// BackupResult describes a completed backup.
type BackupResult struct {
	Path              string    `json:"path"`
	Format            Format    `json:"format"`
	SizeBytes         int64     `json:"size_bytes"`
	SchemaVersion     string    `json:"schema_version"`
	Compressed        bool      `json:"compressed"`
	IncludesSecretKey bool      `json:"includes_secret_key"`
	SecretKeyEnvSet   bool      `json:"secret_key_env_set,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	DurationMS        int64     `json:"duration_ms"`
}

// Backup creates an online-safe snapshot of the SQLite database (safe while
// `quipu serve` is running) with file mode 0600.
func Backup(ctx context.Context, cfg *config.Config, opts BackupOptions) (*BackupResult, error) {
	if cfg == nil {
		return nil, errors.New("backup: config is nil")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	start := nowFn().UTC()
	source := opts.Source
	if source == "" {
		source = "manual"
	}

	res, err := runBackup(ctx, cfg, opts, start)
	if opts.RecordStatus {
		_ = recordStatus(cfg.Home, source, res, -1, err, nowFn().UTC())
	}
	return res, err
}

func runBackup(ctx context.Context, cfg *config.Config, opts BackupOptions, start time.Time) (*BackupResult, error) {
	format := chooseFormat(opts.Compress, opts.IncludeSecretKey)
	dest, err := resolveBackupDest(cfg, opts, format, start)
	if err != nil {
		return nil, err
	}
	if !opts.Overwrite {
		if _, err := os.Stat(dest); err == nil {
			return nil, fmt.Errorf("%w: %s", ErrDestinationExists, dest)
		}
	}

	secretEnvSet := strings.TrimSpace(os.Getenv(provider.SecretKeyEnv)) != ""
	var secretKeyBytes []byte
	if opts.IncludeSecretKey {
		keyPath := filepath.Join(cfg.Home, provider.SecretKeyFile)
		b, err := os.ReadFile(keyPath)
		if errors.Is(err, os.ErrNotExist) {
			if secretEnvSet {
				return nil, fmt.Errorf("%w at %s (%s is set in the environment; back up that environment variable separately or write it to %s)",
					ErrSecretKeyMissing, keyPath, provider.SecretKeyEnv, keyPath)
			}
			return nil, fmt.Errorf("%w at %s (omit --include-secret-key if no secret key has been created yet)",
				ErrSecretKeyMissing, keyPath)
		}
		if err != nil {
			return nil, fmt.Errorf("backup: read %s: %w", keyPath, err)
		}
		secretKeyBytes = b
	}

	st := opts.Store
	if st == nil {
		dbPath := cfg.DBPath()
		if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("backup: database %s does not exist (run `quipu init` first)", dbPath)
		} else if err != nil {
			return nil, fmt.Errorf("backup: stat %s: %w", dbPath, err)
		}
		opened, err := store.Open(ctx, dbPath, store.Options{
			SkipMigrate: true,
			BusyTimeout: cfg.Database.BusyTimeout.D(),
		})
		if err != nil {
			return nil, fmt.Errorf("backup: open database: %w", err)
		}
		defer opened.Close()
		st = opened
	}

	schemaVersion, err := st.SchemaVersion(ctx)
	if err != nil {
		return nil, fmt.Errorf("backup: read schema version: %w", err)
	}

	destDir := filepath.Dir(dest)
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return nil, fmt.Errorf("backup: create output directory %s: %w", destDir, err)
	}

	// Stage the consistent SQLite snapshot in destDir so the final rename is
	// atomic on the same filesystem. VACUUM INTO requires the target path not
	// to exist beforehand.
	rawSnap := filepath.Join(destDir, fmt.Sprintf(".quipu-backup-raw-%d-%s.tmp", os.Getpid(), randomHex(8)))
	defer func() { _ = os.Remove(rawSnap) }()

	if err := st.Backup(ctx, rawSnap); err != nil {
		return nil, fmt.Errorf("backup: snapshot database: %w", err)
	}

	var finalTemp string
	switch format {
	case FormatSQLite:
		finalTemp = rawSnap
	case FormatGzip:
		finalTemp = filepath.Join(destDir, fmt.Sprintf(".quipu-backup-gz-%d-%s.tmp", os.Getpid(), randomHex(8)))
		defer func() { _ = os.Remove(finalTemp) }()
		if err := gzipFile(rawSnap, finalTemp); err != nil {
			return nil, fmt.Errorf("backup: compress snapshot: %w", err)
		}
	case FormatBundle, FormatBundleGzip:
		finalTemp = filepath.Join(destDir, fmt.Sprintf(".quipu-backup-bundle-%d-%s.tmp", os.Getpid(), randomHex(8)))
		defer func() { _ = os.Remove(finalTemp) }()
		meta := bundleMetadata{
			Format:            bundleFormatV1,
			CreatedAt:         start,
			SchemaVersion:     schemaVersion,
			IncludesSecretKey: true,
		}
		if err := writeBundle(finalTemp, rawSnap, secretKeyBytes, meta, opts.Compress); err != nil {
			return nil, fmt.Errorf("backup: write bundle: %w", err)
		}
	}

	if err := os.Chmod(finalTemp, 0o600); err != nil {
		return nil, fmt.Errorf("backup: chmod %s: %w", finalTemp, err)
	}
	if !opts.Overwrite {
		if _, err := os.Stat(dest); err == nil {
			return nil, fmt.Errorf("%w: %s", ErrDestinationExists, dest)
		}
	}
	if err := os.Rename(finalTemp, dest); err != nil {
		return nil, fmt.Errorf("backup: move backup into place: %w", err)
	}
	if err := os.Chmod(dest, 0o600); err != nil {
		return nil, fmt.Errorf("backup: chmod %s: %w", dest, err)
	}

	info, err := os.Stat(dest)
	if err != nil {
		return nil, fmt.Errorf("backup: stat %s: %w", dest, err)
	}

	dur := time.Since(start)
	if opts.Now != nil {
		dur = opts.Now().UTC().Sub(start)
	}
	if dur < 0 {
		dur = 0
	}

	return &BackupResult{
		Path:              dest,
		Format:            format,
		SizeBytes:         info.Size(),
		SchemaVersion:     schemaVersion,
		Compressed:        opts.Compress,
		IncludesSecretKey: opts.IncludeSecretKey,
		SecretKeyEnvSet:   secretEnvSet,
		CreatedAt:         start,
		DurationMS:        dur.Milliseconds(),
	}, nil
}

func chooseFormat(compress, includeSecretKey bool) Format {
	switch {
	case includeSecretKey && compress:
		return FormatBundleGzip
	case includeSecretKey:
		return FormatBundle
	case compress:
		return FormatGzip
	default:
		return FormatSQLite
	}
}

func formatExtension(f Format) string {
	switch f {
	case FormatGzip:
		return ".db.gz"
	case FormatBundle:
		return ".tar"
	case FormatBundleGzip:
		return ".tar.gz"
	default:
		return ".db"
	}
}

func resolveBackupDest(cfg *config.Config, opts BackupOptions, f Format, at time.Time) (string, error) {
	prefix := opts.NamePrefix
	if prefix == "" {
		prefix = "quipu"
	}
	ext := formatExtension(f)
	out := strings.TrimSpace(opts.Out)
	if out == "" {
		return uniqueTimestampedPath(cfg.BackupDir(), prefix, at, ext), nil
	}
	if strings.HasSuffix(out, "/") || strings.HasSuffix(out, string(os.PathSeparator)) {
		return uniqueTimestampedPath(out, prefix, at, ext), nil
	}
	if st, err := os.Stat(out); err == nil && st.IsDir() {
		return uniqueTimestampedPath(out, prefix, at, ext), nil
	}
	return out, nil
}

func uniqueTimestampedPath(dir, prefix string, at time.Time, ext string) string {
	ts := at.UTC().Format(fileTimeLayout)
	base := fmt.Sprintf("%s-%s%s", prefix, ts, ext)
	cand := filepath.Join(dir, base)
	if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
		return cand
	}
	for i := 1; i <= 99; i++ {
		cand = filepath.Join(dir, fmt.Sprintf("%s-%s-%02d%s", prefix, ts, i, ext))
		if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
			return cand
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%s-%s%s", prefix, ts, randomHex(4), ext))
}

func gzipFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	gw := gzip.NewWriter(out)
	if _, err := io.Copy(gw, in); err != nil {
		gw.Close()
		out.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func writeBundle(dst, dbPath string, secretKey []byte, meta bundleMetadata, compress bool) error {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	var (
		w  io.Writer = out
		gw *gzip.Writer
	)
	if compress {
		gw = gzip.NewWriter(out)
		w = gw
	}
	tw := tar.NewWriter(w)

	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		tw.Close()
		if gw != nil {
			gw.Close()
		}
		out.Close()
		return err
	}
	metaBytes = append(metaBytes, '\n')

	if err := writeTarBytes(tw, bundleManifest, metaBytes, meta.CreatedAt); err != nil {
		tw.Close()
		if gw != nil {
			gw.Close()
		}
		out.Close()
		return err
	}
	if err := writeTarFile(tw, bundleDBName, dbPath, meta.CreatedAt); err != nil {
		tw.Close()
		if gw != nil {
			gw.Close()
		}
		out.Close()
		return err
	}
	if err := writeTarBytes(tw, bundleKeyName, secretKey, meta.CreatedAt); err != nil {
		tw.Close()
		if gw != nil {
			gw.Close()
		}
		out.Close()
		return err
	}

	if err := tw.Close(); err != nil {
		if gw != nil {
			gw.Close()
		}
		out.Close()
		return err
	}
	if gw != nil {
		if err := gw.Close(); err != nil {
			out.Close()
			return err
		}
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func writeTarBytes(tw *tar.Writer, name string, data []byte, modTime time.Time) error {
	hdr := &tar.Header{
		Name:    name,
		Mode:    0o600,
		Size:    int64(len(data)),
		ModTime: modTime,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

func writeTarFile(tw *tar.Writer, name, srcPath string, modTime time.Time) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	hdr := &tar.Header{
		Name:    name,
		Mode:    0o600,
		Size:    info.Size(),
		ModTime: modTime,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}
