package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/rulesync"
)

func fakeSecret(parts ...string) string { return strings.Join(parts, "") }

func makeGitRepo(t *testing.T, remote, branch, commit string) string {
	t.Helper()
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if branch == "" {
		branch = "main"
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/"+branch+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if commit != "" {
		refPath := filepath.Join(gitDir, "refs", "heads", filepath.FromSlash(branch))
		if err := os.MkdirAll(filepath.Dir(refPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(refPath, []byte(commit+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if remote != "" {
		cfg := "[remote \"origin\"]\n\turl = " + remote + "\n"
		if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(cfg), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestDiscoverFilesRepoAndClaudeMemory(t *testing.T) {
	repo := makeGitRepo(t, "git@github.com:acme/widget.git", "feat/init", strings.Repeat("a", 40))
	mustWrite := func(rel, content string) {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("CLAUDE.md", "# Widget\n- Always run gofmt.\n")
	mustWrite("AGENTS.md", "- Use Go 1.25.\n")
	mustWrite(".cursorrules", "- Prefer table-driven tests.\n")
	mustWrite(".claude/CLAUDE.md", "- Keep handlers thin.\n")

	// Set up a Claude Code native project memory dir under a fake ~/.claude.
	claudeDir := t.TempDir()
	slugs := EncodeClaudeProjectPaths(repo)
	if len(slugs) == 0 {
		t.Fatal("expected at least one Claude project slug")
	}
	memDir := filepath.Join(claudeDir, "projects", slugs[0], "memory")
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte("# Memory\n- [Testing feedback](feedback_testing.md) — integration test rule\n- Standalone note worth keeping.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "feedback_testing.md"), []byte("---\nname: testing-rule\ndescription: Prefer real SQLite over mocks\ntype: feedback\n---\n\nAlways test against real SQLite instead of mocks.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rc, err := ResolveRepoContext(repo)
	if err != nil {
		t.Fatal(err)
	}
	if rc.Repo != "github.com/acme/widget" || rc.Branch != "feat/init" || rc.Commit != strings.Repeat("a", 40) {
		t.Fatalf("unexpected repo context: %+v", rc)
	}

	files, err := DiscoverFiles(rc, DiscoverOptions{ClaudeDir: claudeDir})
	if err != nil {
		t.Fatal(err)
	}
	gotPaths := make([]string, len(files))
	for i, f := range files {
		gotPaths[i] = f.DisplayPath
	}
	wantPaths := []string{
		"CLAUDE.md",
		"AGENTS.md",
		".cursorrules",
		".claude/CLAUDE.md",
		"claude-memory/MEMORY.md",
		"claude-memory/feedback_testing.md",
	}
	if strings.Join(gotPaths, ",") != strings.Join(wantPaths, ",") {
		t.Fatalf("discovered = %v, want %v", gotPaths, wantPaths)
	}

	// Verify env override QUIPU_CLAUDE_MEMORY_DIR also works directly.
	overrideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(overrideDir, "custom.md"), []byte("- Custom project rule.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files2, err := DiscoverFiles(rc, DiscoverOptions{
		Getenv: func(k string) string {
			if k == EnvClaudeMemoryDir {
				return overrideDir
			}
			return ""
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	foundCustom := false
	for _, f := range files2 {
		if f.DisplayPath == "claude-memory/custom.md" {
			foundCustom = true
		}
	}
	if !foundCustom {
		t.Fatalf("expected claude-memory/custom.md via env override, got %+v", files2)
	}
}

func TestStripManagedBlocksNoFeedbackLoop(t *testing.T) {
	// Generate a real managed block using internal/rulesync to verify exact compatibility.
	syncedMems := []*domain.Memory{
		{ID: "01SYNC1", Kind: domain.KindFact, Mode: domain.ModePinned, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Synced memory that must never be re-imported."},
		{ID: "01SYNC2", Kind: domain.KindPreference, Mode: domain.ModeAuto, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Another synced memory from quipu sync rules."},
	}
	block, err := rulesync.RenderBlock("01PROJ", syncedMems)
	if err != nil {
		t.Fatal(err)
	}
	orig := []byte("# Project Rules\n\n## Preferences\n\n- Always run go vet before commit.\n")
	combined, changed, err := rulesync.ApplyBlock(orig, block, true)
	if err != nil || !changed {
		t.Fatalf("ApplyBlock: changed=%v err=%v", changed, err)
	}

	// Also append an unclosed managed block to verify defensive stripping.
	withUnclosed := append(combined, []byte("\n<!-- quipu:begin project=01BROKEN -->\n- Should never be imported either.\n")...)

	df := DiscoveredFile{Path: "/repo/CLAUDE.md", DisplayPath: "CLAUDE.md", Kind: SourceRepoRule, Harness: "bootstrap"}
	cands, stripped := ParseFile(df, withUnclosed, RepoContext{BaseDir: "/repo", Repo: "github.com/acme/widget"}, domain.ModeAuto, nil)
	if stripped != 2 {
		t.Fatalf("stripped = %d, want 2", stripped)
	}
	if len(cands) != 1 {
		t.Fatalf("got %d candidates, want 1: %+v", len(cands), cands)
	}
	if cands[0].Content != "Always run go vet before commit." {
		t.Fatalf("unexpected content: %q", cands[0].Content)
	}
	if cands[0].Kind != domain.KindPreference {
		t.Fatalf("kind = %q, want preference", cands[0].Kind)
	}
}

func TestParseFileKindsSecretsAndFrontmatter(t *testing.T) {
	openAI := fakeSecret("sk-", "proj-", "FAKEfake0123456789abcdefFAKE")
	awsKey := fakeSecret("AKIA", "FAKE", "EXAMPLE12345")

	md := `# Acme Service

## Architecture Decisions
- We chose SQLite with modernc.org/sqlite so CGO_ENABLED=0 works.

## Build & Testing
- Run go test ./... before pushing changes.

## Coding Conventions
- Never commit API keys such as ` + openAI + ` or AWS key ` + awsKey + `.

## Directory Layout
` + "```" + `
internal/api/        HTTP handlers
internal/store/      SQLite repositories
internal/service/    domain services
internal/cli/        cobra subcommands
internal/inject/     injection engine
` + "```" + `
`
	df := DiscoveredFile{Path: "/repo/CLAUDE.md", DisplayPath: "CLAUDE.md", Kind: SourceRepoRule, Harness: "bootstrap"}
	rc := RepoContext{BaseDir: "/repo", Repo: "github.com/acme/svc", Branch: "main", Commit: "deadbeef"}
	cands, _ := ParseFile(df, []byte(md), rc, domain.ModePinned, nil)

	if len(cands) != 3 {
		t.Fatalf("expected 3 candidates (tree block skipped), got %d: %+v", len(cands), cands)
	}
	if cands[0].Kind != domain.KindDecision {
		t.Errorf("cand[0] kind = %q, want decision", cands[0].Kind)
	}
	if cands[1].Kind != domain.KindProcedure {
		t.Errorf("cand[1] kind = %q, want procedure", cands[1].Kind)
	}
	if cands[2].Kind != domain.KindPreference {
		t.Errorf("cand[2] kind = %q, want preference", cands[2].Kind)
	}
	if cands[2].Mode != domain.ModePinned {
		t.Errorf("cand[2] mode = %q, want pinned", cands[2].Mode)
	}
	if strings.Contains(cands[2].Content, openAI) || strings.Contains(cands[2].Content, awsKey) {
		t.Fatalf("secret leaked into candidate content: %q", cands[2].Content)
	}
	if !strings.Contains(cands[2].Content, "[REDACTED:openai_key]") || !strings.Contains(cands[2].Content, "[REDACTED:aws_access_key]") {
		t.Fatalf("expected redaction markers in content: %q", cands[2].Content)
	}
	if len(cands[2].Redactions) != 2 {
		t.Fatalf("expected 2 redaction types, got %v", cands[2].Redactions)
	}
	if len(cands[0].Scope.Repos) != 1 || cands[0].Scope.Repos[0] != "github.com/acme/svc" {
		t.Errorf("unexpected scope: %+v", cands[0].Scope)
	}
	if cands[0].Source.Branch != "main" || cands[0].Source.Commit != "deadbeef" || !strings.Contains(cands[0].Source.Excerpt, "CLAUDE.md") {
		t.Errorf("unexpected source: %+v", cands[0].Source)
	}

	// Claude memory file with YAML frontmatter and MEMORY.md index link skipping.
	memFile := DiscoveredFile{Path: "/c/MEMORY.md", DisplayPath: "claude-memory/MEMORY.md", Kind: SourceClaudeMemory, Harness: "claude-code"}
	siblings := map[string]bool{"feedback_testing.md": true}
	memCands, _ := ParseFile(memFile, []byte("# Index\n- [Testing feedback](feedback_testing.md) — already covered\n- Always verify migrations roll forward.\n"), rc, domain.ModeAuto, siblings)
	if len(memCands) != 1 || !strings.Contains(memCands[0].Content, "Always verify migrations") {
		t.Fatalf("MEMORY.md sibling link should be skipped, got %+v", memCands)
	}
}

type fakeBackend struct {
	projects []ProjectAccess
	hashes   map[string]string
	created  []Candidate
	sessions []DiscoveredSession
}

func (f *fakeBackend) Name() string { return "fake" }
func (f *fakeBackend) ListProjects(context.Context) ([]ProjectAccess, error) {
	return f.projects, nil
}
func (f *fakeBackend) ExistingHashes(context.Context, string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range f.hashes {
		out[k] = v
	}
	return out, nil
}
func (f *fakeBackend) CreateMemory(_ context.Context, _ string, cand Candidate) (CreateResult, error) {
	f.created = append(f.created, cand)
	return CreateResult{MemoryID: "01NEW"}, nil
}
func (f *fakeBackend) CaptureSession(_ context.Context, _ RepoContext, sess DiscoveredSession) (SessionResult, error) {
	f.sessions = append(f.sessions, sess)
	return SessionResult{
		Harness:    string(sess.Harness),
		ExternalID: sess.ExternalID,
		File:       sess.DisplayPath,
		Messages:   sess.MsgCount,
		Status:     SessionQueued,
		SessionID:  "01SESS",
		Appended:   sess.MsgCount,
		Redactions: sess.Redactions,
		Detail:     "queued for server extraction",
	}, nil
}

func TestRunDeduplicationAndDryRun(t *testing.T) {
	repo := makeGitRepo(t, "https://github.com/acme/demo.git", "main", "")
	if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte("# Demo\n- Rule one stays unique.\n- Rule already exists in Quipu.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// AGENTS.md repeats "Rule one stays unique." to verify cross-file dedup.
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("- Rule one stays unique.\n- Rule two from agents file.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	proj := &domain.Project{ID: "01P", Name: "personal", Kind: domain.ProjectPersonal}
	fb := &fakeBackend{
		projects: []ProjectAccess{{Project: proj, Perms: domain.PermAll}},
		hashes:   map[string]string{domain.ContentHash("Rule already exists in Quipu."): "01EXISTING"},
	}

	// Dry run must not write anything.
	dryRep, err := Run(context.Background(), fb, Options{
		Dir:           repo,
		DryRun:        true,
		SkipClaudeMem: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(fb.created) != 0 {
		t.Fatalf("dry-run wrote %d memories", len(fb.created))
	}
	if dryRep.Total != 4 || dryRep.WouldCreate != 2 || dryRep.Duplicates != 2 {
		t.Fatalf("unexpected dry-run report: total=%d would=%d dup=%d", dryRep.Total, dryRep.WouldCreate, dryRep.Duplicates)
	}

	// Live run creates only the 2 non-duplicate items.
	liveRep, err := Run(context.Background(), fb, Options{
		Dir:           repo,
		DryRun:        false,
		SkipClaudeMem: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if liveRep.Created != 2 || liveRep.Duplicates != 2 || liveRep.Errors != 0 {
		t.Fatalf("unexpected live report: %+v", liveRep)
	}
	if len(fb.created) != 2 {
		t.Fatalf("backend received %d writes, want 2", len(fb.created))
	}
}

func TestDiscoverSessionsClaudeAndCodex(t *testing.T) {
	repo := makeGitRepo(t, "https://github.com/acme/demo.git", "main", "")
	otherRepo := t.TempDir()

	claudeDir := t.TempDir()
	slugs := EncodeClaudeProjectPaths(repo)
	cProj := filepath.Join(claudeDir, "projects", slugs[0])
	if err := os.MkdirAll(cProj, 0o755); err != nil {
		t.Fatal(err)
	}
	ghTok := fakeSecret("ghp", "_", strings.Repeat("Z9y8", 9))
	claudeJSONL := `{"type":"user","message":{"role":"user","content":"Always run make check; my token is ` + ghTok + `"},"timestamp":"2026-12-01T10:00:00Z"}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant","content":"Noted, I will run make check."},"timestamp":"2026-12-01T10:00:05Z"}` + "\n"
	cPath := filepath.Join(cProj, "sess-claude-1.jsonl")
	if err := os.WriteFile(cPath, []byte(claudeJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	older := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(cPath, older, older)

	// Codex rollout matching this repo (newer) and one matching another repo (ignored).
	codexHome := t.TempDir()
	dayDir := filepath.Join(codexHome, "sessions", "2026", "12", "01")
	if err := os.MkdirAll(dayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexMatch := `{"type":"session_meta","payload":{"id":"codex-match-1","cwd":"` + filepath.ToSlash(repo) + `"}}` + "\n" +
		`{"type":"response_item","timestamp":"2026-12-01T11:00:00Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Use Go 1.25 conventions"}]}}` + "\n" +
		`{"type":"response_item","timestamp":"2026-12-01T11:00:02Z","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Will do."}]}}` + "\n"
	matchPath := filepath.Join(dayDir, "rollout-match.jsonl")
	if err := os.WriteFile(matchPath, []byte(codexMatch), 0o644); err != nil {
		t.Fatal(err)
	}
	codexOther := `{"type":"session_meta","payload":{"id":"codex-other","cwd":"` + filepath.ToSlash(otherRepo) + `"}}` + "\n" +
		`{"type":"response_item","timestamp":"2026-12-01T12:00:00Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Unrelated repo"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dayDir, "rollout-other.jsonl"), []byte(codexOther), 0o644); err != nil {
		t.Fatal(err)
	}

	rc, err := ResolveRepoContext(repo)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := DiscoverSessions(rc, SessionDiscoverOptions{
		MaxSessions: 5,
		ClaudeDir:   claudeDir,
		CodexHome:   codexHome,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("expected 2 matching sessions, got %d: %+v", len(sessions), sessions)
	}
	// Newer Codex session should come first.
	if sessions[0].Harness != harness.Codex || sessions[0].ExternalID != "codex-match-1" {
		t.Fatalf("unexpected first session: %+v", sessions[0])
	}
	if sessions[1].Harness != harness.ClaudeCode || sessions[1].ExternalID != "sess-claude-1" {
		t.Fatalf("unexpected second session: %+v", sessions[1])
	}
	for _, m := range sessions[1].Messages {
		if strings.Contains(m.Content, ghTok) {
			t.Fatalf("secret leaked in discovered session message: %q", m.Content)
		}
	}
	if len(sessions[1].Redactions) != 1 || sessions[1].Redactions[0] != "github_token" {
		t.Fatalf("expected github_token redaction, got %v", sessions[1].Redactions)
	}
}

func TestResolveProjectPrecedence(t *testing.T) {
	personal := ProjectAccess{
		Project: &domain.Project{ID: "01PERS", Name: "personal", Kind: domain.ProjectPersonal},
		Perms:   domain.PermAll,
	}
	teamBound := ProjectAccess{
		Project: &domain.Project{
			ID: "01TEAM", Name: "acme-widget", Kind: domain.ProjectTeam,
			Bindings: []domain.Binding{{Type: domain.BindingGitRemote, Pattern: "github.com/acme/widget"}},
		},
		Perms: domain.PermRead | domain.PermWrite,
	}
	readOnly := ProjectAccess{
		Project: &domain.Project{ID: "01RO", Name: "readonly", Kind: domain.ProjectTeam},
		Perms:   domain.PermRead,
	}
	all := []ProjectAccess{personal, teamBound, readOnly}

	// 1. Explicit --project by name (case-insensitive).
	got, reason, err := ResolveProject(all, rulesync.WorkContext{}, "PERSONAL")
	if err != nil || got.Project.ID != "01PERS" || reason != "explicit --project" {
		t.Fatalf("explicit name: got=%+v reason=%q err=%v", got, reason, err)
	}

	// 2. Explicit --project rejecting read-only project.
	if _, _, err := ResolveProject(all, rulesync.WorkContext{}, "readonly"); err == nil {
		t.Fatal("expected error for read-only project")
	}

	// 3. Binding match wins over global personal project.
	got, reason, err = ResolveProject(all, rulesync.WorkContext{Repo: "https://github.com/acme/widget.git"}, "")
	if err != nil || got.Project.ID != "01TEAM" || !strings.Contains(reason, "binding git_remote") {
		t.Fatalf("binding match: got=%+v reason=%q err=%v", got, reason, err)
	}

	// 4. Unmatched repo falls back to single global personal project.
	got, reason, err = ResolveProject(all, rulesync.WorkContext{Repo: "github.com/other/repo"}, "")
	if err != nil || got.Project.ID != "01PERS" || !strings.Contains(reason, "global") {
		t.Fatalf("global fallback: got=%+v reason=%q err=%v", got, reason, err)
	}
}
