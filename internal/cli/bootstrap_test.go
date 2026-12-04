package cli

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/bootstrap"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/rulesync"
	"github.com/evilgaoshu/quipu/internal/server"
	"github.com/evilgaoshu/quipu/internal/service"
)

func bootstrapFakeKey(parts ...string) string { return strings.Join(parts, "") }

func createSampleRepo(t *testing.T) (repo string, fakeOpenAI string) {
	t.Helper()
	repo = t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git", "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, ".git", "refs", "heads", "main"), []byte(strings.Repeat("b", 40)+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("[remote \"origin\"]\n\turl = https://github.com/acme/quipu-demo.git\n"), 0o644)

	fakeOpenAI = bootstrapFakeKey("sk-", "proj-", "FAKEbootstrap0123456789abcdef")

	syncedBlock, err := rulesync.RenderBlock("01PROJ", []*domain.Memory{
		{ID: "01SYNC", Kind: domain.KindFact, Mode: domain.ModePinned, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Already synced by quipu sync rules."},
	})
	if err != nil {
		t.Fatal(err)
	}
	claudeMD := `# Quipu Demo

## Coding Rules
- Always run gofmt and go vet before committing.
- Never hardcode keys like ` + fakeOpenAI + ` in source files.

## Build & Test
- Run go test ./... to verify all packages.
`
	withManaged, _, err := rulesync.ApplyBlock([]byte(claudeMD), syncedBlock, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), withManaged, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".cursorrules"), []byte("- Prefer small, focused functions.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return repo, fakeOpenAI
}

