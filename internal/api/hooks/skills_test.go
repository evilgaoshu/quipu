package hooks_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api/hooks"
)

func TestHookSessionSkillsDedupAndRedaction(t *testing.T) {
	f := setup(t)
	f.hook("SessionStart", map[string]any{"source": "startup"}).Want(http.StatusOK)
	sess := onlySession(t, f)

	secretTok := "ghp_" + strings.Repeat("Ab1x", 9)
	hash := strings.Repeat("a", 64)

	stop := func(from, to int64, skills []map[string]any) hooks.ClientResponse {
		t.Helper()
		q := map[string]any{
			"transcript":  true,
			"messages":    []map[string]any{{"role": "user", "content": "hi"}},
			"offset_from": from,
			"offset_to":   to,
		}
		if skills != nil {
			q["skills"] = skills
		}
		var cr hooks.ClientResponse
		f.hook("Stop", map[string]any{"quipu": q}).Want(http.StatusOK).JSON(&cr)
		return cr
	}

	// First upload: user skill with unredacted secret (server must redact again)
	// plus an agent skill without hash, plus an invalid traversal skill name (dropped).
	stop(0, 100, []map[string]any{
		{"name": "deploy", "trigger": "user", "args": "token=" + secretTok, "snapshot_hash": hash, "at": "2026-12-22T10:00:00Z"},
		{"name": "plugin:helper", "trigger": "agent", "args": "first", "at": "2026-12-22T10:00:01Z"},
		{"name": "../evil", "trigger": "user", "args": "bad"},
	})
	// Retry with same offset_to must not double-count uses.
	stop(0, 100, []map[string]any{
		{"name": "deploy", "trigger": "user", "args": "token=" + secretTok, "snapshot_hash": hash, "at": "2026-12-22T10:00:00Z"},
		{"name": "plugin:helper", "trigger": "agent", "args": "first", "at": "2026-12-22T10:00:01Z"},
	})
	// Next increment invokes plugin:helper again with new args and sends an old-client payload without skills.
	stop(100, 200, []map[string]any{
		{"name": "plugin:helper", "trigger": "agent", "args": "second", "at": "2026-12-22T10:05:00Z"},
	})
	stop(200, 300, nil)

	got, err := f.App.Store.ListSessionSkills(f.Ctx, sess.ID)
	f.Must(err)
	if len(got) != 2 {
		t.Fatalf("skills = %+v, want 2", got)
	}
	if got[0].Name != "deploy" || got[0].Trigger != "user" || got[0].Uses != 1 || got[0].SnapshotHash != hash ||
		strings.Contains(got[0].ArgsRedacted, "ghp_") || !strings.Contains(got[0].ArgsRedacted, "[REDACTED:github_token]") {
		t.Fatalf("user skill: %+v", got[0])
	}
	if got[1].Name != "plugin:helper" || got[1].Trigger != "agent" || got[1].Uses != 2 || got[1].ArgsRedacted != "second" || got[1].SnapshotHash != "" {
		t.Fatalf("agent skill: %+v", got[1])
	}
}
