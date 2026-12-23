package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
)

func setupTestEnv(t *testing.T) (*config.Config, *store.Store, *domain.User, *domain.Project) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	cfg, err := config.Load(config.Options{Home: home, Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, cfg.DBPath(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	u := &domain.User{ID: "u1", Username: "alice", DisplayName: "Alice", IsAdmin: true}
	if err := st.CreateUser(ctx, u, ""); err != nil {
		t.Fatal(err)
	}
	p := &domain.Project{ID: "p1", Name: "alpha", Kind: domain.ProjectPersonal, OwnerUserID: u.ID}
	if err := st.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	m := &domain.Memory{
		ID: "m1", ProjectID: p.ID, Kind: domain.KindFact, Mode: domain.ModeAuto,
		Status: domain.StatusActive, Trust: domain.TrustHuman,
		Content: "initial memory content", ContentHash: "hash1",
		CreatedBy: domain.Actor{Type: domain.ActorUser, ID: u.ID},
		Version:   1, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.InsertMemory(ctx, m); err != nil {
		t.Fatal(err)
	}
	return cfg, st, u, p
}

func TestOnlineBackupConcurrentWritesAndPermissions(t *testing.T) {
	ctx := context.Background()
	cfg, st, u, p := setupTestEnv(t)

	// Concurrently write memories while running online backups via separate CLI-style opens.
	stop := make(chan struct{})
	var written atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			id := fmt.Sprintf("mc-%d", i)
			now := time.Now().UTC()
			m := &domain.Memory{
				ID: id, ProjectID: p.ID, Kind: domain.KindNote, Mode: domain.ModeAuto,
				Status: domain.StatusActive, Trust: domain.TrustHuman,
				Content: fmt.Sprintf("concurrent write %d", i), ContentHash: fmt.Sprintf("h-%d", i),
				CreatedBy: domain.Actor{Type: domain.ActorUser, ID: u.ID},
				Version:   1, CreatedAt: now, UpdatedAt: now,
			}
			if err := st.InsertMemory(ctx, m); err != nil {
				return
			}
			written.Add(1)
		}
	}()

	// Wait for at least a few concurrent writes before taking snapshots.
	deadline := time.Now().Add(2 * time.Second)
	for written.Load() < 5 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	outPath := filepath.Join(t.TempDir(), "snap.db")
	res, err := Backup(ctx, cfg, BackupOptions{
		Out:          outPath,
		RecordStatus: true,
	})
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatalf("online backup failed: %v", err)
	}
	if res.Path != outPath || res.Format != FormatSQLite || res.Compressed || res.IncludesSecretKey {
		t.Fatalf("unexpected backup result: %+v", res)
	}
	if res.SizeBytes == 0 || res.SchemaVersion == "" {
		t.Fatalf("expected non-zero size and schema version: %+v", res)
	}

	fi, err := os.Stat(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("backup file mode = %o, want 0600", perm)
	}

	// Verify the backup is a consistent, readable Quipu database.
	bk, err := store.Open(ctx, outPath, store.Options{SkipMigrate: true})
	if err != nil {
		t.Fatalf("open backup db: %v", err)
	}
	defer bk.Close()
	var integrity string
	if err := bk.QueryRow(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("backup integrity = %q, err = %v", integrity, err)
	}
	var count int
	if err := bk.QueryRow(ctx, `SELECT count(*) FROM memories`).Scan(&count); err != nil || count < 1 {
		t.Fatalf("backup memories count = %d, err = %v", count, err)
	}

	// Status file was recorded with mode 0600.
	stInfo, err := os.Stat(StatusPath(cfg.Home))
	if err != nil {
		t.Fatal(err)
	}
	if perm := stInfo.Mode().Perm(); perm != 0o600 {
		t.Errorf("status file mode = %o, want 0600", perm)
	}
	status, err := ReadStatus(cfg.Home)
	if err != nil || status == nil || !status.LastOK || status.LastSuccessPath != outPath {
		t.Errorf("unexpected status: %+v, err=%v", status, err)
	}
}

