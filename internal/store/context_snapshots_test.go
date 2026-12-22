package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

func TestContextSnapshotsIsolationAndGC(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)

	alice, _ := seedUserProject(t, st)
	bob := &domain.User{ID: domain.NewID(), Username: "bob", CreatedAt: domain.Now()}
	if err := st.CreateUser(ctx, bob, ""); err != nil {
		t.Fatal(err)
	}
	aliceAgent := &domain.Agent{ID: domain.NewID(), UserID: alice.ID, Name: "claude-a", Harness: "claude-code", CreatedAt: domain.Now()}
	bobAgent := &domain.Agent{ID: domain.NewID(), UserID: bob.ID, Name: "claude-b", Harness: "claude-code", CreatedAt: domain.Now()}
	if err := st.CreateAgent(ctx, aliceAgent); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAgent(ctx, bobAgent); err != nil {
		t.Fatal(err)
	}
	sessA, err := st.UpsertHarnessSession(ctx, &HarnessSession{AgentID: aliceAgent.ID, Harness: "claude-code", ExternalID: "sa"})
	if err != nil {
		t.Fatal(err)
	}
	sessB, err := st.UpsertHarnessSession(ctx, &HarnessSession{AgentID: bobAgent.ID, Harness: "claude-code", ExternalID: "sb"})
	if err != nil {
		t.Fatal(err)
	}

	sharedHash := strings.Repeat("a", 64)
	bobOnlyHash := strings.Repeat("b", 64)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	// Alice stores sharedHash; Bob links sharedHash by hash-only reference -> must be ignored.
	if err := st.SaveSessionContext(ctx, alice.ID, sessA.ID, []ContextSnapshotInput{
		{Path: "CLAUDE.md", Kind: "rule", Hash: sharedHash, ContentRedacted: "shared rule", SeenAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSessionContext(ctx, bob.ID, sessB.ID, []ContextSnapshotInput{
		{Path: "CLAUDE.md", Kind: "rule", Hash: sharedHash, SeenAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	bobRefs, err := st.ListSessionContext(ctx, sessB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(bobRefs) != 0 {
		t.Fatalf("bob must not reference alice's snapshot hash: %+v", bobRefs)
	}

	// Bob stores the same content independently under (bob, sharedHash) plus a unique snapshot.
	if err := st.SaveSessionContext(ctx, bob.ID, sessB.ID, []ContextSnapshotInput{
		{Path: "CLAUDE.md", Kind: "rule", Hash: sharedHash, ContentRedacted: "shared rule", SeenAt: now},
		{Path: "AGENTS.md", Kind: "rule", Hash: bobOnlyHash, ContentRedacted: "bob rule", SeenAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	aliceSnaps, err := st.ListUserContextSnapshots(ctx, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	bobSnaps, err := st.ListUserContextSnapshots(ctx, bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(aliceSnaps) != 1 || len(bobSnaps) != 2 {
		t.Fatalf("expected isolated per-user snapshots: alice=%d bob=%d", len(aliceSnaps), len(bobSnaps))
	}

	// Deleting Bob's session cascades session_context; GC must delete BOTH
	// Bob's rows (including sharedHash) while preserving Alice's sharedHash!
	if _, err := st.DB().ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sessB.ID); err != nil {
		t.Fatal(err)
	}
	deleted, err := st.DeleteOrphanContextSnapshots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 2 {
		t.Fatalf("DeleteOrphanContextSnapshots = %d, want 2", deleted)
	}
	aliceSnaps, _ = st.ListUserContextSnapshots(ctx, alice.ID)
	bobSnaps, _ = st.ListUserContextSnapshots(ctx, bob.ID)
	if len(aliceSnaps) != 1 || len(bobSnaps) != 0 {
		t.Fatalf("after GC: alice=%d bob=%d, want 1 and 0", len(aliceSnaps), len(bobSnaps))
	}
}

func TestMigration0172DependsOnlyOnCore(t *testing.T) {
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
		if (m.Version >= "0001" && m.Version <= "0009") || m.Version == "0172" {
			subset["migrations/"+m.File] = &fstest.MapFile{Data: []byte(m.SQL)}
			if m.Version == "0172" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("migration 0172 not found")
	}
	if _, err := st.migrateFS(ctx, subset); err != nil {
		t.Fatalf("0172 failed with core migrations only: %v", err)
	}
}
