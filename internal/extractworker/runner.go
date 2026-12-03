// Package extractworker implements client-side headless extraction: it claims
// a server-rendered extraction prompt via REST, runs the local harness CLI
// (`claude -p` or `codex exec`) in an isolated, hook-disabled, MCP-free
// environment, and submits the raw output back to the Quipu server for
// parsing, policy checks (secret scanning, deduplication, poisoning defense,
// review queue), and persistence.
package extractworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/hook"
)

// DefaultClaudeModel is the default cheap model passed to `claude -p`.
const DefaultClaudeModel = "haiku"

// RunRequest is one extraction prompt rendered by the server.
type RunRequest struct {
	SystemPrompt string
	UserPrompt   string
	Model        string
}

// RunResult is the raw output and telemetry from a headless harness execution.
type RunResult struct {
	RawOutput    string
	Model        string
	InputTokens  int
	OutputTokens int
	DurationMS   int64
}

// Runner executes a single headless extraction prompt.
type Runner interface {
	Harness() harness.Name
	Run(ctx context.Context, req RunRequest) (*RunResult, error)
}

// NewRunner constructs a Runner for h (claude-code or codex). bin overrides
// the executable name/path when non-empty.
func NewRunner(h harness.Name, bin string) (Runner, error) {
	switch h {
	case harness.ClaudeCode:
		if bin == "" {
			bin = "claude"
		}
		return &ClaudeRunner{Bin: bin}, nil
	case harness.Codex:
		if bin == "" {
			bin = "codex"
		}
		return &CodexRunner{Bin: bin}, nil
	default:
		return nil, fmt.Errorf("client extraction does not support harness %q (supported: claude-code, codex)", h)
	}
}

// ClaudeRunner invokes `claude -p` in an isolated temporary directory with
// hooks, MCP servers, built-in tools, and user settings/CLAUDE.md disabled,
// while forwarding only allowlisted proxy/auth/model environment variables
// from the user's Claude settings.json (respecting CLAUDE_CONFIG_DIR).
type ClaudeRunner struct {
	Bin string
}

// Harness returns harness.ClaudeCode.
func (r *ClaudeRunner) Harness() harness.Name { return harness.ClaudeCode }

