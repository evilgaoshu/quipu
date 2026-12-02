package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/evilgaoshu/quipu/internal/harness"
)

// Codex CLI: hooks in $CODEX_HOME/hooks.json (or <project>/.codex/hooks.json),
// the MCP server and hook trust state in config.toml.
//
// Codex silently skips untrusted hooks under `codex exec`; trust is stored
// per hook as [hooks.state."<hooks.json path>:<event>:<group>:<handler>"]
// trusted_hash = "sha256:<hex>", where the hash covers the normalised hook
// declaration (codex-rs/hooks/src/engine/discovery.rs, hook_hash). The
// installer writes those hashes for its own hooks (--trust-hooks, on by
// default) so the hooks run without a manual review.
func planCodex(o *Options, remove bool) (*Plan, error) {
	p := &Plan{Harness: o.Harness, Scope: o.Scope}
	var hooksPath, mcpConfig string
	userConfig := filepath.Join(o.CodexHome, "config.toml")
	if o.Scope == ScopeUser {
		hooksPath = filepath.Join(o.CodexHome, "hooks.json")
		mcpConfig = userConfig
	} else {
		hooksPath = filepath.Join(o.ProjectDir, ".codex", "hooks.json")
		mcpConfig = filepath.Join(o.ProjectDir, ".codex", "config.toml")
	}
	absHooks, err := filepath.Abs(hooksPath)
	if err != nil {
		return nil, err
	}
	// hooks.json
	before, err := readFile(hooksPath)
	if err != nil {
		return nil, err
	}
	doc, err := ParseJSON(before)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", hooksPath, err)
	}
	hooks, ok := doc.Obj("hooks")
	if !ok {
		return nil, fmt.Errorf("%s: \"hooks\" is not an object", hooksPath)
	}
	want := map[string]*Object{}
	var order []string
	timeouts := map[string]int{}
	for _, k := range harness.Events(harness.Codex) {
		ev := harness.HookEventName(harness.Codex, k)
		order = append(order, ev)
		t := 10
		switch {
		case k.Injects():
			t = 5
		case k == harness.SessionEnd:
			t = 3 // Codex caps SessionEnd at 3 s
		}
		timeouts[ev] = t
		h := NewObject()
		h.Set("type", "command")
		h.Set("command", hookCommand(o, ev))
		h.Set("timeout", json.Number(strconv.Itoa(t)))
		want[ev] = h
	}
	mergeHookEvents(hooks, harness.Codex, want, order, remove)
	if hooks.Len() == 0 {
		doc.Delete("hooks")
	}
	after, err := FormatJSON(doc)
	if err != nil {
		return nil, err
	}
	if doc.Len() == 0 && (before == nil || remove) {
		after = nil
	}
	p.add(hooksPath, before, after, fileMode(hooksPath, defaultFileMode(o, 0o644)))

	// Trust keys for our handlers (group index after the merge, handler 0).
	var trust []trustEntry
	if !remove && o.TrustHooks {
		for _, ev := range order {
			groups := arr(mustGet(hooks, ev))
			for gi, g := range groups {
				gobj, ok := g.(*Object)
				if !ok {
					continue
				}
				for hi, h := range arr(mustGet(gobj, "hooks")) {
					ho, ok := h.(*Object)
					if !ok || !isQuipuHandler(ho, harness.Codex) {
						continue
					}
					key := fmt.Sprintf("%s:%s:%d:%d", absHooks, codexEventLabel(ev), gi, hi)
					trust = append(trust, trustEntry{key: key, hash: CodexHookHash(ev, str(mustGet(ho, "command")), timeouts[ev])})
				}
			}
		}
	}

	// config.toml: MCP server block (+ trust state in the user config).
	var mcpBlock strings.Builder
	if !remove {
		fmt.Fprintf(&mcpBlock, "[mcp_servers.%s]\n", MCPName)
		if o.stdioMCP() {
			fmt.Fprintf(&mcpBlock, "command = %s\n", tomlString(o.QuipuBin))
			args := mcpStdioArgs(o)
			quoted := make([]string, len(args))
			for i, a := range args {
				quoted[i] = tomlString(a)
			}
			fmt.Fprintf(&mcpBlock, "args = [%s]\n", strings.Join(quoted, ", "))
			// Codex strips non-default environment variables from stdio MCP
			// subprocesses; forward optional QUIPU_HOME / QUIPU_PROFILE so
			// custom data dirs and profiles work without passing any secret.
			mcpBlock.WriteString("env_vars = [\"QUIPU_HOME\", \"QUIPU_PROFILE\"]\n")
		} else {
			fmt.Fprintf(&mcpBlock, "url = %s\n", tomlString(o.ServerURL+"/mcp"))
			if !o.oauthMCP() {
				fmt.Fprintf(&mcpBlock, "bearer_token_env_var = %s\n", tomlString(o.KeyEnv))
			}
		}
		if o.ApproveWrites {
			mcpBlock.WriteString("default_tools_approval_mode = \"approve\"\n")
		}
		for _, t := range readOnlyTools {
			fmt.Fprintf(&mcpBlock, "\n[mcp_servers.%s.tools.%s]\napproval_mode = \"approve\"\n", MCPName, t)
		}
	}
	trustBlock := func(existing map[string]any) (string, []string) {
		var b strings.Builder
		var keys []string
		states := map[string]any{}
		if hs, ok := existing["hooks"].(map[string]any); ok {
			if st, ok := hs["state"].(map[string]any); ok {
				states = st
			}
		}
		for _, t := range trust {
			if _, defined := states[t.key]; defined {
				// Defined outside our block (e.g. approved in the TUI):
				// leave it; a stale hash shows up as "modified" in /hooks.
				if st, ok := states[t.key].(map[string]any); ok && st["trusted_hash"] == t.hash {
					keys = append(keys, t.key)
				}
				continue
			}
			fmt.Fprintf(&b, "\n[hooks.state.%s]\ntrusted_hash = %s\n", tomlString(t.key), tomlString(t.hash))
			keys = append(keys, t.key)
		}
		return b.String(), keys
	}

	var trustedKeys []string
	files := []string{mcpConfig}
	if mcpConfig != userConfig {
		files = append(files, userConfig)
	}
	for _, cfgPath := range files {
		cb, err := readFile(cfgPath)
		if err != nil {
			return nil, err
		}
		outside := stripBlock(string(cb))
		var parsed map[string]any
		if _, err := toml.Decode(outside, &parsed); err != nil {
			return nil, fmt.Errorf("%s is not valid TOML: %w", cfgPath, err)
		}
		var block strings.Builder
		if cfgPath == mcpConfig && !remove {
			if ms, ok := parsed["mcp_servers"].(map[string]any); ok {
				if _, dup := ms[MCPName]; dup {
					return nil, fmt.Errorf("%s already defines [mcp_servers.%s] outside Quipu's managed block; remove it and run the install again", cfgPath, MCPName)
				}
			}
			block.WriteString(mcpBlock.String())
		}
		if cfgPath == userConfig && !remove {
			tb, keys := trustBlock(parsed)
			block.WriteString(tb)
			trustedKeys = keys
		}
		next := replaceBlock(string(cb), block.String())
		var nb []byte
		if next != "" || cb != nil {
			nb = []byte(next)
		}
		if strings.TrimSpace(next) == "" && (cb == nil || remove) {
			nb = nil
		}
		mode := defaultFileMode(o, 0o644)
		if cfgPath == userConfig {
			mode = 0o600
		}
		p.add(cfgPath, cb, nb, fileMode(cfgPath, mode))
	}

	if !remove {
		p.Manifest = &Manifest{Harness: string(o.Harness), Scope: string(o.Scope), Files: append([]string{hooksPath}, files...),
			AddedMCP: true, ServerURL: o.ServerURL, QuipuBin: o.QuipuBin, MCPAuth: o.EffectiveMCPAuth(), HookMode: HookModeCommand, TrustKeys: trustedKeys}
		switch {
		case o.stdioMCP():
			p.Notes = append(p.Notes, fmt.Sprintf("MCP runs via `quipu mcp stdio` (Experimental) and hooks run via `quipu hook`; both read %s/client.toml automatically (no %s environment variable needed).", o.QuipuHome, o.KeyEnv))
		case o.oauthMCP():
			p.Notes = append(p.Notes, fmt.Sprintf("MCP uses OAuth: run `codex mcp login %s` once to sign in. The hooks read %s/client.toml.", MCPName, o.QuipuHome))
		default:
			p.Notes = append(p.Notes, fmt.Sprintf("Codex reads the API key from %s (bearer_token_env_var); export it in the shell that starts codex. The hooks also read %s/client.toml.", o.KeyEnv, o.QuipuHome))
		}
		if o.TrustHooks {
			p.Notes = append(p.Notes, "Hook trust hashes were written to config.toml; if `codex` still reports \"Hooks need review\", approve them once with /hooks.")
		} else {
			p.Notes = append(p.Notes, "Open `codex` once and approve the Quipu hooks with /hooks: untrusted hooks are skipped silently under `codex exec`.")
		}
		if !o.ApproveWrites {
			p.Notes = append(p.Notes, "Read-only tools (memory_search, memory_get, project_list) are pre-approved; memory_add/update/archive ask for approval (use --approve-writes to allow them in `codex exec`).")
		}
	}
	return p, nil
}