func TestBackupGzipAndSecretKeyBundle(t *testing.T) {
	ctx := context.Background()
	cfg, st, _, _ := setupTestEnv(t)

	// Without secret.key on disk, --include-secret-key must fail with ErrSecretKeyMissing.
	_, err := Backup(ctx, cfg, BackupOptions{
		Store:            st,
		Out:              filepath.Join(t.TempDir(), "missing-key.tar"),
		IncludeSecretKey: true,
	})
	if !errors.Is(err, ErrSecretKeyMissing) {
		t.Fatalf("expected ErrSecretKeyMissing, got %v", err)
	}

	// Create secret.key (as provider.LoadSecretBox does on first secret save).
	box, err := provider.LoadSecretBox(cfg.Home, func(string) string { return "" }, true)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal([]byte("super-secret-token"), []byte("llm"))
	if err != nil {
		t.Fatal(err)
	}

	// Default backup (gzipped, no secret key) must NOT include secret.key.
	gzDir := t.TempDir()
	gzRes, err := Backup(ctx, cfg, BackupOptions{
		Store:    st,
		Out:      gzDir,
		Compress: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gzRes.Format != FormatGzip || gzRes.IncludesSecretKey || !strings.HasSuffix(gzRes.Path, ".db.gz") {
		t.Fatalf("unexpected gzip result: %+v", gzRes)
	}
	if fi, err := os.Stat(gzRes.Path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("gzip backup mode = %v, err = %v", fi.Mode().Perm(), err)
	}

	// Opt-in secret.key bundle (tar.gz) includes quipu.db + secret.key + manifest.json with 0600 permissions.
	bundleDir := t.TempDir()
	bundleRes, err := Backup(ctx, cfg, BackupOptions{
		Store:            st,
		Out:              bundleDir,
		Compress:         true,
		IncludeSecretKey: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if bundleRes.Format != FormatBundleGzip || !bundleRes.IncludesSecretKey || !strings.HasSuffix(bundleRes.Path, ".tar.gz") {
		t.Fatalf("unexpected bundle result: %+v", bundleRes)
	}
	if fi, err := os.Stat(bundleRes.Path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("bundle mode = %v, err = %v", fi.Mode().Perm(), err)
	}

	// Inspect tar.gz entries directly.
	f, err := os.Open(bundleRes.Path)
	if err != nil {
		t.Fatal(err)
	}
	gr, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		t.Fatal(err)
	}
	tr := tar.NewReader(gr)
	entries := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		entries[hdr.Name] = true
		if hdr.Mode != 0o600 {
			t.Errorf("tar entry %s mode = %o, want 0600", hdr.Name, hdr.Mode)
		}
	}
	gr.Close()
	f.Close()
	for _, want := range []string{bundleDBName, bundleKeyName, bundleManifest} {
		if !entries[want] {
			t.Errorf("missing tar entry %s (got %v)", want, entries)
		}
	}

	// Restore bundle into a brand-new home and verify secret.key decrypts the sealed value!
	newHome := t.TempDir()
	newCfg, err := config.Load(config.Options{Home: newHome, Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	restRes, err := Restore(ctx, newCfg, RestoreOptions{Source: bundleRes.Path})
	if err != nil {
		t.Fatalf("restore bundle failed: %v", err)
	}
	if restRes.Format != FormatBundleGzip || !restRes.SecretKeyRestored {
		t.Fatalf("unexpected restore result: %+v", restRes)
	}
	keyInfo, err := os.Stat(filepath.Join(newHome, provider.SecretKeyFile))
	if err != nil || keyInfo.Mode().Perm() != 0o600 {
		t.Fatalf("restored secret.key mode = %v, err = %v", keyInfo.Mode().Perm(), err)
	}
	restoredBox, err := provider.LoadSecretBox(newHome, func(string) string { return "" }, false)
	if err != nil {
		t.Fatal(err)
	}
	pt, err := restoredBox.Open(sealed, []byte("llm"))
	if err != nil || string(pt) != "super-secret-token" {
		t.Fatalf("decrypt with restored key: %q, err=%v", string(pt), err)
	}
}

func TestRestoreRefusesDatabaseInUse(t *testing.T) {
	ctx := context.Background()
	cfg, st, _, _ := setupTestEnv(t)

	// Take a valid backup while st is open.
	bkPath := filepath.Join(t.TempDir(), "good.db")
	if _, err := Backup(ctx, cfg, BackupOptions{Store: st, Out: bkPath}); err != nil {
		t.Fatal(err)
	}

	// Case 1: CheckServer probe reports running server.
	_, err := Restore(ctx, cfg, RestoreOptions{
		Source: bkPath,
		CheckServer: func(context.Context) (bool, string) {
			return true, "http://127.0.0.1:7737"
		},
	})
	if !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("expected ErrDatabaseInUse from CheckServer, got %v", err)
	}

	// Case 2: Live open connection (st is still open, even idle in WAL mode).
	_, err = Restore(ctx, cfg, RestoreOptions{Source: bkPath})
	if !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("expected ErrDatabaseInUse with open idle store, got %v", err)
	}

	// Case 3: Active write transaction on st.
	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Restore(ctx, cfg, RestoreOptions{Source: bkPath})
	_ = tx.Rollback()
	if !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("expected ErrDatabaseInUse with active tx, got %v", err)
	}
}

func TestRestoreRejectsInvalidAndNewerSchema(t *testing.T) {
	ctx := context.Background()
	cfg, st, _, _ := setupTestEnv(t)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	tmp := t.TempDir()

	// 1. Plain non-SQLite text file.
	textFile := filepath.Join(tmp, "not-a-db.txt")
	if err := os.WriteFile(textFile, []byte("hello world, definitely not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, cfg, RestoreOptions{Source: textFile}); !errors.Is(err, ErrNotQuipuDB) {
		t.Fatalf("text file: want ErrNotQuipuDB, got %v", err)
	}

	// 2. Valid SQLite database that is NOT a Quipu database.
	otherDB := filepath.Join(tmp, "other.db")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(otherDB))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE widgets(id INT)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Restore(ctx, cfg, RestoreOptions{Source: otherDB}); !errors.Is(err, ErrNotQuipuDB) {
		t.Fatalf("non-quipu sqlite: want ErrNotQuipuDB, got %v", err)
	}

	// 3. Valid Quipu database with a migration newer than this binary (e.g. 9999).
	newerDB := filepath.Join(tmp, "newer.db")
	if err := copyFilePrivate(cfg.DBPath(), newerDB); err != nil {
		t.Fatal(err)
	}
	ndb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(newerDB))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ndb.Exec(`INSERT INTO schema_migrations(version, name, checksum, applied_at)
		VALUES ('9999', 'future_feature', 'deadbeef', '2027-01-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	ndb.Close()
	if _, err := Restore(ctx, cfg, RestoreOptions{Source: newerDB}); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("newer schema: want ErrNewerSchema, got %v", err)
	}

	// 4. Malicious tar with path traversal.
	evilTar := filepath.Join(tmp, "evil.tar")
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "../escape.db", Mode: 0o600, Size: 3})
	_, _ = tw.Write([]byte("bad"))
	_ = tw.Close()
	if err := os.WriteFile(evilTar, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, cfg, RestoreOptions{Source: evilTar}); !errors.Is(err, ErrNotQuipuDB) {
		t.Fatalf("evil tar: want ErrNotQuipuDB, got %v", err)
	}
}

func TestRestorePreBackupRollForwardAndReadWrite(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	cfg, err := config.Load(config.Options{Home: home, Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Index.Backend = "qdrant"
	cfg.Index.QdrantURL = "http://127.0.0.1:6333"

	// Create current live DB with a distinct memory ("current-live-data").
	live, err := store.Open(ctx, cfg.DBPath(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	u := &domain.User{ID: "u1", Username: "alice", DisplayName: "Alice", IsAdmin: true}
	if err := live.CreateUser(ctx, u, ""); err != nil {
		t.Fatal(err)
	}
	p := &domain.Project{ID: "p1", Name: "alpha", Kind: domain.ProjectPersonal, OwnerUserID: u.ID}
	if err := live.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := live.InsertMemory(ctx, &domain.Memory{
		ID: "m-live", ProjectID: p.ID, Kind: domain.KindFact, Mode: domain.ModeAuto,
		Status: domain.StatusActive, Trust: domain.TrustHuman,
		Content: "current-live-data", ContentHash: "hlive",
		CreatedBy: domain.Actor{Type: domain.ActorUser, ID: u.ID},
		Version:   1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := live.Close(); err != nil {
		t.Fatal(err)
	}

	// Build an older-schema backup (missing the newest migration, e.g. 0080)
	// and gzip-compress it so we test both gzip extraction and roll-forward.
	oldDBPath := filepath.Join(t.TempDir(), "old.db")
	oldSt, err := store.Open(ctx, oldDBPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := oldSt.CreateUser(ctx, u, ""); err != nil {
		t.Fatal(err)
	}
	if err := oldSt.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := oldSt.InsertMemory(ctx, &domain.Memory{
		ID: "m-backup", ProjectID: p.ID, Kind: domain.KindFact, Mode: domain.ModeAuto,
		Status: domain.StatusActive, Trust: domain.TrustHuman,
		Content: "from-older-backup", ContentHash: "hold",
		CreatedBy: domain.Actor{Type: domain.ActorUser, ID: u.ID},
		Version:   1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate an older schema by dropping tables/indexes added in >= 0080 and deleting their schema_migrations rows.
	for _, stmt := range []string{
		`DROP INDEX IF EXISTS memories_source_session`,
		`DROP INDEX IF EXISTS memories_excerpt_expires`,
		`DROP TABLE IF EXISTS web_session_security`,
		`DROP TABLE IF EXISTS user_recovery_codes`,
		`DROP TABLE IF EXISTS user_totp`,
		`DROP TABLE IF EXISTS instance_settings`,
		`DROP TABLE IF EXISTS extraction_leases`,
		`DROP TABLE IF EXISTS local_login_tickets`,
		`DROP TABLE IF EXISTS session_summaries`,
		`DROP TABLE IF EXISTS session_summaries_fts`,
		`DROP TABLE IF EXISTS session_skills`,
		`DROP TABLE IF EXISTS session_context`,
		`DROP TABLE IF EXISTS context_snapshots`,
		`DROP TABLE IF EXISTS job_schedules`,
		`DELETE FROM schema_migrations WHERE version >= '0080'`,
	} {
		if _, err := oldSt.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	// Also drop columns added by >= 0080 migrations so roll-forward applies cleanly.
	for _, stmt := range []string{
		`ALTER TABLE users DROP COLUMN must_change_password`,
		`ALTER TABLE sessions DROP COLUMN commit_sha`,
		`ALTER TABLE memories DROP COLUMN source_commit`,
		`ALTER TABLE memories DROP COLUMN source_excerpt_expires_at`,
	} {
		if _, err := oldSt.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	// Compress oldDBPath to .db.gz.
	snapRaw := filepath.Join(t.TempDir(), "snap-old.db")
	if err := oldSt.Backup(ctx, snapRaw); err != nil {
		t.Fatal(err)
	}
	oldSt.Close()

	gzPath := filepath.Join(t.TempDir(), "snap-old.db.gz")
	if err := gzipFile(snapRaw, gzPath); err != nil {
		t.Fatal(err)
	}

	res, err := Restore(ctx, cfg, RestoreOptions{Source: gzPath})
	if err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	if res.Format != FormatGzip {
		t.Errorf("format = %q, want %q", res.Format, FormatGzip)
	}
	if !res.QdrantBackend {
		t.Errorf("expected QdrantBackend = true")
	}
	if res.PreRestoreBackup == "" {
		t.Fatal("expected pre-restore safety backup")
	}
	if fi, err := os.Stat(res.PreRestoreBackup); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("pre-restore backup mode = %v, err = %v", fi.Mode().Perm(), err)
	}
	if len(res.MigrationsApplied) != 9 || !strings.HasPrefix(res.MigrationsApplied[0], "0080_") || !strings.HasPrefix(res.MigrationsApplied[1], "0081_") || !strings.HasPrefix(res.MigrationsApplied[2], "0110_") || !strings.HasPrefix(res.MigrationsApplied[3], "0140_") || !strings.HasPrefix(res.MigrationsApplied[4], "0160_") || !strings.HasPrefix(res.MigrationsApplied[5], "0170_") || !strings.HasPrefix(res.MigrationsApplied[6], "0171_") || !strings.HasPrefix(res.MigrationsApplied[7], "0172_") || !strings.HasPrefix(res.MigrationsApplied[8], "0190_") {
		t.Errorf("expected 0080+0081+0110+0140+0160+0170+0171+0172+0190 roll-forward migrations, got %v", res.MigrationsApplied)
	}
	if res.SchemaVersionBefore >= res.SchemaVersionAfter {
		t.Errorf("expected schema version advance: before=%q after=%q", res.SchemaVersionBefore, res.SchemaVersionAfter)
	}

	// Verify pre-restore backup kept the previous live data.
	preSt, err := store.Open(ctx, res.PreRestoreBackup, store.Options{SkipMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	var liveContent string
	if err := preSt.QueryRow(ctx, `SELECT content FROM memories WHERE id = 'm-live'`).Scan(&liveContent); err != nil || liveContent != "current-live-data" {
		t.Errorf("pre-restore backup missing live memory: %q %v", liveContent, err)
	}
	preSt.Close()

	// Verify restored DB has backup data and supports normal read/write.
	reopened, err := store.Open(ctx, cfg.DBPath(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var restoredContent string
	if err := reopened.QueryRow(ctx, `SELECT content FROM memories WHERE id = 'm-backup'`).Scan(&restoredContent); err != nil || restoredContent != "from-older-backup" {
		t.Errorf("restored db content = %q, err = %v", restoredContent, err)
	}
	if err := reopened.InsertMemory(ctx, &domain.Memory{
		ID: "m-after-restore", ProjectID: p.ID, Kind: domain.KindNote, Mode: domain.ModeAuto,
		Status: domain.StatusActive, Trust: domain.TrustHuman,
		Content: "written after restore", ContentHash: "hafter",
		CreatedBy: domain.Actor{Type: domain.ActorUser, ID: u.ID},
		Version:   1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("write after restore failed: %v", err)
	}
}

func TestScheduledRunnerRetentionAuditAndFailureStatus(t *testing.T) {
	ctx := context.Background()
	cfg, st, _, _ := setupTestEnv(t)
	cfg.Backup.Schedule = "daily"
	cfg.Backup.Keep = 2
	cfg.Backup.Compress = true

	// Put a manual backup in the same directory; retention must NOT delete it.
	if err := os.MkdirAll(cfg.BackupDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	manualPath := filepath.Join(cfg.BackupDir(), "quipu-20260101T000000Z.db")
	if err := os.WriteFile(manualPath, []byte("manual"), 0o600); err != nil {
		t.Fatal(err)
	}

	curTime := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	runner, err := NewRunner(st, cfg, logger, WithClock(func() time.Time { return curTime }))
	if err != nil {
		t.Fatal(err)
	}

	// Run 4 scheduled snapshots at distinct timestamps; keep = 2.
	var lastRes *SnapshotResult
	for i := 0; i < 4; i++ {
		curTime = curTime.Add(24 * time.Hour)
		res, err := runner.RunOnce(ctx)
		if err != nil {
			t.Fatalf("run %d failed: %v", i, err)
		}
		lastRes = res
		if fi, err := os.Stat(res.Path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("snapshot %d mode = %v, err = %v", i, fi.Mode().Perm(), err)
		}
	}

	listed, err := ListScheduled(cfg.BackupDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 {
		t.Fatalf("retained scheduled snapshots = %d (%v), want 2", len(listed), listed)
	}
	if listed[0] != lastRes.Path {
		t.Errorf("newest snapshot = %q, want %q", listed[0], lastRes.Path)
	}
	if _, err := os.Stat(manualPath); err != nil {
		t.Errorf("manual backup was deleted by scheduled retention: %v", err)
	}

	status, err := ReadStatus(cfg.Home)
	if err != nil || status == nil || !status.LastOK || status.RetainedCount != 2 || status.LastSource != "scheduled" {
		t.Fatalf("unexpected status after success: %+v, err=%v", status, err)
	}

	// Verify audit entries were recorded for successes.
	audits, err := st.ListAudit(ctx, store.AuditFilter{Actions: []string{auditSucceeded}})
	if err != nil {
		t.Fatal(err)
	}
	if len(audits) != 4 {
		t.Errorf("expected 4 success audit entries, got %d", len(audits))
	}

	// Simulate failure: point Backup.Dir to a regular file path so MkdirAll fails.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Backup.Dir = blocker
	curTime = curTime.Add(24 * time.Hour)
	if _, err := runner.RunOnce(ctx); err == nil {
		t.Fatal("expected scheduled backup failure when backup dir is a file")
	}

	// Status should now show LastOK=false, LastError populated, AND still preserve LastSuccessAt/LastSuccessPath!
	failStatus, err := ReadStatus(cfg.Home)
	if err != nil || failStatus == nil {
		t.Fatalf("read status after failure: %+v, err=%v", failStatus, err)
	}
	if failStatus.LastOK || failStatus.LastError == "" || failStatus.LastErrorAt == nil {
		t.Errorf("expected failure status fields set: %+v", failStatus)
	}
	if failStatus.LastSuccessPath != lastRes.Path || failStatus.LastSuccessAt == nil {
		t.Errorf("expected previous success preserved: %+v", failStatus)
	}

	// Failure audit entry was written.
	failAudits, err := st.ListAudit(ctx, store.AuditFilter{Actions: []string{auditFailed}})
	if err != nil {
		t.Fatal(err)
	}
	if len(failAudits) != 1 {
		t.Errorf("expected 1 failure audit entry, got %d", len(failAudits))
	}

	// Also verify background Run() loop executes with WithInterval and exits on context cancel.
	cfg.Backup.Dir = t.TempDir()
	runCtx, cancel := context.WithCancel(ctx)
	bgRunner, err := NewRunner(st, cfg, logger, WithInterval(15*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- bgRunner.Run(runCtx) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snaps, _ := ListScheduled(cfg.BackupDir())
		if len(snaps) >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run() exit err = %v, want context.Canceled", err)
	}
	snaps, err := ListScheduled(cfg.BackupDir())
	if err != nil || len(snaps) < 1 {
		t.Fatalf("expected background runner to create >= 1 snapshot, got %v (err=%v)", snaps, err)
	}
}

func TestBackupOverwriteDefaultDirAndUncompressedBundleReplaceKey(t *testing.T) {
	ctx := context.Background()
	cfg, st, _, _ := setupTestEnv(t)

	// Default Out == "" writes into cfg.BackupDir() with mode 0600.
	defRes, err := Backup(ctx, cfg, BackupOptions{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(defRes.Path) != cfg.BackupDir() || !strings.HasSuffix(defRes.Path, ".db") {
		t.Errorf("default backup path = %q, want under %q", defRes.Path, cfg.BackupDir())
	}

	// Explicit path refuses overwrite unless Overwrite is true.
	explicit := filepath.Join(t.TempDir(), "explicit.db")
	if _, err := Backup(ctx, cfg, BackupOptions{Store: st, Out: explicit}); err != nil {
		t.Fatal(err)
	}
	if _, err := Backup(ctx, cfg, BackupOptions{Store: st, Out: explicit}); !errors.Is(err, ErrDestinationExists) {
		t.Fatalf("expected ErrDestinationExists, got %v", err)
	}
	if _, err := Backup(ctx, cfg, BackupOptions{Store: st, Out: explicit, Overwrite: true}); err != nil {
		t.Fatalf("overwrite=true failed: %v", err)
	}

	// Uncompressed tar bundle (.tar) backup & restore over an existing secret.key backs up the old key.
	if _, err := provider.LoadSecretBox(cfg.Home, func(string) string { return "" }, true); err != nil {
		t.Fatal(err)
	}
	origKey, err := os.ReadFile(filepath.Join(cfg.Home, provider.SecretKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	tarPath := filepath.Join(t.TempDir(), "bundle.tar")
	tarRes, err := Backup(ctx, cfg, BackupOptions{Store: st, Out: tarPath, IncludeSecretKey: true, Compress: false})
	if err != nil {
		t.Fatal(err)
	}
	if tarRes.Format != FormatBundle || tarRes.Compressed || !tarRes.IncludesSecretKey {
		t.Fatalf("unexpected tar bundle result: %+v", tarRes)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// Replace secret.key on disk with a different valid key, then restore the tar bundle.
	if err := os.Remove(filepath.Join(cfg.Home, provider.SecretKeyFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.LoadSecretBox(cfg.Home, func(string) string { return "" }, true); err != nil {
		t.Fatal(err)
	}
	otherKey, err := os.ReadFile(filepath.Join(cfg.Home, provider.SecretKeyFile))
	if err != nil {
		t.Fatal(err)
	}

	restRes, err := Restore(ctx, cfg, RestoreOptions{Source: tarPath, NoPreBackup: true})
	if err != nil {
		t.Fatalf("restore tar bundle failed: %v", err)
	}
	if restRes.Format != FormatBundle || restRes.PreRestoreBackup != "" || !restRes.SecretKeyRestored || restRes.SecretKeyBackup == "" {
		t.Fatalf("unexpected restore result: %+v", restRes)
	}
	if gotKey, err := os.ReadFile(filepath.Join(cfg.Home, provider.SecretKeyFile)); err != nil || !bytes.Equal(gotKey, origKey) {
		t.Errorf("restored secret.key mismatch")
	}
	if bakKey, err := os.ReadFile(restRes.SecretKeyBackup); err != nil || !bytes.Equal(bakKey, otherKey) {
		t.Errorf("backed up secret.key mismatch")
	}
	if fi, err := os.Stat(restRes.SecretKeyBackup); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("secret.key backup mode = %v, err=%v", fi.Mode().Perm(), err)
	}
}
