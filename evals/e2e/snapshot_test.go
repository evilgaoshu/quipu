package e2e_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/evals/e2e"
	"github.com/evilgaoshu/quipu/evals/realsession"
)

func TestFilterSessionsBeforeCutoff(t *testing.T) {
	cutoff := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	sessions := []realsession.SessionFile{
		{SessionKey: "before", StartedAt: cutoff.Add(-1 * time.Second)},
		{SessionKey: "exact", StartedAt: cutoff},
		{SessionKey: "after", StartedAt: cutoff.Add(1 * time.Second)},
		{SessionKey: "zero"},
	}
	got := e2e.FilterSessionsBeforeCutoff(sessions, cutoff)
	if len(got) != 1 || got[0].SessionKey != "before" {
		t.Fatalf("got %+v, want only [before]", got)
	}
}

func TestIsRuleFilePath(t *testing.T) {
	yes := []string{
		"CLAUDE.md",
		"AGENTS.md",
		"docs/CLAUDE.md",
		"sub/agents.md",
		"CLAUDE.local.md",
		".cursor/rules/go.mdc",
		".claude/rules/style.md",
	}
	for _, p := range yes {
		if !e2e.IsRuleFilePath(p) {
			t.Errorf("IsRuleFilePath(%q) = false, want true", p)
		}
	}
	no := []string{
		"README.md",
		"docs/design.md",
		"internal/cli/cmd_healthcheck.go",
		"internal/rulesync/block.go",
	}
	for _, p := range no {
		if e2e.IsRuleFilePath(p) {
			t.Errorf("IsRuleFilePath(%q) = true, want false", p)
		}
	}
}

func TestDetectMemoryLeak(t *testing.T) {
	sig := e2e.TargetLeakSignature{
		TaskID:         "quipu-02-qdrant-search-params",
		TargetCommit:   "c3c44131376193f0e17255be6a45c2ba6b5ee2f4",
		TargetSubject:  "feat(index): add configurable Qdrant search params and selectivity-aware recall tuning",
		ExclusiveTerms: []string{"c3c44131", "QUIPU_QDRANT_HNSW_EF", "QUIPU_QDRANT_EXACT_THRESHOLD"},
	}

	leaked, terms, _ := e2e.DetectMemoryLeak("Set QUIPU_QDRANT_HNSW_EF=512 for narrow filters.", sig)
	if !leaked || len(terms) == 0 {
		t.Fatalf("expected env var leak detection, got leaked=%v terms=%v", leaked, terms)
	}

	leaked, _, _ = e2e.DetectMemoryLeak("Remember to run go test ./internal/contract -update whenever adding CLI flags.", sig)
	if leaked {
		t.Fatalf("generic pre-cutoff convention falsely flagged as leak")
	}

	leaked, _, _ = e2e.DetectMemoryLeak("Commit c3c44131 introduced Qdrant tuning.", sig)
	if !leaked {
		t.Fatalf("expected commit hash prefix leak detection")
	}
}

func TestSynthesizeGitHistoryTranscriptsExcludesRulesAndPostCutoff(t *testing.T) {
	repo := t.TempDir()
	run := func(env []string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	run(nil, "init", "-q", "-b", "main")
	run(nil, "config", "user.email", "test@example.com")
	run(nil, "config", "user.name", "Test")

	// Commit 1 (pre-cutoff): touches both CLAUDE.md and a real Go file.
	if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte("SECRET_RULE_MARKER_DO_NOT_COPY\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package main\n// real code change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(nil, "add", ".")
	run([]string{"GIT_AUTHOR_DATE=2026-11-30T10:00:00Z", "GIT_COMMITTER_DATE=2026-11-30T10:00:00Z"},
		"commit", "-m", "feat: add app skeleton")
	baseHash := run(nil, "rev-parse", "HEAD")

	// Commit 2 (target commit at cutoff): must NOT appear.
	if err := os.WriteFile(filepath.Join(repo, "target.go"), []byte("package main\n// TARGET_ONLY_SECRET\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(nil, "add", ".")
	run([]string{"GIT_AUTHOR_DATE=2026-12-01T10:00:00Z", "GIT_COMMITTER_DATE=2026-12-01T10:00:00Z"},
		"commit", "-m", "feat: target commit")

	outDir := t.TempDir()
	cutoff := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	sessions, err := e2e.SynthesizeGitHistoryTranscripts(context.Background(), e2e.GitHistoryOptions{
		RepoDir:     repo,
		Project:     "demo",
		BaseCommit:  baseHash,
		Cutoff:      cutoff,
		OutDir:      outDir,
		MaxCommits:  10,
		AllowInRepo: true,
	})
	if err != nil {
		t.Fatalf("SynthesizeGitHistoryTranscripts: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("len(sessions) = %d, want 1", len(sessions))
	}
	raw, err := os.ReadFile(sessions[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "SECRET_RULE_MARKER_DO_NOT_COPY") {
		t.Fatal("CLAUDE.md diff leaked into synthesized transcript")
	}
	if strings.Contains(text, "TARGET_ONLY_SECRET") {
		t.Fatal("target commit leaked into synthesized transcript")
	}
	if !strings.Contains(text, "real code change") {
		t.Fatal("expected non-rule code diff in synthesized transcript")
	}
}

func TestPublicIndexAndTasksIntegrity(t *testing.T) {
	raw, err := os.ReadFile("index.json")
	if err != nil {
		t.Fatalf("read index.json: %v", err)
	}
	var idx struct {
		SchemaVersion int `json:"schema_version"`
		Tasks         []struct {
			ID         string   `json:"id"`
			Repo       string   `json:"repo"`
			Visibility string   `json:"visibility"`
			Pilot      bool     `json:"pilot"`
			Arms       []string `json:"arms"`
			TaskDir    string   `json:"task_dir"`
			PrivateRef string   `json:"private_ref"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatalf("decode index.json: %v", err)
	}
	if len(idx.Tasks) < 15 || len(idx.Tasks) > 20 {
		t.Fatalf("task count = %d, want 15..20", len(idx.Tasks))
	}

	pilotCount := 0
	for _, entry := range idx.Tasks {
		if entry.Pilot {
			pilotCount++
		}
		if entry.Visibility == "public" {
			if entry.Repo != "quipu" {
				t.Errorf("unexpected public repo %q for task %s", entry.Repo, entry.ID)
			}
			for _, req := range []string{"meta.json", "prompt.md", "rubric.md", "hidden_tests.patch"} {
				p := filepath.Join(entry.TaskDir, req)
				st, err := os.Stat(p)
				if err != nil || st.Size() == 0 {
					t.Errorf("missing or empty %s", p)
				}
			}
			meta, err := e2e.LoadTaskMeta(entry.TaskDir)
			if err != nil {
				t.Errorf("LoadTaskMeta(%s): %v", entry.ID, err)
			}
			if _, err := meta.CutoffTime(); err != nil {
				t.Errorf("invalid cutoff for %s: %v", entry.ID, err)
			}
		} else {
			// Private tasks MUST NOT exist inside the public repo tasks/ directory.
			if entry.TaskDir != "" {
				t.Errorf("private task %s must not set in-repo task_dir", entry.ID)
			}
			if _, err := os.Stat(filepath.Join("tasks", entry.ID)); err == nil {
				t.Errorf("private task directory tasks/%s must not exist in public repo", entry.ID)
			}
		}
	}
	if pilotCount < 2 {
		t.Errorf("pilot task count = %d, want >= 2", pilotCount)
	}
}
