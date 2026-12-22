package extractworker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/extract"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/service"
)

func TestClaudeRunnerIsolationAndParsing(t *testing.T) {
	dir := t.TempDir()
	captureFile := filepath.Join(dir, "capture.json")
	fakeBin := filepath.Join(dir, "fake-claude")
	script := `#!/usr/bin/env python3
import json, os, sys
args = sys.argv[1:]
settings_path = args[args.index("--settings") + 1]
mcp_path = args[args.index("--mcp-config") + 1]
rec = {
    "args": args,
    "stdin": sys.stdin.read(),
    "cwd": os.getcwd(),
    "hook_disable": os.environ.get("QUIPU_HOOK_DISABLE"),
    "settings": open(settings_path).read(),
    "mcp": open(mcp_path).read(),
}
open(os.environ["CAPTURE_OUT"], "w").write(json.dumps(rec))
print(json.dumps({
    "type": "result",
    "subtype": "success",
    "is_error": False,
    "duration_ms": 1420,
    "result": json.dumps({"memories": [{"op": "add", "kind": "procedure", "content": "Run make test.", "mode": "auto", "target": "project", "confidence": 0.95, "evidence": "run make test", "conflicts_with": [], "reason": "stated"}]}),
    "usage": {"input_tokens": 900, "cache_creation_input_tokens": 100, "cache_read_input_tokens": 200, "output_tokens": 180},
    "modelUsage": {"claude-haiku-4-5-20251001": {}}
}))
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAPTURE_OUT", captureFile)
	// Point CLAUDE_CONFIG_DIR to an isolated dir so host ~/.claude/settings.json
	// does not leak into this test.
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "empty-claude-cfg"))

	r := &ClaudeRunner{Bin: fakeBin}
	res, err := r.Run(context.Background(), RunRequest{
		SystemPrompt: "SYSTEM PROMPT",
		UserPrompt:   "USER PROMPT",
		Model:        "haiku",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Model != "claude-haiku-4-5-20251001" || res.InputTokens != 1200 || res.OutputTokens != 180 || res.DurationMS != 1420 {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(res.RawOutput, "Run make test.") {
		t.Fatalf("raw output = %q", res.RawOutput)
	}

	b, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatal(err)
	}
	var capRec struct {
		Args        []string `json:"args"`
		Stdin       string   `json:"stdin"`
		HookDisable string   `json:"hook_disable"`
		Settings    string   `json:"settings"`
		MCP         string   `json:"mcp"`
	}
	if err := json.Unmarshal(b, &capRec); err != nil {
		t.Fatal(err)
	}
	if capRec.HookDisable != "1" {
		t.Fatalf("QUIPU_HOOK_DISABLE = %q, want 1", capRec.HookDisable)
	}
	if capRec.Stdin != "USER PROMPT" {
		t.Fatalf("stdin = %q", capRec.Stdin)
	}
	if capRec.Settings != `{"disableAllHooks":true,"hooks":{}}` || capRec.MCP != `{"mcpServers":{}}` {
		t.Fatalf("isolation files: settings=%q mcp=%q", capRec.Settings, capRec.MCP)
	}
	joined := strings.Join(capRec.Args, " ")
	for _, want := range []string{"-p", "--model haiku", "--output-format json", "--setting-sources project", "--strict-mcp-config", "--system-prompt SYSTEM PROMPT"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q missing %q", joined, want)
		}
	}
	// Verify --tools "" is passed as two separate arguments.
	foundTools := false
	for i := 0; i+1 < len(capRec.Args); i++ {
		if capRec.Args[i] == "--tools" && capRec.Args[i+1] == "" {
			foundTools = true
			break
		}
	}
	if !foundTools {
		t.Fatalf("args %q missing separate --tools \"\" arguments", capRec.Args)
	}
}

func TestClaudeRunnerExtractsEnvelopeErrorOnNonZeroExit(t *testing.T) {
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "fake-claude-fail")
	script := `#!/usr/bin/env python3
import json, sys
print(json.dumps({
    "type": "result",
    "is_error": True,
    "usage": {"input_tokens": 0, "output_tokens": 0, "padding": "x" * 600},
    "result": "Not logged in · Please run /login"
}))
sys.exit(1)
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &ClaudeRunner{Bin: fakeBin}
	_, err := r.Run(context.Background(), RunRequest{SystemPrompt: "S", UserPrompt: "U"})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "Not logged in") {
		t.Fatalf("error = %q, want envelope result message", err.Error())
	}
}

