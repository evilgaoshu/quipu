package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/harness"
)

func TestHookClientContextSnapshotsOnStopOnly(t *testing.T) {
	srv := newFake(t)
	home := t.TempDir()
	fakeUserHome := t.TempDir()
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("[remote \"origin\"]\n\turl = git@github.com:acme/w.git\n"), 0o644)

	secretTok := "ghp_" + strings.Repeat("Ab1x", 9)
	rulePath := filepath.Join(repo, "CLAUDE.md")
	os.WriteFile(rulePath, []byte("rule v1 token="+secretTok), 0o600)
	os.MkdirAll(filepath.Join(fakeUserHome, ".claude"), 0o755)
	os.WriteFile(filepath.Join(fakeUserHome, ".claude", "CLAUDE.md"), []byte("user global rule"), 0o600)

	getenv := env(map[string]string{
		"QUIPU_URL":     srv.URL,
		"QUIPU_API_KEY": "qp_test",
		"HOME":          fakeUserHome,
	})

	// 1. SessionStart must NOT attach context_snapshots.
	runHook(t, home, getenv, "SessionStart", map[string]any{
		"session_id":      "ctx-1",
		"cwd":             repo,
		"hook_event_name": "SessionStart",
	})
	var startInfo harness.ClientInfo
	json.Unmarshal(srv.body(0)["quipu"], &startInfo)
	if len(startInfo.ContextSnapshots) != 0 {
		t.Fatalf("SessionStart must not upload context snapshots: %+v", startInfo.ContextSnapshots)
	}

	// 2. First Stop uploads redacted repo CLAUDE.md, NOT user ~/.claude/CLAUDE.md.
	runHook(t, home, getenv, "Stop", map[string]any{
		"session_id":      "ctx-1",
		"cwd":             repo,
		"hook_event_name": "Stop",
	})
	var stop1 harness.ClientInfo
	json.Unmarshal(srv.body(1)["quipu"], &stop1)
	if len(stop1.ContextSnapshots) != 1 {
		t.Fatalf("stop1 snapshots = %+v, want 1", stop1.ContextSnapshots)
	}
	sn := stop1.ContextSnapshots[0]
	if sn.Path != "CLAUDE.md" || strings.Contains(sn.Content, "ghp_") || !strings.Contains(sn.Content, "[REDACTED:github_token]") ||
		sn.Hash != harness.SHA256Hex(sn.Content) {
		t.Fatalf("stop1 snapshot unexpected: %+v", sn)
	}

	// 3. Second Stop with unchanged file must NOT re-upload it.
	runHook(t, home, getenv, "Stop", map[string]any{
		"session_id":      "ctx-1",
		"cwd":             repo,
		"hook_event_name": "Stop",
	})
	var stop2 harness.ClientInfo
	json.Unmarshal(srv.body(2)["quipu"], &stop2)
	if len(stop2.ContextSnapshots) != 0 {
		t.Fatalf("stop2 re-uploaded unchanged snapshot: %+v", stop2.ContextSnapshots)
	}

	// 4. Modifying CLAUDE.md re-uploads the updated file; enabling QUIPU_CAPTURE_USER_RULES includes ~/.claude/CLAUDE.md.
	os.WriteFile(rulePath, []byte("rule v2"), 0o600)
	getenvOptIn := env(map[string]string{
		"QUIPU_URL":         srv.URL,
		"QUIPU_API_KEY":     "qp_test",
		"HOME":              fakeUserHome,
		EnvCaptureUserRules: "1",
	})
	runHook(t, home, getenvOptIn, "Stop", map[string]any{
		"session_id":      "ctx-1",
		"cwd":             repo,
		"hook_event_name": "Stop",
	})
	var stop3 harness.ClientInfo
	json.Unmarshal(srv.body(3)["quipu"], &stop3)
	if len(stop3.ContextSnapshots) != 2 {
		t.Fatalf("stop3 snapshots = %+v, want 2 (CLAUDE.md v2 + ~/.claude/CLAUDE.md)", stop3.ContextSnapshots)
	}
	if stop3.ContextSnapshots[0].Path != "CLAUDE.md" || stop3.ContextSnapshots[0].Content != "rule v2" {
		t.Fatalf("stop3 repo rule: %+v", stop3.ContextSnapshots[0])
	}
	if stop3.ContextSnapshots[1].Path != harness.UserClaudeRulePath || stop3.ContextSnapshots[1].Content != "user global rule" {
		t.Fatalf("stop3 user rule: %+v", stop3.ContextSnapshots[1])
	}
}
