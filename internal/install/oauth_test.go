package install

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/harness"
)

func TestMCPAuthOAuthOmitsKey(t *testing.T) {
	home := t.TempDir()
	for _, h := range []harness.Name{harness.ClaudeCode, harness.Codex, harness.GeminiCLI, harness.Cursor} {
		o := opts(t, h, home)
		o.MCPAuth = MCPAuthOAuth
		o.HookMode = HookModeCommand
		p := apply(t, o, false)
		var mcpFile string
		switch h {
		case harness.ClaudeCode:
			mcpFile = filepath.Join(home, ".claude.json")
		case harness.Codex:
			mcpFile = filepath.Join(home, ".codex", "config.toml")
		case harness.GeminiCLI:
			mcpFile = filepath.Join(home, ".gemini", "settings.json")
		case harness.Cursor:
			mcpFile = filepath.Join(home, ".cursor", "mcp.json")
		}
		got := read(t, mcpFile)
		if !strings.Contains(got, "http://127.0.0.1:7737/mcp") || strings.Contains(got, "Authorization") || strings.Contains(got, "bearer_token_env_var") {
			t.Errorf("%s: MCP entry with --mcp-auth oauth:\n%s", h, got)
		}
		if !strings.Contains(strings.Join(p.Notes, "\n"), "OAuth") {
			t.Errorf("%s: no OAuth note: %v", h, p.Notes)
		}
	}
	o := opts(t, harness.Antigravity, home)
	o.MCPAuth = MCPAuthOAuth
	if _, err := Install(o); err == nil {
		t.Error("antigravity accepted --mcp-auth oauth")
	}
	o = opts(t, harness.ClaudeCode, home)
	o.MCPAuth = "magic"
	if _, err := Install(o); err == nil {
		t.Error("unknown --mcp-auth accepted")
	}
}