func TestBootstrapCLILocalEndToEnd(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_API_KEY", "")
	t.Setenv("QUIPU_URL", "")
	t.Setenv("QUIPU_SERVER_URL", "")
	t.Setenv("QUIPU_PROFILE", "")

	if code, out, errOut := run(t, "--home", home, "init", "--non-interactive", "--provider", "none"); code != 0 {
		t.Fatalf("init failed: code=%d out=%s err=%s", code, out, errOut)
	}

	repo, fakeOpenAI := createSampleRepo(t)
	claudeMemDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(claudeMemDir, "feedback_ci.md"), []byte("---\nname: ci-check\ntype: feedback\n---\n\nAlways verify contract golden snapshots when adding CLI flags.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Dry run previews discovered files & redacted memories without writing to DB.
	code, out, errOut := run(t, "--home", home, "bootstrap", "--dir", repo, "--claude-memory-dir", claudeMemDir, "--dry-run")
	if code != 0 {
		t.Fatalf("bootstrap --dry-run failed: code=%d out=%s err=%s", code, out, errOut)
	}
	for _, want := range []string{
		"CLAUDE.md",
		".cursorrules",
		"claude-memory/feedback_ci.md",
		"1 quipu managed block(s) stripped",
		"Dry run (nothing written)",
		"[REDACTED:openai_key]",
		"would_create",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, fakeOpenAI) {
		t.Fatalf("raw secret leaked in dry-run output:\n%s", out)
	}
	if strings.Contains(out, "Already synced by quipu sync rules.") {
		t.Fatalf("managed block content leaked into dry-run output:\n%s", out)
	}

	// Verify DB still has 0 memories after dry-run.
	a := openTestApp(t, home)
	p, err := defaultUser(context.Background(), a, "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := a.Memories.ListPage(context.Background(), p, service.ListMemoriesInput{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("dry-run wrote %d memories", len(page.Items))
	}
	_ = a.Close()

	// 2. Real bootstrap with --mode pinned --json writes all 5 candidates.
	code, out, errOut = run(t, "--home", home, "bootstrap", "--dir", repo, "--claude-memory-dir", claudeMemDir, "--mode", "pinned", "--json")
	if code != 0 {
		t.Fatalf("bootstrap live failed: code=%d out=%s err=%s", code, out, errOut)
	}
	var rep bootstrap.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("decode JSON report: %v\n%s", err, out)
	}
	if rep.DryRun || rep.Backend != "local" || rep.Created != 5 || rep.Duplicates != 0 || rep.Redacted != 1 || rep.ManagedBlocksStripped != 1 {
		t.Fatalf("unexpected live report: %+v", rep)
	}
	if strings.Contains(out, fakeOpenAI) {
		t.Fatalf("raw secret leaked in JSON output:\n%s", out)
	}

	// Verify stored memories in DB.
	a = openTestApp(t, home)
	page, err = a.Memories.ListPage(context.Background(), p, service.ListMemoriesInput{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 5 {
		t.Fatalf("stored memories = %d, want 5", len(page.Items))
	}
	for _, m := range page.Items {
		if m.Mode != domain.ModePinned {
			t.Errorf("memory %s mode = %q, want pinned", m.ID, m.Mode)
		}
		if m.Trust != domain.TrustHuman {
			t.Errorf("memory %s trust = %q, want human", m.ID, m.Trust)
		}
		if len(m.Scope.Repos) != 1 || m.Scope.Repos[0] != "github.com/acme/quipu-demo" {
			t.Errorf("memory %s scope = %+v, want repo scope", m.ID, m.Scope)
		}
		if m.Source.Repo != "github.com/acme/quipu-demo" || m.Source.Branch != "main" {
			t.Errorf("memory %s source = %+v", m.ID, m.Source)
		}
		if strings.Contains(m.Content, fakeOpenAI) {
			t.Fatalf("raw secret stored in DB: %q", m.Content)
		}
	}
	_ = a.Close()

	// 3. Re-running bootstrap deduplicates all 5 memories (0 created, 5 duplicates).
	code, out, errOut = run(t, "--home", home, "bootstrap", "--dir", repo, "--claude-memory-dir", claudeMemDir, "--json")
	if code != 0 {
		t.Fatalf("second bootstrap failed: code=%d out=%s err=%s", code, out, errOut)
	}
	var rep2 bootstrap.Report
	if err := json.Unmarshal([]byte(out), &rep2); err != nil {
		t.Fatalf("decode second JSON report: %v\n%s", err, out)
	}
	if rep2.Created != 0 || rep2.Duplicates != 5 || rep2.Errors != 0 {
		t.Fatalf("second run should deduplicate all 5: %+v", rep2)
	}
}

func TestBootstrapCLIRemoteProfileAndSessions(t *testing.T) {
	// Set up a server backed by its own DB.
	serverHome := filepath.Join(t.TempDir(), "srv")
	if code, out, errOut := run(t, "--home", serverHome, "init", "--non-interactive", "--provider", "none", "--extractor", "auto"); code != 0 {
		t.Fatalf("server init: %d %s %s", code, out, errOut)
	}
	a := openTestApp(t, serverHome)
	p, err := defaultUser(context.Background(), a, "")
	if err != nil {
		t.Fatal(err)
	}
	// Create an agent with write permission on the default personal project.
	projs, err := a.Projects.List(context.Background(), p)
	if err != nil || len(projs) == 0 {
		t.Fatalf("projects: %v %d", err, len(projs))
	}
	ag, err := a.Agents.Create(context.Background(), p, service.CreateAgentInput{Name: "remote-claude", Harness: "claude-code"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Grants.Put(context.Background(), p, ag.ID, projs[0].Project.ID, domain.PermRead|domain.PermInject|domain.PermWrite|domain.PermUpdate); err != nil {
		t.Fatal(err)
	}
	_, apiKey, err := a.Agents.CreateKey(context.Background(), p, ag.ID, service.CreateKeyInput{Name: "k"})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(server.Handler(a))
	defer ts.Close()

	// Client home has ONLY client.toml (no local SQLite DB!).
	clientHome := filepath.Join(t.TempDir(), "cli")
	if _, err := hook.SaveClientConfig(clientHome, &hook.ClientConfig{
		Profile: "dev",
		Profiles: map[string]*hook.Profile{
			"dev": {ServerURL: ts.URL, APIKey: apiKey},
		},
	}); err != nil {
		t.Fatal(err)
	}

	repo, _ := createSampleRepo(t)
	claudeDir := t.TempDir()
	slugs := bootstrap.EncodeClaudeProjectPaths(repo)
	sessDir := filepath.Join(claudeDir, "projects", slugs[0])
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessLine := `{"type":"user","message":{"role":"user","content":"Remember that releases always need tag v1.x"},"timestamp":"2026-12-01T10:00:00Z"}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant","content":"Got it, I will remember the release tag rule."},"timestamp":"2026-12-01T10:00:02Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(sessDir, "session-remote-1.jsonl"), []byte(sessLine), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("QUIPU_API_KEY", "")
	t.Setenv("QUIPU_URL", "")
	t.Setenv("QUIPU_SERVER_URL", "")
	t.Setenv("QUIPU_PROFILE", "")

	code, out, errOut := run(t, "--home", clientHome, "bootstrap", "--dir", repo, "--claude-dir", claudeDir, "--from-sessions", "--json")
	if code != 0 {
		t.Fatalf("remote bootstrap failed: code=%d out=%s err=%s", code, out, errOut)
	}
	var rep bootstrap.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("decode remote JSON: %v\n%s", err, out)
	}
	if rep.Backend != "remote" || rep.Created != 4 || rep.Errors != 0 {
		t.Fatalf("unexpected remote report: %+v", rep)
	}
	if len(rep.Sessions) != 1 || rep.Sessions[0].Appended != 2 || rep.Sessions[0].Status != bootstrap.SessionClientPending {
		t.Fatalf("unexpected remote session capture result: %+v", rep.Sessions)
	}
}

func TestBootstrapOfflineDryRunWithoutInit(t *testing.T) {
	emptyHome := filepath.Join(t.TempDir(), "uninit")
	repo, _ := createSampleRepo(t)
	t.Setenv("QUIPU_API_KEY", "")
	t.Setenv("QUIPU_URL", "")
	t.Setenv("QUIPU_SERVER_URL", "")
	t.Setenv("QUIPU_PROFILE", "")

	code, out, errOut := run(t, "--home", emptyHome, "bootstrap", "--dir", repo, "--no-claude-memory", "--dry-run")
	if code != 0 {
		t.Fatalf("offline dry-run should succeed: code=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(out, "Dry run (nothing written)") || !strings.Contains(out, "duplicate checks skipped") {
		t.Fatalf("unexpected offline dry-run output:\n%s", out)
	}
}

func TestInstallShowsBootstrapTipWhenConventionsExist(t *testing.T) {
	userHome := t.TempDir()
	quipuHome := filepath.Join(userHome, ".quipu")
	t.Setenv("HOME", userHome)
	t.Setenv("QUIPU_API_KEY", "")
	t.Setenv("QUIPU_URL", "")
	t.Setenv("QUIPU_PROFILE", "")

	if code, out, errOut := run(t, "--home", quipuHome, "init", "--non-interactive", "--provider", "none"); code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}

	// Project dir WITH CLAUDE.md -> tip is printed.
	withConv := t.TempDir()
	if err := os.WriteFile(filepath.Join(withConv, "CLAUDE.md"), []byte("# Conventions\n- Always write tests.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := run(t, "--home", quipuHome, "install", "claude-code", "--scope", "project", "--project-dir", withConv, "--quipu-bin", "/opt/quipu/bin/quipu")
	if code != 0 {
		t.Fatalf("install with conventions failed: %d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(out, "quipu bootstrap --dry-run") || !strings.Contains(out, "CLAUDE.md") {
		t.Errorf("expected bootstrap tip in install output:\n%s", out)
	}

	// Project dir WITHOUT convention files -> tip is NOT printed.
	emptyDir := t.TempDir()
	code, out, errOut = run(t, "--home", quipuHome, "install", "claude-code", "--scope", "project", "--project-dir", emptyDir, "--quipu-bin", "/opt/quipu/bin/quipu")
	if code != 0 {
		t.Fatalf("install without conventions failed: %d out=%s err=%s", code, out, errOut)
	}
	if strings.Contains(out, "quipu bootstrap") {
		t.Errorf("did not expect bootstrap tip in empty dir:\n%s", out)
	}
}

func TestBootstrapLocalSessionsFailCleanWithoutAgentAndCaptureWithAgent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_API_KEY", "")
	t.Setenv("QUIPU_URL", "")
	t.Setenv("QUIPU_SERVER_URL", "")
	t.Setenv("QUIPU_PROFILE", "")

	if code, out, errOut := run(t, "--home", home, "init", "--non-interactive", "--provider", "none", "--extractor", "auto"); code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}

	repo := t.TempDir()
	claudeDir := t.TempDir()
	slugs := bootstrap.EncodeClaudeProjectPaths(repo)
	sessDir := filepath.Join(claudeDir, "projects", slugs[0])
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessLine := `{"type":"user","message":{"role":"user","content":"Always run make lint before PRs."},"timestamp":"2026-12-01T10:00:00Z"}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant","content":"Understood."},"timestamp":"2026-12-01T10:00:02Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(sessDir, "local-sess-1.jsonl"), []byte(sessLine), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Before any agent exists: fails clean (exit 0, session marked skipped with helpful detail).
	code, out, errOut := run(t, "--home", home, "bootstrap", "--dir", repo, "--claude-dir", claudeDir, "--sessions", "2", "--json")
	if code != 0 {
		t.Fatalf("bootstrap sessions without agent failed: code=%d out=%s err=%s", code, out, errOut)
	}
	var rep1 bootstrap.Report
	if err := json.Unmarshal([]byte(out), &rep1); err != nil {
		t.Fatalf("decode rep1: %v\n%s", err, out)
	}
	if len(rep1.Sessions) != 1 || rep1.Sessions[0].Status != bootstrap.SessionSkipped || !strings.Contains(rep1.Sessions[0].Detail, "quipu install") {
		t.Fatalf("expected skipped session with install hint, got %+v", rep1.Sessions)
	}

	// 2. After creating an agent: captures the session cleanly and marks client_pending.
	if code, out, errOut := run(t, "--home", home, "agent", "create", "cc-local", "--harness", "claude-code"); code != 0 {
		t.Fatalf("agent create: %d %s %s", code, out, errOut)
	}
	code, out, errOut = run(t, "--home", home, "bootstrap", "--dir", repo, "--claude-dir", claudeDir, "--sessions", "2", "--json")
	if code != 0 {
		t.Fatalf("bootstrap sessions with agent failed: code=%d out=%s err=%s", code, out, errOut)
	}
	var rep2 bootstrap.Report
	if err := json.Unmarshal([]byte(out), &rep2); err != nil {
		t.Fatalf("decode rep2: %v\n%s", err, out)
	}
	if len(rep2.Sessions) != 1 || rep2.Sessions[0].Appended != 2 || rep2.Sessions[0].Status != bootstrap.SessionClientPending {
		t.Fatalf("expected captured client_pending session, got %+v", rep2.Sessions)
	}
}
