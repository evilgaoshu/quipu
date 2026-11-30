package store

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// openAtSchema creates a database at path with only the embedded migrations
// up to and including version upTo, as an older binary would have left it.
func openAtSchema(t *testing.T, path, upTo string) {
	t.Helper()
	ctx := context.Background()
	migs, err := LoadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	sub := fstest.MapFS{}
	for _, m := range migs {
		if m.Version <= upTo {
			sub["migrations/"+m.File] = &fstest.MapFile{Data: []byte(m.SQL)}
		}
	}
	st, err := Open(ctx, path, Options{SkipMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.migrateFS(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Exec(ctx, `INSERT INTO users(id, username, display_name, is_admin, created_at, updated_at)
		VALUES ('u1', 'alice', 'Alice', 1, '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	st.Close()
}

func TestBackupBeforeMigrate(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "quipu.db")
	openAtSchema(t, path, "0006")

	// Older automatic backups (and an unrelated file) next to the database.
	for _, name := range []string{
		"quipu.db.bak-0001-20250101T000000Z",
		"quipu.db.bak-0002-20250201T000000Z",
		"quipu.db.bak-0003-20250301T000000Z",
		"quipu.db.bak-by-hand",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	st, err := Open(ctx, path, Options{SkipMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := st.PendingMigrations(ctx)
	if err != nil || len(pending) == 0 || pending[0].Version <= "0006" {
		t.Fatalf("pending = %v, %v", pending, err)
	}
	if v, _ := st.SchemaVersion(ctx); v != "0006" {
		t.Fatalf("schema version %q", v)
	}
	st.Close()

	st, err = Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rep := st.OpenReport()
	if len(rep.Applied) != len(pending) {
		t.Errorf("applied %v, pending was %d", rep.Applied, len(pending))
	}
	if !strings.HasPrefix(filepath.Base(rep.Backup), "quipu.db.bak-0006-") {
		t.Fatalf("backup = %q", rep.Backup)
	}
	if p, _ := st.PendingMigrations(ctx); len(p) != 0 {
		t.Errorf("still pending: %v", p)
	}

	// The backup is a consistent copy at the old schema with the data.
	bk, err := Open(ctx, rep.Backup, Options{SkipMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := bk.SchemaVersion(ctx); v != "0006" {
		t.Errorf("backup schema %q", v)
	}
	var name string
	if err := bk.QueryRow(ctx, `SELECT username FROM users WHERE id = 'u1'`).Scan(&name); err != nil || name != "alice" {
		t.Errorf("backup data: %q %v", name, err)
	}
	bk.Close()

	// Only the newest BackupsKept automatic backups remain; other files stay.
	bs, err := Backups(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(bs) != BackupsKept || bs[0] != rep.Backup || !strings.Contains(bs[2], "bak-0002-") {
		t.Errorf("backups = %v", bs)
	}
	if _, err := os.Stat(filepath.Join(dir, "quipu.db.bak-by-hand")); err != nil {
		t.Error("unrelated file was deleted")
	}

	// Up to date: reopening writes no backup.
	st2, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if r := st2.OpenReport(); r.Backup != "" || len(r.Applied) != 0 {
		t.Errorf("second open: %+v", r)
	}
	st2.Close()
}

func TestNoBackupForNewDatabaseOrWhenSkipped(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := Open(ctx, filepath.Join(dir, "new.db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if r := st.OpenReport(); r.Backup != "" || len(r.Applied) == 0 {
		t.Errorf("new database: %+v", r)
	}
	st.Close()

	path := filepath.Join(dir, "old.db")
	openAtSchema(t, path, "0005")
	st, err = Open(ctx, path, Options{SkipBackup: true})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if r := st.OpenReport(); r.Backup != "" || len(r.Applied) == 0 {
		t.Errorf("skip backup: %+v", r)
	}
	if bs, _ := Backups(path); len(bs) != 0 {
		t.Errorf("backups = %v", bs)
	}
}

func TestBackupPath(t *testing.T) {
	at := time.Date(2026, 11, 30, 8, 15, 0, 0, time.FixedZone("x", 3600))
	if got := BackupPath("/d/quipu.db", "0040", at); got != "/d/quipu.db.bak-0040-20261130T071500Z" {
		t.Errorf("BackupPath = %s", got)
	}
	var _ fs.FS = migrationFS
}