// Run executes `claude -p --model <model> --output-format json --tools ""` with
// QUIPU_HOOK_DISABLE=1, --setting-sources project, --settings disabling all
// hooks, --strict-mcp-config with empty --mcp-config, and allowlisted env vars
// inherited from the user's Claude settings.json without overriding existing
// process environment variables.
func (r *ClaudeRunner) Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	tmpDir, err := os.MkdirTemp("", "quipu-claude-extract-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	settingsPath := filepath.Join(tmpDir, "settings.json")
	mcpPath := filepath.Join(tmpDir, "mcp.json")
	if err := os.WriteFile(settingsPath, []byte(`{"disableAllHooks":true,"hooks":{}}`), 0o600); err != nil {
		return nil, fmt.Errorf("write settings: %w", err)
	}
	if err := os.WriteFile(mcpPath, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		return nil, fmt.Errorf("write mcp config: %w", err)
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = DefaultClaudeModel
	}
	args := []string{
		"-p",
		"--model", model,
		"--output-format", "json",
		"--tools", "",
		"--system-prompt", req.SystemPrompt,
		"--setting-sources", "project",
		"--settings", settingsPath,
		"--strict-mcp-config",
		"--mcp-config", mcpPath,
	}

	bin := r.Bin
	if bin == "" {
		bin = "claude"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = tmpDir
	cmd.Stdin = strings.NewReader(req.UserPrompt)
	env := mergeClaudeSettingsEnv(os.Environ(), claudeSettingsPath())
	cmd.Env = withEnv(env, hook.EnvHookDisable, "1")

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err = cmd.Run()
	elapsedMS := time.Since(start).Milliseconds()
	if err != nil {
		detail := extractClaudeErrorDetail(stdout.Bytes(), stderr.Bytes())
		if detail != "" {
			return nil, fmt.Errorf("claude -p failed (%v): %s", err, truncate(detail, 400))
		}
		return nil, fmt.Errorf("claude -p failed: %w", err)
	}

	res, err := parseClaudeOutput(stdout.Bytes(), model, elapsedMS)
	if err != nil {
		return nil, err
	}
	return res, nil
}

func extractClaudeErrorDetail(stdout, stderr []byte) string {
	trimmedOut := bytes.TrimSpace(stdout)
	if len(trimmedOut) > 0 {
		var env claudeJSONEnvelope
		if json.Unmarshal(trimmedOut, &env) == nil && strings.TrimSpace(env.Result) != "" {
			return strings.TrimSpace(env.Result)
		}
	}
	if s := strings.TrimSpace(string(stderr)); s != "" {
		return s
	}
	return string(trimmedOut)
}

type claudeJSONEnvelope struct {
	Type       string `json:"type"`
	Subtype    string `json:"subtype"`
	IsError    bool   `json:"is_error"`
	Result     string `json:"result"`
	DurationMS int64  `json:"duration_ms"`
	Usage      struct {
		InputTokens              int `json:"input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		OutputTokens             int `json:"output_tokens"`
	} `json:"usage"`
	ModelUsage map[string]json.RawMessage `json:"modelUsage"`
}

func parseClaudeOutput(raw []byte, fallbackModel string, elapsedMS int64) (*RunResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("claude -p produced empty output")
	}
	var env claudeJSONEnvelope
	if err := json.Unmarshal(trimmed, &env); err == nil && (env.Type == "result" || env.Result != "" || env.IsError) {
		if env.IsError {
			msg := strings.TrimSpace(env.Result)
			if msg == "" {
				msg = "claude -p returned is_error=true"
			}
			return nil, errors.New(msg)
		}
		dur := env.DurationMS
		if dur <= 0 {
			dur = elapsedMS
		}
		model := fallbackModel
		for k := range env.ModelUsage {
			if k != "" {
				model = k
				break
			}
		}
		inTok := env.Usage.InputTokens + env.Usage.CacheCreationInputTokens + env.Usage.CacheReadInputTokens
		return &RunResult{
			RawOutput:    env.Result,
			Model:        model,
			InputTokens:  inTok,
			OutputTokens: env.Usage.OutputTokens,
			DurationMS:   dur,
		}, nil
	}
	// Fallback: treat raw stdout as the model reply directly.
	return &RunResult{
		RawOutput:  string(trimmed),
		Model:      fallbackModel,
		DurationMS: elapsedMS,
	}, nil
}

// CodexRunner invokes `codex exec` in an isolated temporary CODEX_HOME (copying
// auth.json if present so the user's subscription works without loading hooks
// or MCP servers) with QUIPU_HOOK_DISABLE=1.
type CodexRunner struct {
	Bin string
}

// Harness returns harness.Codex.
func (r *CodexRunner) Harness() harness.Name { return harness.Codex }

// Run executes `codex exec --ephemeral --sandbox read-only --json -`.
func (r *CodexRunner) Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	tmpDir, err := os.MkdirTemp("", "quipu-codex-extract-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	codexHome := filepath.Join(tmpDir, "codex-home")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		return nil, fmt.Errorf("create codex home: %w", err)
	}
	srcHome := codexSourceHome()
	copyCodexAuth(srcHome, codexHome)
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), buildCodexConfig(srcHome), 0o600); err != nil {
		return nil, fmt.Errorf("write codex config: %w", err)
	}

	args := []string{"exec", "--ephemeral", "--sandbox", "read-only", "--json", "--skip-git-repo-check"}
	model := strings.TrimSpace(req.Model)
	if model != "" {
		args = append(args, "--model", model)
	}
	args = append(args, "-")

	bin := r.Bin
	if bin == "" {
		bin = "codex"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = tmpDir
	cmd.Stdin = strings.NewReader(combineSystemAndUser(req.SystemPrompt, req.UserPrompt))
	env := withEnv(os.Environ(), hook.EnvHookDisable, "1")
	env = withEnv(env, "CODEX_HOME", codexHome)
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err = cmd.Run()
	elapsedMS := time.Since(start).Milliseconds()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return nil, fmt.Errorf("codex exec failed (%v): %s", err, truncate(detail, 400))
		}
		return nil, fmt.Errorf("codex exec failed: %w", err)
	}

	return parseCodexOutput(stdout.Bytes(), model, elapsedMS)
}

func codexSourceHome() string {
	if src := strings.TrimSpace(os.Getenv("CODEX_HOME")); src != "" {
		return src
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".codex")
	}
	return ""
}

func copyCodexAuth(srcHome, dstHome string) {
	if srcHome == "" {
		return
	}
	b, err := os.ReadFile(filepath.Join(srcHome, "auth.json"))
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dstHome, "auth.json"), b, 0o600)
}

// codexIsolatedConfig is the minimal config.toml written to the temporary
// CODEX_HOME. It always pins model_reasoning_effort to "low" and selectively
// copies only model/provider routing settings from the user's config.toml so
// custom gateways work without inheriting hooks, MCP servers, or notify rules.
type codexIsolatedConfig struct {
	Model                string         `toml:"model,omitempty"`
	ModelReasoningEffort string         `toml:"model_reasoning_effort"`
	ModelProvider        string         `toml:"model_provider,omitempty"`
	OpenAIBaseURL        string         `toml:"openai_base_url,omitempty"`
	ChatGPTBaseURL       string         `toml:"chatgpt_base_url,omitempty"`
	ModelProviders       map[string]any `toml:"model_providers,omitempty"`
}

func buildCodexConfig(srcHome string) []byte {
	cfg := codexIsolatedConfig{
		ModelReasoningEffort: "low",
	}
	if srcHome != "" {
		if data, err := os.ReadFile(filepath.Join(srcHome, "config.toml")); err == nil {
			var raw map[string]any
			if err := toml.Unmarshal(data, &raw); err == nil {
				if v, ok := raw["model"].(string); ok && strings.TrimSpace(v) != "" {
					cfg.Model = v
				}
				if v, ok := raw["model_provider"].(string); ok && strings.TrimSpace(v) != "" {
					cfg.ModelProvider = v
				}
				if v, ok := raw["openai_base_url"].(string); ok && strings.TrimSpace(v) != "" {
					cfg.OpenAIBaseURL = v
				}
				if v, ok := raw["chatgpt_base_url"].(string); ok && strings.TrimSpace(v) != "" {
					cfg.ChatGPTBaseURL = v
				}
				if mp, ok := raw["model_providers"].(map[string]any); ok && len(mp) > 0 {
					cfg.ModelProviders = mp
				}
			}
		}
	}
	var buf bytes.Buffer
	buf.WriteString("# isolated extraction config\n")
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return []byte("# isolated extraction config\nmodel_reasoning_effort = \"low\"\n")
	}
	return buf.Bytes()
}

// allowedClaudeEnvKeys lists the exact environment variable names allowed to be
// forwarded from the user's Claude settings.json "env" map into `claude -p`.
// Covers Anthropic endpoint/auth/model-mapping, Bedrock, Vertex, Foundry,
// HTTP proxy/mTLS, and API timeout settings. Never logs or returns values.
var allowedClaudeEnvKeys = map[string]bool{
	// Anthropic endpoint, auth, and model alias mapping.
	"ANTHROPIC_API_KEY":                     true,
	"ANTHROPIC_AUTH_TOKEN":                  true,
	"ANTHROPIC_BASE_URL":                    true,
	"ANTHROPIC_CUSTOM_HEADERS":              true,
	"ANTHROPIC_MODEL":                       true,
	"ANTHROPIC_SMALL_FAST_MODEL":            true,
	"ANTHROPIC_DEFAULT_HAIKU_MODEL":         true,
	"ANTHROPIC_DEFAULT_SONNET_MODEL":        true,
	"ANTHROPIC_DEFAULT_OPUS_MODEL":          true,
	"ANTHROPIC_BEDROCK_BASE_URL":            true,
	"ANTHROPIC_VERTEX_BASE_URL":             true,
	"ANTHROPIC_VERTEX_PROJECT_ID":           true,
	"ANTHROPIC_FOUNDRY_API_KEY":             true,
	"ANTHROPIC_FOUNDRY_BASE_URL":            true,
	"ANTHROPIC_FOUNDRY_RESOURCE":            true,
	"ANTHROPIC_SMALL_FAST_MODEL_AWS_REGION": true,

	// Amazon Bedrock.
	"CLAUDE_CODE_USE_BEDROCK":       true,
	"CLAUDE_CODE_SKIP_BEDROCK_AUTH": true,
	"AWS_REGION":                    true,
	"AWS_DEFAULT_REGION":            true,
	"AWS_PROFILE":                   true,
	"AWS_ACCESS_KEY_ID":             true,
	"AWS_SECRET_ACCESS_KEY":         true,
	"AWS_SESSION_TOKEN":             true,
	"AWS_BEARER_TOKEN_BEDROCK":      true,
	"AWS_CONFIG_FILE":               true,
	"AWS_SHARED_CREDENTIALS_FILE":   true,
	"AWS_WEB_IDENTITY_TOKEN_FILE":   true,
	"AWS_ROLE_ARN":                  true,

	// Google Vertex AI (per-model VERTEX_REGION_CLAUDE_* keys are matched by prefix).
	"CLAUDE_CODE_USE_VERTEX":         true,
	"CLAUDE_CODE_SKIP_VERTEX_AUTH":   true,
	"CLOUD_ML_REGION":                true,
	"GOOGLE_APPLICATION_CREDENTIALS": true,
	"GOOGLE_CLOUD_PROJECT":           true,
	"GOOGLE_CLOUD_LOCATION":          true,
	"GOOGLE_CLOUD_QUOTA_PROJECT":     true,

	// Microsoft Foundry and mTLS client certificates.
	"CLAUDE_CODE_USE_FOUNDRY":           true,
	"CLAUDE_CODE_SKIP_FOUNDRY_AUTH":     true,
	"CLAUDE_CODE_CLIENT_CERT":           true,
	"CLAUDE_CODE_CLIENT_KEY":            true,
	"CLAUDE_CODE_CLIENT_KEY_PASSPHRASE": true,

	// Network proxies.
	"HTTP_PROXY":  true,
	"http_proxy":  true,
	"HTTPS_PROXY": true,
	"https_proxy": true,
	"NO_PROXY":    true,
	"no_proxy":    true,
	"ALL_PROXY":   true,
	"all_proxy":   true,

	// Request timeout.
	"API_TIMEOUT_MS": true,
}

func isAllowedClaudeEnvKey(k string) bool {
	if allowedClaudeEnvKeys[k] {
		return true
	}
	return strings.HasPrefix(k, "VERTEX_REGION_CLAUDE_")
}

func claudeSettingsPath() string {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return filepath.Join(dir, "settings.json")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".claude", "settings.json")
	}
	return ""
}

// mergeClaudeSettingsEnv reads the user's Claude settings.json and appends
// allowlisted "env" entries that are not already present in baseEnv. Missing
// files, malformed JSON, or non-string entries degrade silently without error.
func mergeClaudeSettingsEnv(baseEnv []string, settingsPath string) []string {
	if settingsPath == "" {
		return baseEnv
	}
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		return baseEnv
	}
	var doc struct {
		Env map[string]json.RawMessage `json:"env"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || len(doc.Env) == 0 {
		return baseEnv
	}
	keys := make([]string, 0, len(doc.Env))
	for k := range doc.Env {
		if isAllowedClaudeEnvKey(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	out := make([]string, len(baseEnv), len(baseEnv)+len(keys))
	copy(out, baseEnv)
	for _, k := range keys {
		if hasEnv(out, k) {
			continue
		}
		var v string
		if err := json.Unmarshal(doc.Env[k], &v); err != nil || v == "" {
			continue
		}
		out = append(out, k+"="+v)
	}
	return out
}

func hasEnv(env []string, key string) bool {
	prefix := key + "="
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
			return true
		}
	}
	return false
}

func combineSystemAndUser(system, user string) string {
	return system + "\n\n" + user
}

func parseCodexOutput(raw []byte, fallbackModel string, elapsedMS int64) (*RunResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("codex exec produced empty output")
	}
	var (
		lastMsg string
		inTok   int
		outTok  int
		parsed  bool
	)
	for _, line := range bytes.Split(trimmed, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var ev struct {
			Type  string `json:"type"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Item *struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
			Usage *struct {
				InputTokens       int `json:"input_tokens"`
				CachedInputTokens int `json:"cached_input_tokens"`
				OutputTokens      int `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		if ev.Type == "" {
			continue
		}
		parsed = true
		switch ev.Type {
		case "error", "turn.failed":
			if ev.Error != nil && ev.Error.Message != "" {
				return nil, errors.New(ev.Error.Message)
			}
		case "item.completed":
			if ev.Item != nil && (ev.Item.Type == "agent_message" || ev.Item.Type == "message") && ev.Item.Text != "" {
				lastMsg = ev.Item.Text
			}
		case "turn.completed":
			if ev.Usage != nil {
				inTok += ev.Usage.InputTokens + ev.Usage.CachedInputTokens
				outTok += ev.Usage.OutputTokens
			}
		}
	}
	if parsed {
		if lastMsg == "" {
			return nil, errors.New("codex exec returned no assistant message")
		}
		return &RunResult{
			RawOutput:    lastMsg,
			Model:        fallbackModel,
			InputTokens:  inTok,
			OutputTokens: outTok,
			DurationMS:   elapsedMS,
		}, nil
	}
	// Fallback: plain output (e.g. direct JSON).
	return &RunResult{
		RawOutput:  string(trimmed),
		Model:      fallbackModel,
		DurationMS: elapsedMS,
	}, nil
}

func withEnv(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
			if !replaced {
				out = append(out, prefix+val)
				replaced = true
			}
			continue
		}
		out = append(out, e)
	}
	if !replaced {
		out = append(out, prefix+val)
	}
	return out
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}
