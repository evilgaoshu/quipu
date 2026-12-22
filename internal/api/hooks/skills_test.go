package hooks_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api/hooks"
	"github.com/evilgaoshu/quipu/internal/config"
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

func TestSkillArgsFollowRetention(t *testing.T) {
	send := func(f *fixture, at time.Time) string {
		f.hook("SessionStart", map[string]any{"source": "startup"}).Want(http.StatusOK)
		f.hook("Stop", map[string]any{"quipu": map[string]any{
			"transcript": true, "offset_from": 0, "offset_to": 100,
			"messages": []map[string]any{{"role": "user", "content": "hi"}},
			"skills":   []map[string]any{{"name": "review", "trigger": "user", "args": "pasted customer log", "at": at.Format(time.RFC3339Nano)}},
		}}).Want(http.StatusOK)
		return onlySession(t, f).ID
	}
	check := func(f *fixture, id, wantArgs string) {
		t.Helper()
		got, err := f.App.Store.ListSessionSkills(f.Ctx, id)
		f.Must(err)
		if len(got) != 1 || got[0].Uses != 1 || got[0].ArgsRedacted != wantArgs {
			t.Fatalf("skills = %+v, want args %q", got, wantArgs)
		}
	}

	t.Run("none never stores args", func(t *testing.T) {
		f := setup(t, func(c *config.Config) { c.Capture.Retain = config.RetainNone })
		check(f, send(f, time.Now()), "")
	})
	t.Run("days keeps recent args", func(t *testing.T) {
		f := setup(t, func(c *config.Config) { c.Capture.RetainDays = 7 })
		// A client clock running ahead must not extend retention.
		id := send(f, time.Now().AddDate(1, 0, 0))
		got, err := f.App.Store.ListSessionSkills(f.Ctx, id)
		f.Must(err)
		if len(got) != 1 || got[0].LastAt.After(time.Now().Add(time.Minute)) {
			t.Fatalf("future timestamp kept: %+v", got)
		}
		f.Must(f.App.Capture.Sweep(f.Ctx))
		check(f, id, "pasted customer log")
	})
	t.Run("days clears expired args", func(t *testing.T) {
		f := setup(t, func(c *config.Config) { c.Capture.RetainDays = 7 })
		id := send(f, time.Now().AddDate(0, 0, -8))
		f.Must(f.App.Capture.Sweep(f.Ctx))
		check(f, id, "")
	})
	t.Run("zero days keeps args", func(t *testing.T) {
		f := setup(t, func(c *config.Config) { c.Capture.RetainDays = 0 })
		id := send(f, time.Now().AddDate(-1, 0, 0))
		f.Must(f.App.Capture.Sweep(f.Ctx))
		check(f, id, "pasted customer log")
	})
}
