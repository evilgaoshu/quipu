package hooks_test

import (
	"net/http"
	"strings"
	"testing"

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
