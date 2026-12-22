package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// The answer describes the memory as of the version asked for, not later
// changes made while an injection is being computed.
func TestVersionAuthorshipStopsAtVersion(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "q.db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB().ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	for i, actor := range []string{"me", "me", "them"} {
		err := st.InsertVersion(ctx, &domain.MemoryVersion{ID: domain.NewID(), MemoryID: "m1", Version: i + 1,
			Op: domain.OpUpdate, Actor: domain.Actor{Type: domain.ActorUser, ID: actor}, CreatedAt: domain.Now()})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		upTo     int
		byOthers bool
	}{{2, false}, {3, true}} {
		refs := []VersionRef{{MemoryID: "m1", Version: c.upTo}, {MemoryID: "none", Version: 1}}
		got, err := st.VersionAuthorship(ctx, refs, "me")
		if err != nil {
			t.Fatal(err)
		}
		if want := (Authorship{Latest: c.upTo, Count: c.upTo, ByOthers: c.byOthers}); len(got) != 1 || got["m1"] != want {
			t.Errorf("up to %d: %+v, want %+v", c.upTo, got, want)
		}
		hist, err := st.ListVersionsUpTo(ctx, refs)
		if err != nil {
			t.Fatal(err)
		}
		if len(hist["m1"]) != c.upTo {
			t.Errorf("up to %d: history of %d versions", c.upTo, len(hist["m1"]))
		}
	}
	if _, err := st.DB().ExecContext(ctx, `DELETE FROM memory_versions WHERE version = 2`); err != nil {
		t.Fatal(err)
	}
	got, err := st.VersionAuthorship(ctx, []VersionRef{{MemoryID: "m1", Version: 3}}, "me")
	if err != nil {
		t.Fatal(err)
	}
	if a := got["m1"]; a.Latest != 3 || a.Count != 2 {
		t.Errorf("gap: %+v, want latest 3 and count 2", a)
	}
}
