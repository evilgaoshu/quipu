package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/evilgaoshu/quipu/internal/harness"
)

func opts(t *testing.T, h harness.Name, home string) Options {
	return Options{Harness: h, UserHome: home, QuipuHome: filepath.Join(home, ".quipu"), QuipuBin: "/opt/quipu/bin/quipu",
		ServerURL: "http://127.0.0.1:7737", TrustHooks: true, Now: func() time.Time { return time.Unix(0, 0) }}
}

func apply(t *testing.T, o Options, uninstall bool) *Plan {
	t.Helper()
	var p *Plan
	var err error
	if uninstall {
		p, err = Uninstall(o)
	} else {
		p, err = Install(o)
	}
	if err != nil {
		t.Fatal(err)
	}
	mp, _ := ManifestPath(o)
	if _, err := p.Apply(time.Unix(int64(len(p.Changes)), 0), mp, nil); err != nil {
		t.Fatal(err)
	}
	return p
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestClaudeInstallMergeIdempotentUninstall(t *testing.T) {
	home := t.TempDir()
	settings := filepath.Join(home, ".claude", "settings.json")
	os.MkdirAll(filepath.Dir(settings), 0o755)
	orig := `{
  "model": "opus",
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "notify-send done"
          }
        ]
      }
    ]
  },
  "permissions": {
    "allow": [
      "Bash(ls:*)"
    ]
  }
}
`
	os.WriteFile(settings, []byte(orig), 0o644)
	claudeJSON := filepath.Join(home, ".claude.json")
	os.WriteFile(claudeJSON, []byte(`{"numStartups": 3, "mcpServers": {"other": {"type": "stdio", "command": "x"}}}`), 0o600)

	o := opts(t, harness.ClaudeCode, home)
	p := apply(t, o, false)
	if len(p.Changes) != 2 {
		t.Fatalf("changes: %d", len(p.Changes))
	}
	s := read(t, settings)
	for _, want := range []string{`"model": "opus"`, "notify-send done", `"type": "http"`, "/v1/hooks/claude-code",
		`"Bearer $QUIPU_API_KEY"`, "/opt/quipu/bin/quipu hook claude-code Stop", "/opt/quipu/bin/quipu hook claude-code SessionEnd",
		"/opt/quipu/bin/quipu hook claude-code SessionStart",
		"mcp__quipu__memory_search", "Bash(ls:*)"} {
		if !strings.Contains(s, want) {
			t.Errorf("settings lack %q:\n%s", want, s)
		}
	}
	if strings.Index(s, `"model"`) > strings.Index(s, `"hooks"`) {
		t.Error("key order changed")
	}
	if strings.Contains(s, "mcp__quipu__memory_add") {
		t.Error("write tools approved without --approve-writes")
	}
	c := read(t, claudeJSON)
	if !strings.Contains(c, `"numStartups": 3`) || !strings.Contains(c, `"other"`) || !strings.Contains(c, `"Bearer ${QUIPU_API_KEY}"`) {
		t.Fatalf("claude.json:\n%s", c)
	}
	// Backups exist.
	if bk, _ := filepath.Glob(settings + ".quipu-backup-*"); len(bk) != 1 {
		t.Fatalf("backups: %v", bk)
	}
	// Idempotent.
	if p2, _ := Install(o); len(p2.Changes) != 0 {
		t.Fatalf("second install changes: %s", p2.Diff())
	}
	// Command mode switches the handlers in place (no duplicates).
	o2 := o
	o2.HookMode = HookModeCommand
	apply(t, o2, false)
	s = read(t, settings)
	if strings.Contains(s, `"type": "http"`) || strings.Count(s, "hook claude-code SessionStart") != 1 {
		t.Fatalf("command mode:\n%s", s)
	}
	// Uninstall restores the user's own content.
	apply(t, o, true)
	s = read(t, settings)
	if strings.Contains(s, "quipu") || !strings.Contains(s, "notify-send done") || !strings.Contains(s, "Bash(ls:*)") {
		t.Fatalf("after uninstall:\n%s", s)
	}
	c = read(t, claudeJSON)
	if strings.Contains(c, "quipu") || !strings.Contains(c, `"other"`) {
		t.Fatalf("claude.json after uninstall:\n%s", c)
	}
}

func TestClaudeRemoteServerUsesCommandHooks(t *testing.T) {
	home := t.TempDir()
	o := opts(t, harness.ClaudeCode, home)
	o.ServerURL = "https://quipu.example.com"
	o.Scope = ScopeProject
	o.ProjectDir = filepath.Join(home, "proj")
	p, err := Install(o)
	if err != nil {
		t.Fatal(err)
	}
	d := p.Diff()
	if strings.Contains(d, "/v1/hooks/claude-code") || !strings.Contains(d, filepath.Join("proj", ".mcp.json")) ||
		!strings.Contains(d, "https://quipu.example.com/mcp") {
		t.Fatalf("diff:\n%s", d)
	}
}

func TestCodexInstall(t *testing.T) {
	home := t.TempDir()
	o := opts(t, harness.Codex, home)
	o.CodexHome = filepath.Join(home, ".codex")
	os.MkdirAll(o.CodexHome, 0o700)
	cfg := filepath.Join(o.CodexHome, "config.toml")
	os.WriteFile(cfg, []byte("model = \"gpt-6\"\n\n[mcp_servers.other]\nurl = \"http://x\"\n"), 0o600)
	apply(t, o, false)
	hooks := read(t, filepath.Join(o.CodexHome, "hooks.json"))
	if !strings.Contains(hooks, "/opt/quipu/bin/quipu hook codex UserPromptSubmit") || !strings.Contains(hooks, `"timeout": 3`) {
		t.Fatalf("hooks.json:\n%s", hooks)
	}
	text := read(t, cfg)
	var parsed map[string]any
	if _, err := toml.Decode(text, &parsed); err != nil {
		t.Fatalf("config.toml invalid: %v\n%s", err, text)
	}
	mcp := parsed["mcp_servers"].(map[string]any)["quipu"].(map[string]any)
	if mcp["url"] != "http://127.0.0.1:7737/mcp" || mcp["bearer_token_env_var"] != "QUIPU_API_KEY" {
		t.Fatalf("mcp: %v", mcp)
	}
	if _, ok := mcp["default_tools_approval_mode"]; ok {
		t.Fatal("writes approved by default")
	}
	states := parsed["hooks"].(map[string]any)["state"].(map[string]any)
	if len(states) != 5 {
		t.Fatalf("trust states: %v", states)
	}
	abs, _ := filepath.Abs(filepath.Join(o.CodexHome, "hooks.json"))
	key := abs + ":session_start:0:0"
	st := states[key].(map[string]any)
	if st["trusted_hash"] != CodexHookHash("SessionStart", "/opt/quipu/bin/quipu hook codex SessionStart", 5) {
		t.Fatalf("hash: %v", st)
	}
	if !strings.HasPrefix(text, "model = \"gpt-6\"") {
		t.Fatalf("user content moved:\n%s", text)
	}
	if p, _ := Install(o); len(p.Changes) != 0 {
		t.Fatalf("not idempotent:\n%s", p.Diff())
	}
	apply(t, o, true)
	text = read(t, cfg)
	if strings.Contains(text, "quipu") || !strings.Contains(text, "[mcp_servers.other]") {
		t.Fatalf("after uninstall:\n%s", text)
	}
	if _, err := os.Stat(filepath.Join(o.CodexHome, "hooks.json")); !os.IsNotExist(err) {
		t.Fatal("empty hooks.json should be removed")
	}

	// A user-defined [mcp_servers.quipu] is not clobbered.
	os.WriteFile(cfg, []byte("[mcp_servers.quipu]\nurl = \"http://elsewhere\"\n"), 0o600)
	if _, err := Install(o); err == nil || !strings.Contains(err.Error(), "already defines") {
		t.Fatalf("err = %v", err)
	}
}

// The hash format must match Codex (codex-rs/hooks/src/engine/discovery.rs):
// sha256 over sorted compact JSON of the normalised declaration.
func TestCodexHookHashShape(t *testing.T) {
	h := CodexHookHash("Stop", "quipu hook codex Stop", 10)
	if !strings.HasPrefix(h, "sha256:") || len(h) != len("sha256:")+64 {
		t.Fatal(h)
	}
	b, _ := marshalNoEscape(map[string]any{"event_name": "stop", "hooks": []any{map[string]any{
		"async": false, "command": "quipu hook codex Stop", "timeout": 10, "type": "command"}}})
	if string(b) != `{"event_name":"stop","hooks":[{"async":false,"command":"quipu hook codex Stop","timeout":10,"type":"command"}]}` {
		t.Fatalf("identity json: %s", b)
	}
}

func TestGeminiInstall(t *testing.T) {
	home := t.TempDir()
	o := opts(t, harness.GeminiCLI, home)
	o.ApproveWrites = true
	apply(t, o, false)
	s := read(t, filepath.Join(home, ".gemini", "settings.json"))
	for _, want := range []string{`"httpUrl": "http://127.0.0.1:7737/mcp"`, `"Bearer $QUIPU_API_KEY"`, "hook gemini-cli BeforeAgent",
		"hook gemini-cli AfterAgent", `"timeout": 5000`, `"trust": true`} {
		if !strings.Contains(s, want) {
			t.Errorf("lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "PreCompress") {
		t.Error("PreCompress would double-report AfterAgent")
	}
	apply(t, o, true)
	if _, err := os.Stat(filepath.Join(home, ".gemini", "settings.json")); !os.IsNotExist(err) {
		t.Fatal("settings created by install should be removed when empty")
	}
}

func TestDryRunDiffAndManagedBlock(t *testing.T) {
	d := Diff("f", []byte("a\nb\nc\n"), []byte("a\nB\nc\nd\n"))
	if !strings.Contains(d, "-b\n+B\n") || !strings.Contains(d, "+d\n") {
		t.Fatalf("%s", d)
	}
	s := replaceBlock("x = 1\n", "[t]\ny = 2\n")
	if !strings.Contains(s, blockBegin) || stripBlock(s) != "x = 1\n" {
		t.Fatalf("%q", s)
	}
	if replaceBlock(s, "[t]\ny = 3\n") != strings.Replace(s, "y = 2", "y = 3", 1) {
		t.Fatal("block not replaced in place")
	}
	if shellQuote("/a b/quipu") != "'/a b/quipu'" || shellQuote("/usr/bin/quipu") != "/usr/bin/quipu" {
		t.Fatal("shellQuote")
	}
}

// Report hooks (Stop, PreCompact, SessionEnd) must always run `quipu hook` as
// command hooks so client/auto extraction can spawn `quipu extract-worker`.
func TestClientExtractionReportHooksUseCommand(t *testing.T) {
	for _, mode := range []string{HookModeAuto, HookModeHTTP, HookModeCommand} {
		home := t.TempDir()
		o := opts(t, harness.ClaudeCode, home)
		o.HookMode = mode
		apply(t, o, false)
		raw := read(t, filepath.Join(home, ".claude", "settings.json"))
		doc, err := ParseJSON([]byte(raw))
		if err != nil {
			t.Fatalf("mode %s: parse settings: %v", mode, err)
		}
		hooks, ok := doc.Obj("hooks")
		if !ok {
			t.Fatalf("mode %s: missing hooks", mode)
		}
		for _, ev := range []string{"Stop", "PreCompact", "SessionEnd"} {
			groups := arr(mustGet(hooks, ev))
			if len(groups) == 0 {
				t.Fatalf("mode %s: missing %s hook", mode, ev)
			}
			gobj := groups[0].(*Object)
			hs := arr(mustGet(gobj, "hooks"))
			if len(hs) == 0 {
				t.Fatalf("mode %s: empty handlers for %s", mode, ev)
			}
			h := hs[0].(*Object)
			if typ := str(mustGet(h, "type")); typ != "command" {
				t.Errorf("claude-code mode=%s %s hook type = %q, want command", mode, ev, typ)
			}
			if cmd := str(mustGet(h, "command")); !strings.Contains(cmd, "hook claude-code "+ev) {
				t.Errorf("claude-code mode=%s %s command = %q", mode, ev, cmd)
			}
		}
	}

	home := t.TempDir()
	o := opts(t, harness.Codex, home)
	o.CodexHome = filepath.Join(home, ".codex")
	apply(t, o, false)
	raw := read(t, filepath.Join(o.CodexHome, "hooks.json"))
	doc, err := ParseJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	hooks, _ := doc.Obj("hooks")
	for _, ev := range []string{"Stop", "PreCompact", "SessionEnd"} {
		groups := arr(mustGet(hooks, ev))
		if len(groups) == 0 {
			t.Fatalf("codex: missing %s hook", ev)
		}
		h := arr(mustGet(groups[0].(*Object), "hooks"))[0].(*Object)
		if typ := str(mustGet(h, "type")); typ != "command" {
			t.Errorf("codex %s hook type = %q, want command", ev, typ)
		}
		if cmd := str(mustGet(h, "command")); !strings.Contains(cmd, "hook codex "+ev) {
			t.Errorf("codex %s command = %q", ev, cmd)
		}
	}
}
