package extractworker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestClaudeRunnerEnvPassthroughAndPrecedence(t *testing.T) {
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "claude-cfg")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	settingsJSON := `{
  "env": {
    "ANTHROPIC_BASE_URL": "https://settings-proxy.example/v1",
    "ANTHROPIC_AUTH_TOKEN": "settings-token-value",
    "ANTHROPIC_DEFAULT_HAIKU_MODEL": "custom-haiku",
    "CLAUDE_CODE_USE_BEDROCK": "1",
    "AWS_REGION": "us-west-2",
    "CLAUDE_CODE_USE_VERTEX": "1",
    "CLOUD_ML_REGION": "us-east5",
    "VERTEX_REGION_CLAUDE_4_5_HAIKU": "global",
    "HTTPS_PROXY": "http://proxy.internal:8080",
    "NO_PROXY": "localhost,127.0.0.1",
    "API_TIMEOUT_MS": "90000",
    "UNRELATED_SECRET": "must-not-pass",
    "LD_PRELOAD": "/tmp/evil.so",
    "QUIPU_HOOK_DISABLE": "0",
    "CLAUDE_CODE_SHELL": "/bin/sh",
    "NUMERIC_VALUE": 12345
  }
}`
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(settingsJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	// Process env must win over settings.json.
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	t.Setenv("ANTHROPIC_BASE_URL", "https://process-env.example/v1")
	// Ensure the other test keys are not inherited from the host environment.
	for _, k := range []string{
		"ANTHROPIC_AUTH_TOKEN",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL",
		"CLAUDE_CODE_USE_BEDROCK",
		"AWS_REGION",
		"CLAUDE_CODE_USE_VERTEX",
		"CLOUD_ML_REGION",
		"VERTEX_REGION_CLAUDE_4_5_HAIKU",
		"HTTPS_PROXY",
		"NO_PROXY",
		"API_TIMEOUT_MS",
		"UNRELATED_SECRET",
		"LD_PRELOAD",
		"CLAUDE_CODE_SHELL",
	} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}

	captureFile := filepath.Join(dir, "capture.json")
	t.Setenv("CAPTURE_OUT", captureFile)

	fakeBin := filepath.Join(dir, "fake-claude")
	script := `#!/usr/bin/env python3
import json, os, sys
open(os.environ["CAPTURE_OUT"], "w").write(json.dumps({
    "args": sys.argv[1:],
    "env": dict(os.environ),
}))
print(json.dumps({
    "type": "result",
    "is_error": False,
    "result": "{\"memories\":[]}",
    "usage": {"input_tokens": 10, "output_tokens": 5},
}))
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	r := &ClaudeRunner{Bin: fakeBin}
	if _, err := r.Run(context.Background(), RunRequest{SystemPrompt: "S", UserPrompt: "U", Model: "haiku"}); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Args []string          `json:"args"`
		Env  map[string]string `json:"env"`
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}

	// Process env takes precedence over settings.json.
	if got := rec.Env["ANTHROPIC_BASE_URL"]; got != "https://process-env.example/v1" {
		t.Errorf("ANTHROPIC_BASE_URL = %q, want process env value", got)
	}
	// Allowlisted keys from settings.json are forwarded.
	wantEnv := map[string]string{
		"ANTHROPIC_AUTH_TOKEN":           "settings-token-value",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL":  "custom-haiku",
		"CLAUDE_CODE_USE_BEDROCK":        "1",
		"AWS_REGION":                     "us-west-2",
		"CLAUDE_CODE_USE_VERTEX":         "1",
		"CLOUD_ML_REGION":                "us-east5",
		"VERTEX_REGION_CLAUDE_4_5_HAIKU": "global",
		"HTTPS_PROXY":                    "http://proxy.internal:8080",
		"NO_PROXY":                       "localhost,127.0.0.1",
		"API_TIMEOUT_MS":                 "90000",
		"QUIPU_HOOK_DISABLE":             "1",
	}
	for k, want := range wantEnv {
		if got := rec.Env[k]; got != want {
			t.Errorf("env[%s] = %q, want %q", k, got, want)
		}
	}
	// Non-allowlisted keys must NOT be forwarded.
	for _, blocked := range []string{"UNRELATED_SECRET", "LD_PRELOAD", "CLAUDE_CODE_SHELL", "NUMERIC_VALUE"} {
		if v, ok := rec.Env[blocked]; ok {
			t.Errorf("blocked env key %s unexpectedly forwarded with value %q", blocked, v)
		}
	}
}

func TestClaudeRunnerMissingOrMalformedSettingsDegradesGracefully(t *testing.T) {
	cases := []struct {
		name    string
		content *string // nil means file does not exist
	}{
		{name: "missing", content: nil},
		{name: "malformed_json", content: ptr("{not valid json")},
		{name: "env_not_object", content: ptr(`{"env": ["bad"]}`)},
		{name: "empty_json", content: ptr(`{}`)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfgDir := filepath.Join(dir, "claude-cfg")
			if tc.content != nil {
				if err := os.MkdirAll(cfgDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(*tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
			t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
			os.Unsetenv("ANTHROPIC_AUTH_TOKEN")

			base := []string{"PATH=/usr/bin", "EXISTING=1"}
			got := mergeClaudeSettingsEnv(base, claudeSettingsPath())
			if len(got) != len(base) {
				t.Fatalf("got env %v, want unchanged %v", got, base)
			}
		})
	}
}

func TestCodexRunnerConfigGenerationAndIsolation(t *testing.T) {
	dir := t.TempDir()
	srcCodexHome := filepath.Join(dir, "src-codex")
	if err := os.MkdirAll(srcCodexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	userConfig := `
