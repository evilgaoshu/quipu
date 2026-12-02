package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/provider/providertest"
	"github.com/evilgaoshu/quipu/internal/store"
)

func fakeLookPath(avail ...string) func(string) (string, error) {
	set := map[string]bool{}
	for _, name := range avail {
		set[name] = true
	}
	return func(name string) (string, error) {
		if set[name] {
			return "/usr/local/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
}

func TestInitZeroKeyInteractive(t *testing.T) {
	t.Run("provider none with claude defaults to yes and writes extractor auto", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "qh")
		cfgPath := filepath.Join(home, config.FileName)
		if code, out, errOut := run(t, "--home", home, "init", "--non-interactive", "--provider", "none"); code != 0 {
			t.Fatalf("seed init: %d %s %s", code, out, errOut)
		}
		a := openTestApp(t, home)
		pr := &scripted{answers: []string{""}} // press Enter -> default "y"
		line, active, err := initExtractor(a.Config, cfgPath, a, initFlags{provider: "none"}, pr, func(string) string { return "" }, fakeLookPath("claude"))
		if err != nil {
			t.Fatal(err)
		}
		if !active || !strings.Contains(line, "auto") || !strings.Contains(line, "Claude Code") {
			t.Fatalf("got line=%q active=%v", line, active)
		}
		if len(pr.asked) != 1 || !strings.Contains(pr.asked[0], "Claude Code") || !strings.Contains(pr.asked[0], "subscription quota") {
			t.Fatalf("asked = %q", pr.asked)
		}
		reloaded, err := config.Load(config.Options{Home: home, File: cfgPath})
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.Capture.Extractor != config.ExtractorAuto {
			t.Fatalf("reloaded capture.extractor = %q, want auto", reloaded.Capture.Extractor)
		}
	})

	t.Run("declining keeps server default", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "qh")
		cfgPath := filepath.Join(home, config.FileName)
		if code, _, _ := run(t, "--home", home, "init", "--non-interactive", "--provider", "none"); code != 0 {
			t.Fatal("seed init failed")
		}
		a := openTestApp(t, home)
		pr := &scripted{answers: []string{"n"}}
		line, active, err := initExtractor(a.Config, cfgPath, a, initFlags{provider: "none"}, pr, func(string) string { return "" }, fakeLookPath("claude", "codex"))
		if err != nil {
			t.Fatal(err)
		}
		if active || line != "" {
			t.Fatalf("declined: line=%q active=%v", line, active)
		}
		reloaded, err := config.Load(config.Options{Home: home, File: cfgPath})
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.Capture.Extractor != config.ExtractorServer {
			t.Fatalf("reloaded capture.extractor = %q, want server", reloaded.Capture.Extractor)
		}
	})

	t.Run("codex only asks with Codex label", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "qh")
		cfgPath := filepath.Join(home, config.FileName)
		if code, _, _ := run(t, "--home", home, "init", "--non-interactive", "--provider", "none"); code != 0 {
			t.Fatal("seed init failed")
		}
		a := openTestApp(t, home)
		pr := &scripted{answers: []string{"yes"}}
		line, active, err := initExtractor(a.Config, cfgPath, a, initFlags{provider: "none"}, pr, func(string) string { return "" }, fakeLookPath("codex"))
		if err != nil {
			t.Fatal(err)
		}
		if !active || !strings.Contains(line, "Codex") || len(pr.asked) != 1 || !strings.Contains(pr.asked[0], "Codex") {
			t.Fatalf("codex: line=%q active=%v asked=%q", line, active, pr.asked)
		}
	})

	t.Run("no local CLI skips question", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "qh")
		cfgPath := filepath.Join(home, config.FileName)
		if code, _, _ := run(t, "--home", home, "init", "--non-interactive", "--provider", "none"); code != 0 {
			t.Fatal("seed init failed")
		}
		a := openTestApp(t, home)
		pr := &scripted{answers: []string{"y"}}
		line, active, err := initExtractor(a.Config, cfgPath, a, initFlags{provider: "none"}, pr, func(string) string { return "" }, fakeLookPath())
		if err != nil {
			t.Fatal(err)
		}
		if active || line != "" || len(pr.asked) != 0 {
			t.Fatalf("no cli: line=%q active=%v asked=%q", line, active, pr.asked)
		}
	})
}