type trustEntry struct{ key, hash string }

// codexEventLabel is Codex's snake_case event label used in trust keys.
func codexEventLabel(ev string) string {
	switch ev {
	case "SessionStart":
		return "session_start"
	case "UserPromptSubmit":
		return "user_prompt_submit"
	case "Stop":
		return "stop"
	case "PreCompact":
		return "pre_compact"
	case "SessionEnd":
		return "session_end"
	}
	var b strings.Builder
	for i, r := range ev {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// CodexHookHash reproduces Codex's trust hash of a command hook without a
// matcher: sha256 over the key-sorted compact JSON of
// {"event_name", "hooks": [{"type":"command","command","timeout","async":false}]}.
func CodexHookHash(event, command string, timeout int) string {
	identity := map[string]any{
		"event_name": codexEventLabel(event),
		"hooks": []any{map[string]any{
			"async":   false,
			"command": command,
			"timeout": timeout,
			"type":    "command",
		}},
	}
	b, _ := marshalNoEscape(identity) // Go sorts map keys, like serde_json's sort_all_objects
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Managed block markers in TOML files.
const (
	blockBegin = "# >>> quipu: managed by `quipu install`; `quipu uninstall` removes this block"
	blockEnd   = "# <<< quipu"
)

// stripBlock returns the document without Quipu's managed block.
func stripBlock(s string) string { return replaceBlock(s, "") }

// replaceBlock replaces (or appends, or removes when block is "") the
// managed block.
func replaceBlock(s, block string) string {
	start := strings.Index(s, blockBegin)
	rest := s
	if start >= 0 {
		end := strings.Index(s[start:], blockEnd)
		if end >= 0 {
			end = start + end + len(blockEnd)
			if end < len(s) && s[end] == '\n' {
				end++
			}
			rest = strings.TrimRight(s[:start], "\n")
			if tail := strings.TrimLeft(s[end:], "\n"); tail != "" {
				if rest != "" {
					rest += "\n\n"
				}
				rest += tail
			}
		}
	}
	rest = strings.TrimRight(rest, "\n")
	if strings.TrimSpace(block) == "" {
		if rest == "" {
			return ""
		}
		return rest + "\n"
	}
	var b strings.Builder
	if rest != "" {
		b.WriteString(rest)
		b.WriteString("\n\n")
	}
	b.WriteString(blockBegin)
	b.WriteString("\n")
	b.WriteString(strings.Trim(block, "\n"))
	b.WriteString("\n")
	b.WriteString(blockEnd)
	b.WriteString("\n")
	return b.String()
}

// tomlString quotes s as a TOML basic string.
func tomlString(s string) string {
	b, _ := marshalNoEscape(s) // JSON string escapes are valid TOML basic-string escapes
	return string(b)
}
