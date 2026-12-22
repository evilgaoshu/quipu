package hook

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

	// uploads returns the snapshots of every request since the last call and
	// checks that they never travel with messages.
	next := 1
	uploads := func() []harness.ContextSnapshot {
		t.Helper()
		var out []harness.ContextSnapshot
		for ; next < srv.count(); next++ {
			var info harness.ClientInfo
			if err := json.Unmarshal(srv.body(next)["quipu"], &info); err != nil {
				t.Fatal(err)
			}
			if len(info.ContextSnapshots) > 0 && (len(info.Messages) > 0 || !info.Transcript) {
				t.Fatalf("snapshots must be sent in their own request: %+v", info)
			}
			out = append(out, info.ContextSnapshots...)
		}
		return out
	}

	// 2. First Stop uploads redacted repo CLAUDE.md, NOT user ~/.claude/CLAUDE.md.
	runHook(t, home, getenv, "Stop", map[string]any{
		"session_id":      "ctx-1",
		"cwd":             repo,
		"hook_event_name": "Stop",
	})
	stop1 := uploads()
	if len(stop1) != 1 {
		t.Fatalf("stop1 snapshots = %+v, want 1", stop1)
	}
	sn := stop1[0]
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
	stop2 := uploads()
	if len(stop2) != 0 {
		t.Fatalf("stop2 re-uploaded unchanged snapshot: %+v", stop2)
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
	stop3 := uploads()
	if len(stop3) != 2 {
		t.Fatalf("stop3 snapshots = %+v, want 2 (CLAUDE.md v2 + ~/.claude/CLAUDE.md)", stop3)
	}
	if stop3[0].Path != "CLAUDE.md" || stop3[0].Content != "rule v2" {
		t.Fatalf("stop3 repo rule: %+v", stop3[0])
	}
	if stop3[1].Path != harness.UserClaudeRulePath || stop3[1].Content != "user global rule" {
		t.Fatalf("stop3 user rule: %+v", stop3[1])
	}
}

func ruleRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	repo := t.TempDir()
	files[".git/HEAD"] = "ref: refs/heads/main\n"
	files[".git/config"] = "[remote \"origin\"]\n\turl = git@github.com:acme/w.git\n"
	for name, content := range files {
		p := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

// A large rule set must not stop the transcript upload, and is sent in bounded
// portions over several Stops.
func TestHookClientLargeRuleSetKeepsMessages(t *testing.T) {
	srv := newFake(t)
	files := map[string]string{"t.jsonl": `{"type":"user","message":{"role":"user","content":"hello"}}` + "\n"}
	for i := range 5 {
		files[fmt.Sprintf(".cursor/rules/r%d.mdc", i)] = strings.Repeat(string(rune('a'+i))+" ", harness.MaxContextFileBytes/4)
	}
	repo := ruleRepo(t, files)
	home := t.TempDir()
	getenv := env(map[string]string{"QUIPU_URL": srv.URL, "QUIPU_API_KEY": "qp_test", "HOME": t.TempDir()})
	messages, seen := 0, map[string]int{}
	from := 0
	// Two Stops are enough on size alone; a slow machine needs one per file.
	for i := 0; i < 8 && len(seen) < 5; i++ {
		runHook(t, home, getenv, "Stop", map[string]any{
			"session_id": "big", "cwd": repo, "hook_event_name": "Stop", "transcript_path": filepath.Join(repo, "t.jsonl"),
		})
		for ; from < srv.count(); from++ {
			var info harness.ClientInfo
			if err := json.Unmarshal(srv.body(from)["quipu"], &info); err != nil {
				t.Fatal(err)
			}
			messages += len(info.Messages)
			size := 0
			for _, sn := range info.ContextSnapshots {
				seen[sn.Path]++
				size += len(sn.Content)
			}
			if size > harness.MaxContextUploadBytes {
				t.Fatalf("one upload carried %d bytes", size)
			}
		}
	}
	if messages != 1 || len(seen) != 5 {
		t.Fatalf("messages = %d, files = %v; want 1 message and 5 files", messages, seen)
	}
	for p, n := range seen {
		if n != 1 {
			t.Errorf("%s uploaded %d times", p, n)
		}
	}
}

// A machine too slow for the time budget still sends one file per Stop.
func TestCollectContextSnapshotsStopsAtTimeBudget(t *testing.T) {
	defer func(d time.Duration) { contextRedactBudget = d }(contextRedactBudget)
	contextRedactBudget = 0
	repo := ruleRepo(t, map[string]string{"CLAUDE.md": "a", "AGENTS.md": "b", ".cursor/rules/c.mdc": "c"})
	sent := map[string]string{}
	for i := range 4 {
		snaps, hashes, _ := collectContextSnapshots(repo, harness.ContextReadOptions{UserHome: t.TempDir()}, sent)
		if want := min(1, 3-i); len(snaps) != want || len(hashes) != want {
			t.Fatalf("stop %d: %d files, want %d", i, len(snaps), want)
		}
		for p, h := range hashes {
			sent[p] = h
		}
	}
	if len(sent) != 3 {
		t.Fatalf("sent %v", sent)
	}
}

// When the server stores nothing, the files are not marked as uploaded and the
// client backs off instead of resending on every Stop.
func TestHookClientBacksOffWhenContextNotStored(t *testing.T) {
	srv := newFake(t)
	srv.contextNotStored = true
	repo := ruleRepo(t, map[string]string{"CLAUDE.md": "rule"})
	home := t.TempDir()
	getenv := env(map[string]string{"QUIPU_URL": srv.URL, "QUIPU_API_KEY": "qp_test", "HOME": t.TempDir()})
	stop := func() int {
		before := srv.count()
		runHook(t, home, getenv, "Stop", map[string]any{"session_id": "s", "cwd": repo, "hook_event_name": "Stop"})
		return srv.count() - before
	}
	if a, b := stop(), stop(); a != 2 || b != 1 {
		t.Fatalf("requests per Stop = %d, %d; want 2 then 1", a, b)
	}
	st := loadState(home, harness.ClaudeCode, "s")
	if len(st.ContextHashes) != 0 || st.ContextRetryAt.IsZero() {
		t.Fatalf("state = %+v", st)
	}
	srv.contextNotStored = false
	st.ContextRetryAt = time.Now().Add(-time.Minute)
	if err := st.save(); err != nil {
		t.Fatal(err)
	}
	if n := stop(); n != 2 {
		t.Fatalf("requests after the delay = %d, want 2", n)
	}
	if st = loadState(home, harness.ClaudeCode, "s"); st.ContextHashes["CLAUDE.md"] == "" || !st.ContextRetryAt.IsZero() {
		t.Fatalf("state = %+v", st)
	}
}