func TestInitZeroKeyNonInteractiveFlags(t *testing.T) {
	oldLP := initLookPath
	initLookPath = fakeLookPath("claude")
	defer func() { initLookPath = oldLP }()

	// Default non-interactive without --extractor keeps global default "server".
	home1 := filepath.Join(t.TempDir(), "qh1")
	if code, out, errOut := run(t, "--home", home1, "init", "--non-interactive", "--provider", "none"); code != 0 {
		t.Fatalf("init default: %d %s %s", code, out, errOut)
	}
	cfg1, err := config.Load(config.Options{Home: home1})
	if err != nil {
		t.Fatal(err)
	}
	if cfg1.Capture.Extractor != config.ExtractorServer {
		t.Fatalf("default non-interactive extractor = %q, want server", cfg1.Capture.Extractor)
	}

	// Explicit --extractor auto writes extractor = "auto" and reports it.
	home2 := filepath.Join(t.TempDir(), "qh2")
	code, out, errOut := run(t, "--home", home2, "init", "--non-interactive", "--provider", "none", "--extractor", "auto")
	if code != 0 {
		t.Fatalf("init --extractor auto: %d %s %s", code, out, errOut)
	}
	if !contains(out, "Extractor: auto (local Claude Code CLI; Experimental)") {
		t.Errorf("output missing Extractor line:\n%s", out)
	}
	cfg2, err := config.Load(config.Options{Home: home2})
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.Capture.Extractor != config.ExtractorAuto {
		t.Fatalf("explicit extractor = %q, want auto", cfg2.Capture.Extractor)
	}

	// Invalid --extractor fails clearly.
	home3 := filepath.Join(t.TempDir(), "qh3")
	if code, _, errOut := run(t, "--home", home3, "init", "--non-interactive", "--provider", "none", "--extractor", "bogus"); code == 0 || !strings.Contains(errOut, "want server, auto or client") {
		t.Errorf("invalid extractor: code=%d err=%q", code, errOut)
	}
}

