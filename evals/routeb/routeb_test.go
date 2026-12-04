package routeb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/provider"
)

func TestParseAntigravityTranscriptTopLevelAndSubagent(t *testing.T) {
	dir := t.TempDir()

	// 1. Top-level session with USER_INPUT, PLANNER_RESPONSE (text + tool_calls), GENERIC.
	p1 := filepath.Join(dir, "antigravity-cli__sess-top.jsonl")
	longTool := strings.Repeat("A", 300) + strings.Repeat("B", 500) + "FAIL: test_x panicked"
	lines1 := []string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-02T12:10:00Z","content":"<USER_REQUEST>\nFix build on de\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nlocal time\n</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-02T12:10:05Z","content":"Checking go test on de.","tool_calls":[{"name":"run_command","args":{"CommandLine":"go test ./..."}}]}`,
		mustJSON(t, map[string]any{"step_index": 2, "type": "GENERIC", "created_at": "2026-12-02T12:10:10Z", "content": longTool}),
	}
	if err := os.WriteFile(p1, []byte(strings.Join(lines1, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	msgs, err := ParseAntigravityTranscript(p1, harness.ParseOptions{ToolTruncation: harness.ToolTruncateHeadTail})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 {
		t.Fatalf("got %d msgs, want 4: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != "user" || msgs[0].Content != "Fix build on de" {
		t.Fatalf("msg[0] = %+v", msgs[0])
	}
	if msgs[1].Role != "assistant" || msgs[1].Content != "Checking go test on de." {
		t.Fatalf("msg[1] = %+v", msgs[1])
	}
	if msgs[2].Role != "tool" || !strings.Contains(msgs[2].Content, "go test ./...") {
		t.Fatalf("msg[2] = %+v", msgs[2])
	}
	if msgs[3].Role != "tool" || !strings.Contains(msgs[3].Content, "FAIL: test_x panicked") || !strings.Contains(msgs[3].Content, "omitted") {
		t.Fatalf("msg[3] head+tail truncation failed: %q", msgs[3].Content)
	}

	// 2. Subagent session with only SYSTEM_MESSAGE brief (no USER_INPUT).
	p2 := filepath.Join(dir, "antigravity__sess-sub.jsonl")
	lines2 := []string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","created_at":"2026-12-03T16:05:00Z","content":"<SYSTEM_MESSAGE>[Message] sender=coord content=Implement quipu open command</SYSTEM_MESSAGE>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-03T16:06:00Z","content":"Implemented quipu open."}`,
	}
	if err := os.WriteFile(p2, []byte(strings.Join(lines2, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	msgs2, err := ParseAntigravityTranscript(p2, harness.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs2) != 2 || msgs2[0].Role != "user" || !strings.Contains(msgs2[0].Content, "Implement quipu open") {
		t.Fatalf("subagent brief promotion failed: %+v", msgs2)
	}

	loc := time.FixedZone("UTC+8", 8*3600)
	discovered, err := DiscoverAntigravity(dir, "quipu", loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(discovered) != 2 {
		t.Fatalf("got %d sessions, want 2", len(discovered))
	}
	if discovered[0].DayLocal != "2026-12-02" || discovered[0].IsSubagent {
		t.Fatalf("discovered[0] = %+v", discovered[0])
	}
	if discovered[1].DayLocal != "2026-12-04" || !discovered[1].IsSubagent {
		// 2026-12-03T16:06:00Z == 2026-12-04 00:06 +08:00
		t.Fatalf("discovered[1] = %+v", discovered[1])
	}
}

func TestOverlapDetection(t *testing.T) {
	claudeMD := `# Quipu 开发约定

## 构建与测试：一律在远程机 de 上跑

- 不要写成 --exclude dist，那会把 internal/webui/dist/.keep 也排除掉，导致 go:embed 编译失败。
- 绝不提交秘钥。key 只从环境变量或 dev.env 读。
- CGO_ENABLED=0 必须能编译。
`
	existing := ParseRuleDoc("CLAUDE.md", claudeMD)
	if len(existing) < 3 {
		t.Fatalf("parsed too few rule lines: %d", len(existing))
	}

	// Near-duplicate of existing rule
	ov1 := CheckOverlap("rsync 同步到 de 时不要用 --exclude dist，否则会排除 internal/webui/dist/.keep 导致 go:embed 编译失败", existing)
	if ov1.Status != OverlapExactOrNearDup {
		t.Fatalf("want exact_or_near_dup, got %+v", ov1)
	}

	// Novel rule not in CLAUDE.md
	ov2 := CheckOverlap("ClaudeRunner 必须显式传递 --tools \"\" 参数以避免每轮多消耗 7500 输入 token", existing)
	if ov2.Status != OverlapNovel {
		t.Fatalf("want novel, got %+v", ov2)
	}
}

func TestDailyReplayEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}

	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	repoDir := filepath.Join(root, "repo")
	outDir := filepath.Join(root, "out")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Initialize a tiny git repo with CLAUDE.md at Day 1.
	runGit(t, repoDir, "init")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	runGit(t, repoDir, "config", "user.name", "Test")
	runGit(t, repoDir, "remote", "add", "origin", "https://github.com/evilgaoshu/quipu.git")
	if err := os.WriteFile(filepath.Join(repoDir, "CLAUDE.md"), []byte("# Rules\n\n- Never commit secrets.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", "CLAUDE.md")
	runGitEnv(t, repoDir, []string{"GIT_AUTHOR_DATE=2026-12-02T22:00:00+08:00", "GIT_COMMITTER_DATE=2026-12-02T22:00:00+08:00"}, "commit", "-m", "day 1")

	// Write 2 sessions across 2 UTC+8 days.
	s1 := filepath.Join(dataDir, "antigravity-cli__day1-sess.jsonl")
	writeLines(t, s1, []string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-02T13:00:00Z","content":"<USER_REQUEST>Fix ClaudeRunner timeout</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-02T13:05:00Z","content":"Always pass --tools \"\" to ClaudeRunner."}`,
	})
	s2 := filepath.Join(dataDir, "antigravity-cli__day2-sess.jsonl")
	writeLines(t, s2, []string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-03T13:00:00Z","content":"<USER_REQUEST>Check secret rule</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-03T13:05:00Z","content":"Never commit secrets to git."}`,
	})

	// Fake OpenAI chat server returning deterministic extraction JSON per call.
	callCount := 0
	fakeLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var payload string
		if callCount == 1 {
			payload = `{"memories":[{"op":"add","kind":"procedure","content":"Pass --tools \"\" when invoking ClaudeRunner headless extraction.","mode":"auto","target":"project","confidence":0.9,"evidence":"Always pass --tools \"\" to ClaudeRunner.","reason":"avoid token bloat"}]}`
		} else {
			payload = `{"memories":[{"op":"add","kind":"fact","content":"Never commit secrets.","mode":"auto","target":"project","confidence":0.9,"evidence":"Never commit secrets to git.","reason":"security rule"}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "fake-deepseek",
			"choices": []map[string]any{
				{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": payload}},
			},
			"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 50},
		})
	}))
	defer fakeLLM.Close()

	sum, err := Run(context.Background(), RunOptions{
		DataDir:     dataDir,
		RepoDir:     repoDir,
		OutDir:      outDir,
		Project:     "quipu",
		AllowInRepo: true,
		ConfigMutate: func(cfg *config.Config) {
			cfg.LLM = config.ProviderConfig{
				Provider:  provider.OpenAI,
				BaseURL:   fakeLLM.URL,
				APIKey:    "test-key",
				Model:     "fake-deepseek",
				MaxTokens: 4096,
			}
		},
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if sum.ActiveDays != 2 {
		t.Fatalf("ActiveDays = %d, want 2", sum.ActiveDays)
	}
	if sum.TotalPRChanges != 2 {
		t.Fatalf("TotalPRChanges = %d, want 2", sum.TotalPRChanges)
	}
	if sum.ByOverlap[string(OverlapExactOrNearDup)] != 1 || sum.ByOverlap[string(OverlapNovel)] != 1 {
		t.Fatalf("unexpected overlap breakdown: %+v", sum.ByOverlap)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeLines(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	runGitEnv(t, dir, nil, args...)
}

func runGitEnv(t *testing.T, dir string, extraEnv []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}
