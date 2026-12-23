package store

import (
	"context"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"
)

func TestJobScheduleLastDue(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "s.db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if day, err := st.JobScheduleLastDue(ctx, "nightly"); err != nil || day != "" {
		t.Fatalf("unknown schedule: day=%q err=%v", day, err)
	}
	now := time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)
	for _, want := range []string{"2026-12-22", "2026-12-23"} {
		if err := st.SetJobScheduleLastDue(ctx, "nightly", want, now); err != nil {
			t.Fatal(err)
		}
		if day, err := st.JobScheduleLastDue(ctx, "nightly"); err != nil || day != want {
			t.Fatalf("day=%q err=%v, want %q", day, err, want)
		}
	}
	if err := st.SetJobScheduleLastDue(ctx, "nightly", "2026-12-23T03:00:00Z", now); err == nil {
		t.Error("a value that is not a day was accepted")
	}
	if err := st.SetJobScheduleLastDue(ctx, "", "2026-12-23", now); err == nil {
		t.Error("empty name accepted")
	}
}

func TestMigration0190DependsOnlyOnCore(t *testing.T) {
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
		if (m.Version >= "0001" && m.Version <= "0009") || m.Version == "0190" {
			subset["migrations/"+m.File] = &fstest.MapFile{Data: []byte(m.SQL)}
			found = found || m.Version == "0190"
		}
	}
	if !found {
		t.Fatal("migration 0190 not found")
	}
	if _, err := st.migrateFS(ctx, subset); err != nil {
		t.Fatalf("0190 failed with core migrations only: %v", err)
	}
}