func TestDoctorExtractorAndLastRun(t *testing.T) {
	oldLP := doctorLookPath
	defer func() { doctorLookPath = oldLP }()

	// 1) server mode without LLM + local claude present + skipped "no LLM provider configured" run -> warns on both!
	doctorLookPath = fakeLookPath("claude")
	home := filepath.Join(t.TempDir(), "qh")
	if code, out, errOut := run(t, "--home", home, "init", "--non-interactive", "--provider", "none"); code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}
	seedExtractionRun(t, home, "skipped", "", 0, "no LLM provider configured")

	code, out, errOut := run(t, "--home", home, "doctor")
	if code != 0 {
		t.Fatalf("doctor: %d %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "[warn] extractor  mode=server -> effective: disabled") {
		t.Errorf("missing extractor warning for server+no-llm+local-cli:\n%s", out)
	}
	if !strings.Contains(out, "[warn] extraction last run") || !strings.Contains(out, "skipped: no LLM provider configured") {
		t.Errorf("missing silent-skip warning:\n%s", out)
	}

	// 2) auto mode without LLM + local claude present -> ok effective: client, and ok last run.
	if err := config.SetCaptureExtractor(filepath.Join(home, config.FileName), config.ExtractorAuto); err != nil {
		t.Fatal(err)
	}
	seedExtractionRun(t, home, "ok", "client:claude-code/haiku", 2, "")
	code, out, errOut = run(t, "--home", home, "doctor")
	if code != 0 {
		t.Fatalf("doctor auto: %d %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "[ok  ] extractor  mode=auto -> effective: client (local CLI: claude; Experimental)") {
		t.Errorf("missing client extractor ok:\n%s", out)
	}
	if !strings.Contains(out, "[info] llm        not configured (using client-side extraction)") {
		t.Errorf("llm line should reflect client extraction:\n%s", out)
	}
	if !strings.Contains(out, "[ok  ] extraction last run") || !strings.Contains(out, "model=client:claude-code/haiku, proposed=2") {
		t.Errorf("missing ok last run:\n%s", out)
	}

	// 3) auto mode without LLM + NO claude/codex on PATH -> explicit warning.
	doctorLookPath = fakeLookPath()
	code, out, errOut = run(t, "--home", home, "doctor")
	if code != 0 {
		t.Fatalf("doctor missing cli: %d %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "[warn] extractor  mode=auto -> effective: client, but neither `claude` nor `codex` was found on PATH") {
		t.Errorf("missing missing-CLI warning:\n%s", out)
	}

	// 4) auto mode WITH server LLM configured -> effective: server.
	srv := providertest.New("k-doc")
	defer srv.Close()
	t.Setenv("QUIPU_INIT_API_KEY", "k-doc")
	if code, out, errOut := run(t, "--home", home, "init", "--non-interactive",
		"--provider", "openai", "--base-url", srv.URL+"/v1", "--llm-model", "fake-chat", "--skip-provider-test"); code != 0 {
		t.Fatalf("init llm: %d %s %s", code, out, errOut)
	}
	code, out, errOut = run(t, "--home", home, "doctor")
	if code != 0 {
		t.Fatalf("doctor auto+llm: %d %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "[ok  ] extractor  mode=auto -> effective: server") {
		t.Errorf("expected effective server when LLM configured:\n%s", out)
	}
}

func TestServeBannerClientExtraction(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	if code, _, _ := run(t, "--home", home, "init", "--non-interactive", "--provider", "none", "--extractor", "auto"); code != 0 {
		t.Fatal("init failed")
	}
	a := openTestApp(t, home)
	var b bytes.Buffer
	printServeBanner(context.Background(), &b, a, "127.0.0.1:7737")
	out := b.String()
	if !strings.Contains(out, "Extract client (auto; local harness CLI, Experimental)") {
		t.Errorf("banner missing client extraction line:\n%s", out)
	}
	if !strings.Contains(out, "extraction uses your local harness CLI") {
		t.Errorf("banner next steps not updated for client extraction:\n%s", out)
	}
	if a.Providers.Current(provider.KindLLM).Enabled() {
		t.Fatal("expected no server LLM")
	}
}

func seedExtractionRun(t *testing.T, home, status, model string, proposed int, errMsg string) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(home, "quipu.db"), store.Options{SkipMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var userID string
	if err := st.QueryRow(context.Background(), `SELECT id FROM users LIMIT 1`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	agentID := domain.NewID()
	sessID := domain.NewID()
	runID := domain.NewID()
	now := store.FormatTime(time.Now().UTC().Add(time.Second))
	if _, err := st.DB().Exec(`INSERT INTO agents (id, user_id, name, harness, description, created_at, updated_at) VALUES (?, ?, ?, 'claude-code', '', ?, ?)`,
		agentID, userID, "a-"+agentID, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO sessions (id, agent_id, harness, external_id, started_at, last_seen_at) VALUES (?, ?, 'claude-code', ?, ?, ?)`,
		sessID, agentID, "ext-"+sessID, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO extraction_runs (id, session_id, agent_id, status, from_seq, to_seq, chunks, llm_calls, model, proposed, results, error, created_at)
		VALUES (?, ?, ?, ?, 0, 5, 1, 0, ?, ?, '[]', ?, ?)`,
		runID, sessID, agentID, status, model, proposed, errMsg, now); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(home, 0o700)
}