func TestCodexRunnerIsolationAndParsing(t *testing.T) {
	dir := t.TempDir()
	captureFile := filepath.Join(dir, "capture.json")
	srcCodexHome := filepath.Join(dir, "src-codex")
	if err := os.MkdirAll(srcCodexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcCodexHome, "auth.json"), []byte(`{"token":"fake-auth"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", srcCodexHome)
	t.Setenv("CAPTURE_OUT", captureFile)

	fakeBin := filepath.Join(dir, "fake-codex")
	script := `#!/usr/bin/env python3
import json, os, sys
codex_home = os.environ.get("CODEX_HOME", "")
rec = {
    "args": sys.argv[1:],
    "stdin": sys.stdin.read(),
    "hook_disable": os.environ.get("QUIPU_HOOK_DISABLE"),
    "codex_home": codex_home,
    "has_auth": os.path.exists(os.path.join(codex_home, "auth.json")),
    "has_hooks": os.path.exists(os.path.join(codex_home, "hooks.json")),
}
open(os.environ["CAPTURE_OUT"], "w").write(json.dumps(rec))
print(json.dumps({"type": "thread.started", "thread_id": "t1"}))
print(json.dumps({"type": "item.completed", "item": {"type": "agent_message", "text": "{\"memories\":[]}"}}))
print(json.dumps({"type": "turn.completed", "usage": {"input_tokens": 500, "cached_input_tokens": 100, "output_tokens": 42}}))
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	r := &CodexRunner{Bin: fakeBin}
	res, err := r.Run(context.Background(), RunRequest{
		SystemPrompt: "SYS",
		UserPrompt:   "USR",
		Model:        "gpt-5-codex-mini",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.RawOutput != `{"memories":[]}` || res.InputTokens != 600 || res.OutputTokens != 42 {
		t.Fatalf("result = %+v", res)
	}
	b, _ := os.ReadFile(captureFile)
	var capRec struct {
		Args        []string `json:"args"`
		Stdin       string   `json:"stdin"`
		HookDisable string   `json:"hook_disable"`
		CodexHome   string   `json:"codex_home"`
		HasAuth     bool     `json:"has_auth"`
		HasHooks    bool     `json:"has_hooks"`
	}
	_ = json.Unmarshal(b, &capRec)
	if capRec.HookDisable != "1" || !capRec.HasAuth || capRec.HasHooks || capRec.CodexHome == srcCodexHome {
		t.Fatalf("codex isolation failed: %+v", capRec)
	}
	if !strings.Contains(capRec.Stdin, "SYS") || !strings.Contains(capRec.Stdin, "USR") {
		t.Fatalf("stdin missing prompts: %q", capRec.Stdin)
	}
}

func TestEndToEndNoLLMServerHookAndWorker(t *testing.T) {
	// Real Quipu server with NO platform LLM and extractor="auto", with review enabled on project.
	env := apitest.New(t, func(c *config.Config) {
		c.LLM = config.ProviderConfig{}
		c.Capture.Extractor = config.ExtractorAuto
		c.Capture.Summaries = true
		c.Capture.ClientLease = config.Duration(2 * time.Minute)
	})
	// Enable review queue on the personal project so extracted memories are reviewable.
	reviewOn := service.ExtractionReview
	_, err := env.App.Projects.PutSettings(env.Ctx, env.Alice, env.Project.ID, service.ProjectSettingsInput{
		Extraction: &reviewOn,
	})
	env.Must(err)

	_, apiKey := env.Agent(env.Alice, "claude-code@local", domain.PermRead|domain.PermInject|domain.PermWrite|domain.PermUpdate, env.Project)
	srv := env.Server

	// Fake `claude` binary returning a valid extraction proposal.
	binDir := t.TempDir()
	fakeClaude := filepath.Join(binDir, "claude")
	script := `#!/usr/bin/env python3
import json, os, sys
assert os.environ.get("QUIPU_HOOK_DISABLE") == "1", "recursion guard missing"
prompt = sys.stdin.read()
assert "make verify-db" in prompt, "transcript missing from prompt"
if "<current_summary>" in prompt:
    print(json.dumps({"type": "result", "is_error": False, "duration_ms": 50,
        "result": json.dumps({"title": "Set up verify-db", "goal": "Check schema changes", "status": "done"}),
        "usage": {"input_tokens": 30, "output_tokens": 7}, "modelUsage": {"claude-haiku-4-5": {}}}))
    sys.exit(0)
print(json.dumps({
    "type": "result",
    "is_error": False,
    "duration_ms": 950,
    "result": json.dumps({"memories": [{
        "op": "add",
        "target_id": None,
        "kind": "procedure",
        "content": "Always run make verify-db before pushing schema changes.",
        "mode": "auto",
        "target": "project",
        "confidence": 0.95,
        "evidence": "always run make verify-db before pushing",
        "conflicts_with": [],
        "reason": "explicit team convention"
    }]}),
    "usage": {"input_tokens": 800, "output_tokens": 120},
    "modelUsage": {"claude-haiku-4-5": {}}
}))
`
	if err := os.WriteFile(fakeClaude, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// Prepare git repo + transcript and invoke real `hook.Run` for Stop & SessionEnd.
	repo := t.TempDir()
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("[remote \"origin\"]\n\turl = git@github.com:acme/e2e.git\n"), 0o644)
	transcript := filepath.Join(repo, "session.jsonl")
	lines := `{"type":"user","message":{"role":"user","content":"Remember: always run make verify-db before pushing schema changes."}}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant","content":"Noted, I will run make verify-db."}}` + "\n"
	os.WriteFile(transcript, []byte(lines), 0o600)

	home := t.TempDir()
	getenv := func(k string) string {
		switch k {
		case "QUIPU_URL":
			return srv.URL
		case "QUIPU_API_KEY":
			return apiKey
		default:
			return ""
		}
	}

	// Hook triggers SpawnWorker on SessionEnd -> run extractworker.Run directly using fakeClaude.
	var workerSummary *Summary
	var workerErr error
	spawn := func(ctx context.Context, req hook.SpawnWorkerRequest) error {
		workerSummary, workerErr = Run(ctx, Options{
			Home:      home,
			ServerURL: srv.URL,
			APIKey:    apiKey,
			Harness:   req.Harness,
			SessionID: req.SessionID,
			Bin:       fakeClaude,
			Getenv:    getenv,
		})
		return workerErr
	}

	send := func(event string) {
		body, _ := json.Marshal(map[string]any{
			"session_id":      "e2e-session-1",
			"cwd":             repo,
			"transcript_path": transcript,
			"hook_event_name": event,
		})
		var out strings.Builder
		code := hook.Run(context.Background(), hook.Options{
			Harness:     harness.ClaudeCode,
			Event:       event,
			Stdin:       strings.NewReader(string(body)),
			Stdout:      &out,
			Home:        home,
			Getenv:      getenv,
			SpawnWorker: spawn,
		})
		if code != 0 {
			t.Fatalf("%s exit code %d", event, code)
		}
	}
	send("Stop")
	send("SessionEnd")

	if workerErr != nil {
		t.Fatalf("worker error: %v", workerErr)
	}
	if workerSummary == nil || workerSummary.Claimed != 1 || workerSummary.OK != 1 {
		t.Fatalf("worker summary = %+v", workerSummary)
	}

	// Verify memory is in the review queue with full provenance and extraction_runs recorded client model.
	revs, err := env.App.Reviews.List(env.Ctx, env.Alice, service.ListReviewsInput{})
	env.Must(err)
	if len(revs.Items) != 1 {
		t.Fatalf("expected 1 pending review, got %d", len(revs.Items))
	}
	mem, err := env.App.Memories.Get(env.Ctx, env.Alice, revs.Items[0].MemoryID)
	env.Must(err)
	if !strings.Contains(mem.Content, "make verify-db") {
		t.Fatalf("memory content = %q", mem.Content)
	}
	if mem.Status != domain.StatusPending || mem.Source.SessionID == "" || mem.Source.Harness != "claude-code" ||
		mem.Source.Repo != "github.com/acme/e2e" || mem.Source.Excerpt == "" {
		t.Fatalf("memory status/provenance = %+v", mem)
	}
	runs, err := env.App.Store.ListExtractionRuns(env.Ctx, mem.Source.SessionID, 10)
	env.Must(err)
	if len(runs) != 1 || runs[0].Status != extract.RunOK || runs[0].Model != "client:claude-code/claude-haiku-4-5" {
		t.Fatalf("extraction_runs = %+v", runs)
	}
	// The second harness call produced the session summary.
	sum, err := env.App.Store.GetSessionSummary(env.Ctx, mem.Source.SessionID)
	env.Must(err)
	if sum.Title != "Set up verify-db" || runs[0].LLMCalls != 2 || runs[0].OutputTokens != 127 || runs[0].Error != "" {
		t.Fatalf("summary = %+v, run = %+v", sum, runs[0])
	}
}

type runnerFunc func(context.Context, RunRequest) (*RunResult, error)

func (f runnerFunc) Run(ctx context.Context, req RunRequest) (*RunResult, error) { return f(ctx, req) }

func (f runnerFunc) Harness() harness.Name { return harness.ClaudeCode }

func TestAddSummary(t *testing.T) {
	work := &extract.ClaimResult{SummarySystemPrompt: "sys", SummaryUserPrompt: "user"}
	calls := 0
	ok := runnerFunc(func(_ context.Context, req RunRequest) (*RunResult, error) {
		calls++
		if req.SystemPrompt != "sys" || req.UserPrompt != "user" || req.Model != "m" {
			t.Errorf("request = %+v", req)
		}
		return &RunResult{RawOutput: "{}", InputTokens: 5, OutputTokens: 2, DurationMS: 9}, nil
	})
	fail := runnerFunc(func(context.Context, RunRequest) (*RunResult, error) { return nil, errors.New("boom") })
	base := extract.SubmitInput{RawOutput: "memories", InputTokens: 10, OutputTokens: 1, DurationMS: 100}

	sub := base
	addSummary(context.Background(), ok, work, "m", time.Minute, &sub)
	if sub.SummaryOutput != "{}" || sub.SummaryError != "" || sub.InputTokens != 15 || sub.OutputTokens != 3 || sub.DurationMS != 109 {
		t.Errorf("ok: %+v", sub)
	}
	sub = base
	addSummary(context.Background(), fail, work, "m", time.Minute, &sub)
	if sub.RawOutput != "memories" || sub.Error != "" || sub.SummaryError != "boom" || sub.InputTokens != 10 {
		t.Errorf("failure: %+v", sub)
	}
	// Near the end of the lease the memories matter more.
	sub = base
	addSummary(context.Background(), ok, work, "m", time.Second, &sub)
	if calls != 1 || sub.SummaryError == "" {
		t.Errorf("late: calls=%d %+v", calls, sub)
	}
	// Older servers and frozen summaries send no prompt.
	sub = base
	addSummary(context.Background(), ok, &extract.ClaimResult{}, "m", time.Minute, &sub)
	if calls != 1 || sub != base {
		t.Errorf("no prompt: calls=%d %+v", calls, sub)
	}
}
