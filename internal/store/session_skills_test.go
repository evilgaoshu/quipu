package store

import (
	"context"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

func TestSessionSkillsMigrationAndQueries(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)

	u, _ := seedUserProject(t, st)
	ag := &domain.Agent{ID: domain.NewID(), UserID: u.ID, Name: "claude", Harness: "claude-code", CreatedAt: domain.Now()}
	if err := st.CreateAgent(ctx, ag); err != nil {
		t.Fatal(err)
	}
	sess, err := st.UpsertHarnessSession(ctx, &HarnessSession{AgentID: ag.ID, Harness: "claude-code", ExternalID: "s1"})
	if err != nil {
		t.Fatal(err)
	}

	t1 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	t3 := t1.Add(10 * time.Minute)
	hash1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hash2 := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	if err := st.UpsertSessionSkills(ctx, sess.ID, []SessionSkill{
		{Name: "deploy", Trigger: "user", ArgsRedacted: "staging", SnapshotHash: hash1, Uses: 1, FirstAt: t1, LastAt: t1},
		{Name: "deploy", Trigger: "agent", ArgsRedacted: "check", SnapshotHash: "", Uses: 1, FirstAt: t1, LastAt: t1},
	}); err != nil {
		t.Fatal(err)
	}
	// Second invocation of (deploy, user) increments uses, replaces args with
	// latest, preserves non-NULL hash when empty, and widens timestamps.
	if err := st.UpsertSessionSkills(ctx, sess.ID, []SessionSkill{
		{Name: "deploy", Trigger: "user", ArgsRedacted: "prod", SnapshotHash: "", Uses: 1, FirstAt: t2, LastAt: t2},
		{Name: "deploy", Trigger: "user", ArgsRedacted: "", SnapshotHash: hash2, Uses: 1, FirstAt: t3, LastAt: t3},
	}); err != nil {
		t.Fatal(err)
	}

	got, err := st.ListSessionSkills(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2: %+v", len(got), got)
	}
	// Ordered by name, trigger: "agent" before "user".
	if got[0].Trigger != "agent" || got[0].Uses != 1 || got[0].SnapshotHash != "" || got[0].ArgsRedacted != "check" {
		t.Fatalf("agent row: %+v", got[0])
	}
	if got[1].Trigger != "user" || got[1].Uses != 3 || got[1].ArgsRedacted != "" || got[1].SnapshotHash != hash2 ||
		!got[1].FirstAt.Equal(t1) || !got[1].LastAt.Equal(t3) {
		t.Fatalf("user row: %+v", got[1])
	}

	// Deleting the session cascades to session_skills.
	if _, err := st.DB().ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sess.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM session_skills WHERE session_id = ?`, sess.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected cascade delete, got %d rows", count)
	}
}

func TestMigration0170DependsOnlyOnCore(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "core.db"), Options{SkipMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	migs, err := LoadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	subset := fstest.MapFS{}
	var found bool
	for _, m := range migs {
		if (m.Version >= "0001" && m.Version <= "0009") || m.Version == "0170" {
			subset["migrations/"+m.File] = &fstest.MapFile{Data: []byte(m.SQL)}
			if m.Version == "0170" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("migration 0170 not found")
	}
	if _, err := st.migrateFS(ctx, subset); err != nil {
		t.Fatalf("0170 failed with core migrations only: %v", err)
	}
}
