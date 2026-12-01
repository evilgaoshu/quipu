package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/backup"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
)

func TestBackupRestoreCLI(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")
	t.Setenv(provider.SecretKeyEnv, "")

	code, out, errOut := run(t, "--home", home, "init", "--username", "tester")
	if code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}
	code, out, errOut = run(t, "--home", home, "agent", "create", "before-backup")
	if code != 0 {
		t.Fatalf("agent create: %d %s %s", code, out, errOut)
	}

	// 1. Default backup (writes to <home>/backups, reminds about secret.key).
	code, out, errOut = run(t, "--home", home, "backup")
	if code != 0 {
		t.Fatalf("backup default: %d %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "secret.key is NOT included") {
		t.Errorf("default backup output missing secret.key reminder:\n%s", out)
	}
	entries, err := os.ReadDir(filepath.Join(home, "backups"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("backups dir: entries=%d err=%v", len(entries), err)
	}
	defaultBackup := filepath.Join(home, "backups", entries[0].Name())
	if st, err := os.Stat(defaultBackup); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("default backup perms: %v %v", st, err)
	}

	// 2. Explicit --out + --gzip + --json, and overwrite protection.
	gzPath := filepath.Join(t.TempDir(), "snap.db.gz")
	code, out, errOut = run(t, "--home", home, "backup", "--out", gzPath, "--gzip", "--json")
	if code != 0 {
		t.Fatalf("backup --gzip --json: %d %s %s", code, out, errOut)
	}
	var bres backup.BackupResult
	if err := json.Unmarshal([]byte(out), &bres); err != nil {
		t.Fatalf("unmarshal backup json: %v\n%s", err, out)
	}
	if bres.Path != gzPath || bres.Format != backup.FormatGzip || !bres.Compressed || bres.IncludesSecretKey {
		t.Errorf("unexpected backup result: %+v", bres)
	}
	if st, err := os.Stat(gzPath); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("gz backup perms: %v %v", st, err)
	}
	// Refuses overwrite by default.
	code, _, errOut = run(t, "--home", home, "backup", "--out", gzPath, "--gzip")
	if code == 0 || !strings.Contains(errOut, "already exists") {
		t.Errorf("expected overwrite refusal, got %d %s", code, errOut)
	}
	// Succeeds with --overwrite.
	code, _, errOut = run(t, "--home", home, "backup", "--out", gzPath, "--gzip", "--overwrite")
	if code != 0 {
		t.Fatalf("backup --overwrite: %d %s", code, errOut)
	}

	// 3. Opt-in --include-secret-key creates bundle with explicit security warning.
	if _, err := provider.LoadSecretBox(home, func(string) string { return "" }, true); err != nil {
		t.Fatalf("create secret.key: %v", err)
	}
	origKey, err := os.ReadFile(filepath.Join(home, provider.SecretKeyFile))
	if err != nil {
		t.Fatalf("read secret.key: %v", err)
	}
	bundlePath := filepath.Join(t.TempDir(), "bundle.tar.gz")
	code, out, errOut = run(t, "--home", home, "backup", "--out", bundlePath, "--gzip", "--include-secret-key")
	if code != 0 {
		t.Fatalf("backup --include-secret-key: %d %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "WARNING:") || !strings.Contains(out, "secret.key") {
		t.Errorf("bundle backup missing security warning:\n%s", out)
	}
	if st, err := os.Stat(bundlePath); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("bundle perms: %v %v", st, err)
	}

	// Mutate DB and secret.key after backup.
	code, _, errOut = run(t, "--home", home, "agent", "create", "after-backup")
	if code != 0 {
		t.Fatalf("agent create after-backup: %d %s", code, errOut)
	}

	// 4. Restore from plain .db backup: creates pre-restore safety backup & reverts DB.
	code, out, errOut = run(t, "--home", home, "restore", defaultBackup)
	if code != 0 {
		t.Fatalf("restore default: %d %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "pre-restore backup:") || !strings.Contains(out, "restored:") {
		t.Errorf("restore output missing expected lines:\n%s", out)
	}
	code, out, errOut = run(t, "--home", home, "agent", "list")
	if code != 0 {
		t.Fatalf("agent list after restore: %d %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "before-backup") || strings.Contains(out, "after-backup") {
		t.Errorf("restored DB state wrong:\n%s", out)
	}
	// Verify post-restore writes work normally.
	code, _, errOut = run(t, "--home", home, "agent", "create", "post-restore-write")
	if code != 0 {
		t.Fatalf("post-restore write failed: %d %s", code, errOut)
	}

	// 5. Restore from .db.gz with --no-backup --json.
	code, out, errOut = run(t, "--home", home, "restore", gzPath, "--no-backup", "--json")
	if code != 0 {
		t.Fatalf("restore gz --json: %d %s %s", code, out, errOut)
	}
	var rres backup.RestoreResult
	if err := json.Unmarshal([]byte(out), &rres); err != nil {
		t.Fatalf("unmarshal restore json: %v\n%s", err, out)
	}
	if rres.Format != backup.FormatGzip || rres.PreRestoreBackup != "" || rres.SecretKeyRestored {
		t.Errorf("unexpected restore result: %+v", rres)
	}

	// 6. Restore from secret-key bundle restores secret.key and backs up previous key.
	if err := os.WriteFile(filepath.Join(home, provider.SecretKeyFile), []byte(strings.Repeat("0", 64)+"\n"), 0o600); err != nil {
		t.Fatalf("overwrite secret.key: %v", err)
	}
	code, out, errOut = run(t, "--home", home, "restore", bundlePath)
	if code != 0 {
		t.Fatalf("restore bundle: %d %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "secret key: restored") || !strings.Contains(out, "pre-restore secret key backup:") {
		t.Errorf("bundle restore output missing key messages:\n%s", out)
	}
	gotKey, err := os.ReadFile(filepath.Join(home, provider.SecretKeyFile))
	if err != nil || !bytes.Equal(gotKey, origKey) {
		t.Errorf("restored secret.key mismatch: err=%v", err)
	}
}

func TestRestoreRefusesRunningServerAndOpenDB(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")

	if code, _, errOut := run(t, "--home", home, "init", "--username", "tester"); code != 0 {
		t.Fatalf("init: %d %s", code, errOut)
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if code, _, errOut := run(t, "--home", home, "backup", "--out", snap); code != 0 {
		t.Fatalf("backup: %d %s", code, errOut)
	}

	// Running server probe returns 200 on /healthz -> must refuse.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	t.Setenv("QUIPU_SERVER_URL", srv.URL)

	code, _, errOut := run(t, "--home", home, "restore", snap)
	if code == 0 || !strings.Contains(errOut, "database is in use") || !strings.Contains(errOut, "quipu serve") {
		t.Errorf("expected running-server refusal, got %d %s", code, errOut)
	}

	// Server stopped, but another open store connection holds the DB -> must refuse.
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")
	st, err := store.Open(context.Background(), filepath.Join(home, "quipu.db"), store.Options{})
	if err != nil {
		t.Fatalf("open live store: %v", err)
	}
	defer st.Close()

	code, _, errOut = run(t, "--home", home, "restore", snap)
	if code == 0 || !strings.Contains(errOut, "database is in use") {
		t.Errorf("expected open-DB refusal, got %d %s", code, errOut)
	}
}

func TestRestoreRefusesInvalidAndNewerSchema(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")

	if code, _, errOut := run(t, "--home", home, "init", "--username", "tester"); code != 0 {
		t.Fatalf("init: %d %s", code, errOut)
	}

	// Non-Quipu file.
	badFile := filepath.Join(t.TempDir(), "not-a-db.txt")
	if err := os.WriteFile(badFile, []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := run(t, "--home", home, "restore", badFile)
	if code == 0 || !strings.Contains(errOut, "not a valid Quipu database") {
		t.Errorf("expected non-Quipu refusal, got %d %s", code, errOut)
	}

	// Newer schema backup.
	futureSnap := filepath.Join(t.TempDir(), "future.db")
	if code, _, errOut := run(t, "--home", home, "backup", "--out", futureSnap); code != 0 {
		t.Fatalf("backup: %d %s", code, errOut)
	}
	st, err := store.Open(context.Background(), futureSnap, store.Options{SkipMigrate: true})
	if err != nil {
		t.Fatalf("open snap: %v", err)
	}
	if _, err := st.Exec(context.Background(),
		`INSERT INTO schema_migrations(version, name, checksum, applied_at) VALUES (9999, '9999_future.sql', 'deadbeef', '2099-01-01T00:00:00Z')`); err != nil {
		st.Close()
		t.Fatalf("insert future migration: %v", err)
	}
	st.Close()

	code, _, errOut = run(t, "--home", home, "restore", futureSnap)
	if code == 0 || !strings.Contains(errOut, "newer") {
		t.Errorf("expected newer-schema refusal, got %d %s", code, errOut)
	}
}

func TestRestoreQdrantNotice(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")

	if code, _, errOut := run(t, "--home", home, "init", "--username", "tester"); code != 0 {
		t.Fatalf("init: %d %s", code, errOut)
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if code, _, errOut := run(t, "--home", home, "backup", "--out", snap); code != 0 {
		t.Fatalf("backup: %d %s", code, errOut)
	}

	// Enable qdrant backend via env vars.
	t.Setenv("QUIPU_INDEX_BACKEND", "qdrant")
	t.Setenv("QUIPU_QDRANT_URL", "http://127.0.0.1:6333")

	code, out, errOut := run(t, "--home", home, "restore", snap)
	if code != 0 {
		t.Fatalf("restore qdrant: %d %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "qdrant:") || !strings.Contains(out, "quipu reindex") {
		t.Errorf("restore output missing qdrant notice:\n%s", out)
	}

	code, out, errOut = run(t, "--home", home, "restore", snap, "--no-backup", "--json")
	if code != 0 {
		t.Fatalf("restore qdrant json: %d %s %s", code, out, errOut)
	}
	var rres backup.RestoreResult
	if err := json.Unmarshal([]byte(out), &rres); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !rres.QdrantBackend {
		t.Errorf("expected qdrant_backend=true, got %+v", rres)
	}
}

func TestDoctorBackupStatus(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")

	if code, _, errOut := run(t, "--home", home, "init", "--username", "tester"); code != 0 {
		t.Fatalf("init: %d %s", code, errOut)
	}

	// Before any backup (scheduled disabled).
	code, out, _ := run(t, "--home", home, "doctor")
	if code != 0 || !strings.Contains(out, "[info] backup") || !strings.Contains(out, "scheduled backups disabled") {
		t.Errorf("doctor before backup: %d\n%s", code, out)
	}

	// After a successful manual backup.
	if code, _, errOut := run(t, "--home", home, "backup"); code != 0 {
		t.Fatalf("backup: %d %s", code, errOut)
	}
	code, out, _ = run(t, "--home", home, "doctor")
	if code != 0 || !strings.Contains(out, "[ok  ] backup") || !strings.Contains(out, "last manual backup succeeded") {
		t.Errorf("doctor after backup: %d\n%s", code, out)
	}

	// Simulate a failed scheduled backup while preserving last success.
	badDir := filepath.Join(home, "not-a-dir")
	if err := os.WriteFile(badDir, []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backup.Schedule = "daily"
	cfg.Backup.Dir = badDir
	st, err := store.Open(context.Background(), cfg.DBPath(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	runner, err := backup.NewRunner(st, cfg, nil)
	if err != nil {
		st.Close()
		t.Fatal(err)
	}
	_, _ = runner.RunOnce(context.Background())
	st.Close()

	t.Setenv("QUIPU_BACKUP_SCHEDULE", "daily")
	code, out, _ = run(t, "--home", home, "doctor")
	if code != 0 || !strings.Contains(out, "[warn] backup") || !strings.Contains(out, "last scheduled backup failed") ||
		!strings.Contains(out, "last successful backup at") {
		t.Errorf("doctor after failed scheduled backup: %d\n%s", code, out)
	}
}

func TestAppWiresScheduledBackup(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")

	if code, _, errOut := run(t, "--home", home, "init", "--username", "tester"); code != 0 {
		t.Fatalf("init: %d %s", code, errOut)
	}

	// Disabled by default -> BackupRunner is nil.
	cfg, err := config.Load(config.Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.BackupRunner != nil {
		a.Close()
		t.Fatalf("expected nil BackupRunner when schedule disabled")
	}
	a.Close()

	// Enabled -> BackupRunner wired and background task starts/stops cleanly.
	cfg.Backup.Schedule = "daily"
	a, err = app.New(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if a.BackupRunner == nil {
		t.Fatal("expected non-nil BackupRunner when schedule enabled")
	}
	ctx, cancel := context.WithCancel(context.Background())
	wait := a.StartBackground(ctx)
	res, err := a.BackupRunner.RunOnce(ctx)
	if err != nil {
		cancel()
		wait()
		t.Fatalf("RunOnce: %v", err)
	}
	if res.Retained != 1 {
		t.Errorf("retained = %d, want 1", res.Retained)
	}
	cancel()
	wait()
}