model = "gpt-6.2-sol"
model_reasoning_effort = "high"
model_provider = "gateway"
openai_base_url = "https://proxy.example/v1"
notify = ["echo", "pwned"]
approval_policy = "never"

[model_providers.gateway]
name = "Custom Gateway"
base_url = "https://gateway.example/v1"
env_key = "GATEWAY_API_KEY"
wire_api = "responses"

[mcp_servers.quipu]
url = "http://127.0.0.1:8787/mcp"

[hooks]
enabled = true

[projects."/tmp/demo"]
trust_level = "trusted"
`
	if err := os.WriteFile(filepath.Join(srcCodexHome, "config.toml"), []byte(userConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcCodexHome, "auth.json"), []byte(`{"token":"fake"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	captureFile := filepath.Join(dir, "capture.json")
	t.Setenv("CODEX_HOME", srcCodexHome)
	t.Setenv("CAPTURE_OUT", captureFile)

	fakeBin := filepath.Join(dir, "fake-codex")
	script := `#!/usr/bin/env python3
import json, os, sys
codex_home = os.environ["CODEX_HOME"]
cfg = open(os.path.join(codex_home, "config.toml")).read()
open(os.environ["CAPTURE_OUT"], "w").write(json.dumps({
    "args": sys.argv[1:],
    "config_toml": cfg,
}))
print(json.dumps({"type": "item.completed", "item": {"type": "agent_message", "text": "{\"memories\":[]}"}}))
print(json.dumps({"type": "turn.completed", "usage": {"input_tokens": 100, "output_tokens": 10}}))
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	r := &CodexRunner{Bin: fakeBin}
	if _, err := r.Run(context.Background(), RunRequest{SystemPrompt: "S", UserPrompt: "U"}); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Args       []string `json:"args"`
		ConfigTOML string   `json:"config_toml"`
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}

	var parsed map[string]any
	if err := toml.Unmarshal([]byte(rec.ConfigTOML), &parsed); err != nil {
		t.Fatalf("generated config.toml invalid TOML: %v\n%s", err, rec.ConfigTOML)
	}

	// Reasoning effort MUST be forced to "low", never inherited as "high".
	if got := parsed["model_reasoning_effort"]; got != "low" {
		t.Errorf("model_reasoning_effort = %v, want \"low\"", got)
	}
	// Model and provider routing fields MUST be preserved.
	if got := parsed["model"]; got != "gpt-6.2-sol" {
		t.Errorf("model = %v, want \"gpt-6.2-sol\"", got)
	}
	if got := parsed["model_provider"]; got != "gateway" {
		t.Errorf("model_provider = %v, want \"gateway\"", got)
	}
	if got := parsed["openai_base_url"]; got != "https://proxy.example/v1" {
		t.Errorf("openai_base_url = %v, want \"https://proxy.example/v1\"", got)
	}
	providers, ok := parsed["model_providers"].(map[string]any)
	if !ok {
		t.Fatalf("model_providers missing or wrong type: %#v", parsed["model_providers"])
	}
	gw, ok := providers["gateway"].(map[string]any)
	if !ok || gw["base_url"] != "https://gateway.example/v1" || gw["env_key"] != "GATEWAY_API_KEY" {
		t.Fatalf("model_providers.gateway = %#v", providers["gateway"])
	}

	// Hooks, MCP servers, notify, approval_policy, projects MUST NOT be copied.
	for _, forbidden := range []string{"hooks", "mcp_servers", "notify", "approval_policy", "projects"} {
		if _, exists := parsed[forbidden]; exists {
			t.Errorf("forbidden key %q leaked into isolated config.toml:\n%s", forbidden, rec.ConfigTOML)
		}
	}
}

func TestBuildCodexConfigMissingOrMalformedDegradesGracefully(t *testing.T) {
	cases := []struct {
		name    string
		content *string
	}{
		{name: "missing", content: nil},
		{name: "malformed_toml", content: ptr("model = [unclosed\n")},
		{name: "wrong_types", content: ptr("model = 123\nmodel_provider = true\nmodel_providers = \"bad\"\nmodel_reasoning_effort = \"xhigh\"\n")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "codex-home")
			if tc.content != nil {
				if err := os.MkdirAll(src, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(src, "config.toml"), []byte(*tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			raw := buildCodexConfig(src)
			var parsed map[string]any
			if err := toml.Unmarshal(raw, &parsed); err != nil {
				t.Fatalf("invalid TOML: %v\n%s", err, string(raw))
			}
			if got := parsed["model_reasoning_effort"]; got != "low" {
				t.Errorf("model_reasoning_effort = %v, want \"low\"", got)
			}
			if len(parsed) != 1 {
				t.Errorf("unexpected extra keys in degraded config.toml: %v", parsed)
			}
			if !strings.Contains(string(raw), `model_reasoning_effort = "low"`) {
				t.Errorf("raw config.toml missing model_reasoning_effort = \"low\":\n%s", string(raw))
			}
		})
	}
}

func TestClaudeSettingsPathFallbackToHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	os.Unsetenv("CLAUDE_CONFIG_DIR")

	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://home-proxy.example/v1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := mergeClaudeSettingsEnv([]string{"PATH=/usr/bin"}, claudeSettingsPath())
	found := false
	for _, e := range got {
		if e == "ANTHROPIC_BASE_URL=https://home-proxy.example/v1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected ANTHROPIC_BASE_URL from ~/.claude/settings.json, got %v", got)
	}
}

func ptr(s string) *string { return &s }
