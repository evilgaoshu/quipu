package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/harness"
)

func TestAntigravityInstall(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".gemini", "config")
	os.MkdirAll(dir, 0o755)
	hooksPath, mcpPath := filepath.Join(dir, "hooks.json"), filepath.Join(dir, "mcp_config.json")
	os.WriteFile(hooksPath, []byte(`{"lint": {"PostToolUse": [{"matcher": "write_to_file", "hooks": [{"command": "./fmt.sh"}]}]}}`), 0o644)
	os.WriteFile(mcpPath, []byte(`{"mcpServers": {"other": {"serverUrl": "https://x/mcp"}}}`), 0o644)

	o := opts(t, harness.Antigravity, home)
	apply(t, o, false)
	var hooks map[string]map[string][]map[string]any
	if err := json.Unmarshal([]byte(read(t, hooksPath)), &hooks); err != nil {
		t.Fatal(err)
	}
	q := hooks["quipu"]
	if len(q) != 2 || q["SessionStart"][0]["command"] != "/opt/quipu/bin/quipu hook antigravity SessionStart" ||
		q["Stop"][0]["command"] != "/opt/quipu/bin/quipu hook antigravity Stop" || q["SessionStart"][0]["timeout"] != 5.0 {
		t.Fatalf("hooks: %v", hooks)
	}
	if _, ok := hooks["lint"]; !ok {
		t.Fatal("user hook lost")
	}
	var mcp struct {
		MCPServers map[string]struct {
			ServerURL string            `json:"serverUrl"`
			Headers   map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	json.Unmarshal([]byte(read(t, mcpPath)), &mcp)
	if mcp.MCPServers["quipu"].ServerURL != "http://127.0.0.1:7737/mcp" || mcp.MCPServers["quipu"].Headers["Authorization"] != "Bearer ${QUIPU_API_KEY}" ||
		mcp.MCPServers["other"].ServerURL == "" {
		t.Fatalf("mcp: %+v", mcp)
	}
	if st, _ := os.Stat(mcpPath); st.Mode().Perm() != 0o600 {
		t.Fatalf("mcp_config.json mode %v", st.Mode().Perm())
	}
	if p, _ := Install(o); len(p.Changes) != 0 {
		t.Fatalf("not idempotent:\n%s", p.Diff())
	}
	// A literal key is written when known and kept by later installs.
	o.APIKey = "qp_literal"
	apply(t, o, false)
	o.APIKey = ""
	if p, _ := Install(o); len(p.Changes) != 0 {
		t.Fatalf("key not kept:\n%s", p.Diff())
	}
	if !strings.Contains(read(t, mcpPath), "Bearer qp_literal") {
		t.Fatal("literal key missing")
	}
	apply(t, o, true)
	if s := read(t, hooksPath); strings.Contains(s, "quipu") || !strings.Contains(s, "./fmt.sh") {
		t.Fatalf("hooks after uninstall:\n%s", s)
	}
	if s := read(t, mcpPath); strings.Contains(s, "quipu") || !strings.Contains(s, "other") {
		t.Fatalf("mcp after uninstall:\n%s", s)
	}
	// A foreign hook named "quipu" is not clobbered.
	os.WriteFile(hooksPath, []byte(`{"quipu": {"Stop": [{"command": "echo mine"}]}}`), 0o644)
	if _, err := Install(o); err == nil || !strings.Contains(err.Error(), "did not write") {
		t.Fatalf("err = %v", err)
	}
}

func TestAntigravityProjectScope(t *testing.T) {
	home := t.TempDir()
	o := opts(t, harness.Antigravity, home)
	o.Scope, o.ProjectDir = ScopeProject, filepath.Join(home, "proj")
	o.APIKey = "qp_never_write_to_project"
	p, err := Install(o)
	if err != nil {
		t.Fatal(err)
	}
	d := p.Diff()
	if !strings.Contains(d, filepath.Join("proj", ".agents", "hooks.json")) || !strings.Contains(d, filepath.Join("proj", ".agents", "mcp_config.json")) {
		t.Fatalf("diff:\n%s", d)
	}
	if strings.Contains(d, "qp_never_write_to_project") {
		t.Fatalf("project-scoped antigravity config leaked literal API key:\n%s", d)
	}
}

func TestCursorInstall(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "src", "app")
	os.MkdirAll(filepath.Join(home, ".cursor"), 0o755)
	mcpPath := filepath.Join(home, ".cursor", "mcp.json")
	os.WriteFile(mcpPath, []byte(`{"mcpServers": {"gh": {"command": "gh-mcp"}}}`), 0o644)
	o := opts(t, harness.Cursor, home)
	o.ProjectDir = proj
	p := apply(t, o, false)
	if len(p.Changes) != 2 {
		t.Fatalf("changes: %s", p.Diff())
	}
	m := read(t, mcpPath)
	if !strings.Contains(m, `"url": "http://127.0.0.1:7737/mcp"`) || !strings.Contains(m, `"Bearer ${env:QUIPU_API_KEY}"`) || !strings.Contains(m, `"gh"`) {
		t.Fatalf("mcp.json:\n%s", m)
	}
	rule := filepath.Join(proj, ".cursor", "rules", "quipu.mdc")
	r := read(t, rule)
	if !strings.HasPrefix(r, "---\n") || !strings.Contains(r, "alwaysApply: true") || !strings.Contains(r, "memory_search") || !strings.Contains(r, "memory_add") {
		t.Fatalf("rule:\n%s", r)
	}
	if p, _ := Install(o); len(p.Changes) != 0 {
		t.Fatalf("not idempotent:\n%s", p.Diff())
	}
	// A second project with the same user-scope install keeps both rules.
	proj2 := filepath.Join(home, "src", "lib")
	o2 := o
	o2.ProjectDir = proj2
	apply(t, o2, false)
	o3 := o
	o3.ProjectDir = home // uninstall from anywhere removes both
	apply(t, o3, true)
	for _, f := range []string{rule, filepath.Join(proj2, ".cursor", "rules", "quipu.mdc")} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatalf("%s not removed", f)
		}
	}
	if s := read(t, mcpPath); strings.Contains(s, "quipu") || !strings.Contains(s, "gh-mcp") {
		t.Fatalf("after uninstall:\n%s", s)
	}
	// A user's own quipu.mdc is not overwritten.
	os.MkdirAll(filepath.Dir(rule), 0o755)
	os.WriteFile(rule, []byte("my rule"), 0o644)
	if _, err := Install(o); err == nil {
		t.Fatal("foreign rule overwritten")
	}
}

func TestCursorHomeDirSkipsRule(t *testing.T) {
	home := t.TempDir()
	o := opts(t, harness.Cursor, home)
	o.ProjectDir = home
	p, err := Install(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Changes) != 1 || !strings.Contains(strings.Join(p.Notes, "\n"), "No project rule") {
		t.Fatalf("%s %v", p.Diff(), p.Notes)
	}
}

func TestMCPSnippet(t *testing.T) {
	s := MCPSnippet("http://127.0.0.1:7737/", "QUIPU_API_KEY", "")
	if !strings.Contains(s, `"url": "http://127.0.0.1:7737/mcp"`) || !strings.Contains(s, `"Authorization": "Bearer ${QUIPU_API_KEY}"`) || !strings.Contains(s, `"type": "http"`) {
		t.Fatal(s)
	}
	// The JSON part parses.
	start, end := strings.Index(s, "\n{")+1, strings.Index(s, "\n}\n")+2
	var v map[string]any
	if err := json.Unmarshal([]byte(s[start:end]), &v); err != nil {
		t.Fatalf("%v\n%s", err, s)
	}
	if !strings.Contains(MCPSnippet("https://q.example.com", "K", "qp_x"), "Bearer qp_x") {
		t.Fatal("literal key")
	}
}
