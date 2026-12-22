package hooks_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api/hooks"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/store"
)

func TestHookContextSnapshotsRedactionIsolationAndGC(t *testing.T) {
	f := setup(t)
	bob, bobProj := f.User("bob")
	_, bobKey := f.Agent(bob, "claude-bob", domain.PermRead|domain.PermWrite, bobProj)

	secretTok := "ghp_" + strings.Repeat("Ab1x", 9)
	rawRule := "Always run go test. secret=" + secretTok
	redactedRule := "Always run go test. secret=[REDACTED:github_token]"
	redactedHash := harness.SHA256Hex(redactedRule)

	// Alice uploads unredacted content via Stop; server redacts and hashes the redacted content.
	f.hook("Stop", map[string]any{
		"quipu": map[string]any{
			"transcript": true,
			"context_snapshots": []map[string]any{
				{"path": "CLAUDE.md", "kind": "rule", "hash": harness.SHA256Hex(rawRule), "content": rawRule},
				{"path": "/etc/passwd", "kind": "rule", "hash": strings.Repeat("c", 64), "content": "nope"},
			},
		},
	}).Want(http.StatusOK)
	aliceSess := onlySession(t, f)

	aRefs, err := f.App.Store.ListSessionContext(f.Ctx, aliceSess.ID)
	f.Must(err)
	if len(aRefs) != 1 || aRefs[0].Path != "CLAUDE.md" || aRefs[0].SnapshotHash != redactedHash {
		t.Fatalf("alice refs = %+v", aRefs)
	}
	aSnaps, err := f.App.Store.ListUserContextSnapshots(f.Ctx, f.Alice.UserID)
	f.Must(err)
	if len(aSnaps) != 1 || strings.Contains(aSnaps[0].ContentRedacted, "ghp_") || aSnaps[0].Hash != redactedHash {
		t.Fatalf("alice snaps = %+v", aSnaps)
	}

	// Bob tries a hash-only reference to Alice's hash: 200 OK with no leak and no link created.
	rProbe := f.Bearer(bobKey).Do("POST", "/v1/hooks/claude-code", map[string]any{
		"session_id":      "bob-sess",
		"hook_event_name": "Stop",
		"quipu": map[string]any{
			"transcript": true,
			"context_snapshots": []map[string]any{
				{"path": "CLAUDE.md", "kind": "rule", "hash": redactedHash},
			},
		},
	}).Want(http.StatusOK)
	rMiss := f.Bearer(bobKey).Do("POST", "/v1/hooks/claude-code", map[string]any{
		"session_id":      "bob-sess",
		"hook_event_name": "Stop",
		"quipu": map[string]any{
			"transcript": true,
			"context_snapshots": []map[string]any{
				{"path": "CLAUDE.md", "kind": "rule", "hash": strings.Repeat("d", 64)},
			},
		},
	}).Want(http.StatusOK)
	// Response must not leak whether Alice owns the probed hash.
	var pMap, mMap map[string]any
	rProbe.JSON(&pMap)
	rMiss.JSON(&mMap)
	if pMap["appended"] != mMap["appended"] || pMap["session_id"] != mMap["session_id"] {
		t.Fatalf("probe response differed from miss: probe=%v miss=%v", pMap, mMap)
	}

	bobSessions, err := f.App.Store.ListHarnessSessions(f.Ctx, store.SessionFilter{})
	f.Must(err)
	var bobSessID string
	for _, s := range bobSessions {
		if s.ExternalID == "bob-sess" {
			bobSessID = s.ID
		}
	}
	bRefs, err := f.App.Store.ListSessionContext(f.Ctx, bobSessID)
	f.Must(err)
	if len(bRefs) != 0 {
		t.Fatalf("bob must not link alice's hash: %+v", bRefs)
	}

	// Deleting Alice's session and running Sweep removes the now-orphaned snapshot.
	_, err = f.App.Store.Exec(f.Ctx, `DELETE FROM sessions WHERE id = ?`, aliceSess.ID)
	f.Must(err)
	f.Must(f.App.Capture.Sweep(f.Ctx))
	aSnaps, err = f.App.Store.ListUserContextSnapshots(f.Ctx, f.Alice.UserID)
	f.Must(err)
	if len(aSnaps) != 0 {
		t.Fatalf("sweep did not delete orphan snapshot: %+v", aSnaps)
	}
}

func TestContextSnapshotsFollowRetention(t *testing.T) {
	upload := func(f *fixture) (string, bool) {
		var cr hooks.ClientResponse
		f.hook("Stop", map[string]any{"quipu": map[string]any{
			"transcript":        true,
			"context_snapshots": []map[string]any{{"path": "CLAUDE.md", "content": "rule"}},
		}}).Want(http.StatusOK).JSON(&cr)
		return onlySession(t, f).ID, cr.ContextStored
	}
	count := func(f *fixture, id string) (refs, snaps int) {
		r, err := f.App.Store.ListSessionContext(f.Ctx, id)
		f.Must(err)
		s, err := f.App.Store.ListUserContextSnapshots(f.Ctx, f.Alice.UserID)
		f.Must(err)
		return len(r), len(s)
	}
	t.Run("none stores nothing", func(t *testing.T) {
		f := setup(t, func(c *config.Config) { c.Capture.Retain = config.RetainNone })
		id, stored := upload(f)
		if r, s := count(f, id); stored || r != 0 || s != 0 {
			t.Fatalf("stored = %v, refs = %d, snapshots = %d", stored, r, s)
		}
	})
	t.Run("days deletes expired snapshots", func(t *testing.T) {
		f := setup(t, func(c *config.Config) { c.Capture.RetainDays = 7 })
		id, stored := upload(f)
		f.Must(f.App.Capture.Sweep(f.Ctx))
		if r, s := count(f, id); !stored || r != 1 || s != 1 {
			t.Fatalf("fresh: stored = %v, refs = %d, snapshots = %d", stored, r, s)
		}
		_, err := f.App.Store.Exec(f.Ctx, `UPDATE session_context SET seen_at = ?`, time.Now().UTC().AddDate(0, 0, -8).Format("2006-01-02T15:04:05.000Z"))
		f.Must(err)
		f.Must(f.App.Capture.Sweep(f.Ctx))
		if r, s := count(f, id); r != 0 || s != 0 {
			t.Fatalf("expired: refs = %d, snapshots = %d", r, s)
		}
	})
}
