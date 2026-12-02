package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/cli"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

func TestReportUsageCLI(t *testing.T) {
	e := apitest.New(t)

	agID, key := e.Agent(e.Alice, "cc-report", domain.PermRead|domain.PermWrite|domain.PermInject, e.Project)

	// Seed a session with 0 fragments + broken parse stats, a no-LLM skipped run, and a pinned memory with long content.
	sess, err := e.App.Store.UpsertHarnessSession(e.Ctx, &store.HarnessSession{
		AgentID: agID, Harness: "claude-code", ExternalID: "cli-sess-1",
		Meta: map[string]any{
			"transcript_stats": map[string]any{
				"lines_read":      12,
				"messages_parsed": 0,
				"lines_skipped":   12,
				"skipped_types":   map[string]any{"unexpected_v4": 12},
			},
		},
	})
	e.Must(err)
	e.Must(e.App.Store.SetSessionProjects(e.Ctx, sess.ID, e.Project.ID, e.Project.ID))
	e.Must(e.App.Store.InsertExtractionRun(e.Ctx, &store.ExtractionRun{
		SessionID: sess.ID, AgentID: agID, Status: "skipped",
		Error: "no LLM provider configured", Results: json.RawMessage("[]"),
	}))
	secretSuffix := "PRIVATE_BODY_BEYOND_40_CHARS_SHOULD_BE_OMITTED"
	_, err = e.App.Memories.Create(e.Ctx, e.Alice, service.CreateMemoryInput{
		ProjectID: e.Project.ID,
		Content:   "Always use table-driven tests in Go packages. " + secretSuffix,
		Kind:      domain.KindPreference,
		Mode:      domain.ModePinned,
	})
	e.Must(err)
	e.Bearer(key).Do("POST", "/v1/hooks/claude-code?client=1", map[string]any{
		"session_id":      "cli-sess-1",
		"hook_event_name": "SessionStart",
		"cwd":             "/workspace/demo",
		"quipu":           map[string]any{"client": "quipu-hook/test"},
	}).Want(200)

	home := t.TempDir()
	// 1. Markdown output via --server + --api-key + --project <name>.
	var mdOut, mdErr bytes.Buffer
	code := cli.Execute(e.Ctx, []string{
		"--home", home,
		"report", "usage",
		"--since", "7d",
		"--project", e.Project.Name,
		"--format", "markdown",
		"--server", e.Server.URL,
		"--api-key", key,
	}, &mdOut, &mdErr)
	if code != 0 {
		t.Fatalf("report usage markdown exited %d: stderr=%s", code, mdErr.String())
	}
	md := mdOut.String()
	for _, want := range []string{
		"## 周报 ",
		"警告（未配置 LLM）",
		"no LLM provider configured",
		"采集健康告警",
		"low_parse_rate",
		"zero_fragments",
		"### 1. 采集与健康检查",
		"### 2. 提炼",
		"### 3. 记忆质量代理指标",
		"### 4. 注入",
		"### 5. 本周主观记录",
		"别扭的地方",
		"被带偏的案例",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, secretSuffix) {
		t.Fatalf("markdown leaked memory content beyond 40 runes:\n%s", md)
	}

	// 2. JSON output.
	var jsonOut, jsonErr bytes.Buffer
	code = cli.Execute(e.Ctx, []string{
		"--home", home,
		"report", "usage",
		"--since", "7d",
		"--format", "json",
		"--server", e.Server.URL,
		"--api-key", key,
	}, &jsonOut, &jsonErr)
	if code != 0 {
		t.Fatalf("report usage json exited %d: stderr=%s", code, jsonErr.String())
	}
	var parsed service.UsageReport
	if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json output: %v\n%s", err, jsonOut.String())
	}
	if parsed.Extraction.SkippedNoLLM != 1 || len(parsed.Capture.Health.Alerts) != 2 {
		t.Fatalf("unexpected parsed report: %+v", parsed)
	}
}

func TestDoctorCaptureHealthWarnings(t *testing.T) {
	home := t.TempDir()
	dbPath := filepath.Join(home, "quipu.db")
	st, err := store.Open(t.Context(), dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	u := &domain.User{ID: domain.NewID(), Username: "alice", IsAdmin: true}
	if err := st.CreateUser(t.Context(), u, "hash"); err != nil {
		t.Fatal(err)
	}
	ag := &domain.Agent{ID: domain.NewID(), UserID: u.ID, Name: "cc", Harness: "claude-code"}
	if err := st.CreateAgent(t.Context(), ag); err != nil {
		t.Fatal(err)
	}
	sess, err := st.UpsertHarnessSession(t.Context(), &store.HarnessSession{
		AgentID: ag.ID, Harness: "claude-code", ExternalID: "doc-sess-1",
		Meta: map[string]any{
			"transcript_stats": map[string]any{
				"lines_read":      15,
				"messages_parsed": 0,
				"lines_skipped":   15,
				"skipped_types":   map[string]any{"broken_type": 15},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.InsertExtractionRun(t.Context(), &store.ExtractionRun{
		SessionID: sess.ID, AgentID: ag.ID, Status: "skipped",
		Error: "no LLM provider configured", Results: json.RawMessage("[]"),
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	_ = cli.Execute(t.Context(), []string{"--home", home, "doctor"}, &out, &errBuf)
	got := out.String()
	for _, want := range []string{
		"[warn] capture",
		"low transcript parse rate",
		"broken_type=15",
		"0 captured fragments",
		"no LLM provider is configured",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("doctor output missing %q:\n%s", want, got)
		}
	}
}
