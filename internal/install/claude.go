package install

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/evilgaoshu/quipu/internal/harness"
)

// Claude Code: hooks and tool permissions in settings.json, the MCP server
// in ~/.claude.json (user scope, what `claude mcp add --scope user` writes)
// or .mcp.json (project scope).
//
// Hooks: all hooks default to `type: command` (`quipu hook`), reading the API
// key from client.toml so no QUIPU_API_KEY environment variable is needed.
// Passing --hook-mode http switches UserPromptSubmit to a `type: http` hook
// that POSTs straight to the server (with Authorization: Bearer $QUIPU_API_KEY).
// SessionStart and report events (Stop, PreCompact, SessionEnd) always run
// `quipu hook`.
//
// MCP: defaults to `type: stdio` (`quipu mcp stdio --harness claude-code`) for
// local servers, reading client.toml with no API key in config or env. Remote
// servers default to `type: http` with ${QUIPU_API_KEY}, or pass
// --mcp-auth stdio|key|oauth explicitly.
func planClaude(o *Options, remove bool) (*Plan, error) {
	p := &Plan{Harness: o.Harness, Scope: o.Scope}
	var settingsPath, mcpPath string
	if o.Scope == ScopeUser {
		settingsPath = filepath.Join(o.UserHome, ".claude", "settings.json")
		mcpPath = filepath.Join(o.UserHome, ".claude.json")
	} else {
		settingsPath = filepath.Join(o.ProjectDir, ".claude", "settings.json")
		mcpPath = filepath.Join(o.ProjectDir, ".mcp.json")
	}
	prev := loadManifest(o)

	// settings.json: hooks + permissions.
	before, err := readFile(settingsPath)
	if err != nil {
		return nil, err
	}
	settings, err := ParseJSON(before)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", settingsPath, err)
	}
	hooks, ok := settings.Obj("hooks")
	if !ok {
		return nil, fmt.Errorf("%s: \"hooks\" is not an object", settingsPath)
	}
	useHTTP := o.EffectiveHookMode() == HookModeHTTP
	want := map[string]*Object{}
	var order []string
	for _, k := range harness.Events(harness.ClaudeCode) {
		ev := harness.HookEventName(harness.ClaudeCode, k)
		order = append(order, ev)
		h := NewObject()
		// Claude Code 2.1 does not run http hooks on SessionStart (measured:
		// the request never arrives), so only the prompt hook can be http.
		if k == harness.Prompt && useHTTP {
			h.Set("type", "http")
			h.Set("url", o.ServerURL+"/v1/hooks/claude-code")
			hdr := NewObject()
			hdr.Set("Authorization", "Bearer $"+o.KeyEnv)
			h.Set("headers", hdr)
			h.Set("allowedEnvVars", []any{o.KeyEnv})
			h.Set("timeout", json.Number("3"))
		} else {
			h.Set("type", "command")
			h.Set("command", hookCommand(o, ev))
			if k.Injects() {
				h.Set("timeout", json.Number("5"))
			} else {
				h.Set("timeout", json.Number("10"))
			}
		}
		want[ev] = h
	}
	mergeHookEvents(hooks, harness.ClaudeCode, want, order, remove)
	if hooks.Len() == 0 {
		settings.Delete("hooks")
	}
	perms, ok := settings.Obj("permissions")
	if !ok {
		return nil, fmt.Errorf("%s: \"permissions\" is not an object", settingsPath)
	}
	allow := arr(mustGet(perms, "allow"))
	tools := append([]string(nil), readOnlyTools...)
	if o.ApproveWrites {
		tools = append(tools, writeTools...)
	}
	allow = removeStrings(allow, prefixed("mcp__"+MCPName+"__", append(append([]string(nil), readOnlyTools...), writeTools...)))
	if !remove {
		allow = append(allow, toAny(prefixed("mcp__"+MCPName+"__", tools))...)
	}
	if len(allow) > 0 {
		perms.Set("allow", allow)
	} else {
		perms.Delete("allow")
	}
	if perms.Len() == 0 {
		settings.Delete("permissions")
	}
	after, err := FormatJSON(settings)
	if err != nil {
		return nil, err
	}
	if settings.Len() == 0 && (before == nil || remove) {
		after = nil
	}
	p.add(settingsPath, before, after, fileMode(settingsPath, defaultFileMode(o, 0o644)))

	// MCP server.
	mb, err := readFile(mcpPath)
	if err != nil {
		return nil, err
	}
	doc, err := ParseJSON(mb)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", mcpPath, err)
	}
	servers, ok := doc.Obj("mcpServers")
	if !ok {
		return nil, fmt.Errorf("%s: \"mcpServers\" is not an object", mcpPath)
	}
	_, existed := servers.Get(MCPName)
	added := !existed || (prev != nil && prev.AddedMCP)
	if remove {
		if prev == nil || prev.AddedMCP || ownsMCP(servers, o.ServerURL) {
			servers.Delete(MCPName)
		}
	} else {
		srv := NewObject()
		if o.stdioMCP() {
			srv.Set("type", "stdio")
			srv.Set("command", o.QuipuBin)
			srv.Set("args", toAny(mcpStdioArgs(o)))
		} else {
			srv.Set("type", "http")
			srv.Set("url", o.ServerURL+"/mcp")
			if !o.oauthMCP() {
				hdr := NewObject()
				hdr.Set("Authorization", "Bearer ${"+o.KeyEnv+"}")
				srv.Set("headers", hdr)
			}
		}
		servers.Set(MCPName, srv)
	}
	if servers.Len() == 0 {
		doc.Delete("mcpServers")
	}
	mafter, err := FormatJSON(doc)
	if err != nil {
		return nil, err
	}
	if doc.Len() == 0 && (mb == nil || remove) {
		mafter = nil
	}
	p.add(mcpPath, mb, mafter, fileMode(mcpPath, defaultFileMode(o, 0o644)))

	if !remove {
		p.Manifest = &Manifest{Harness: string(o.Harness), Scope: string(o.Scope), Files: []string{settingsPath, mcpPath},
			AddedMCP: added, ServerURL: o.ServerURL, QuipuBin: o.QuipuBin, MCPAuth: o.EffectiveMCPAuth(), HookMode: o.EffectiveHookMode()}
		if useHTTP {
			p.Notes = append(p.Notes, fmt.Sprintf("UserPromptSubmit uses an http hook to %s; SessionStart, Stop, PreCompact and SessionEnd run %s.",
				o.ServerURL, hookCommand(o, "<event>")))
		}
		switch {
		case o.stdioMCP():
			if useHTTP {
				p.Notes = append(p.Notes, fmt.Sprintf("MCP runs via `quipu mcp stdio` (Experimental), reading %s/client.toml; the UserPromptSubmit http hook still reads %s from the environment (use --hook-mode command to rely on client.toml only).", o.QuipuHome, o.KeyEnv))
			} else {
				p.Notes = append(p.Notes, fmt.Sprintf("MCP runs via `quipu mcp stdio` (Experimental) and all hooks run via `quipu hook`; both read %s/client.toml automatically (no %s environment variable needed).", o.QuipuHome, o.KeyEnv))
			}
		case o.oauthMCP():
			p.Notes = append(p.Notes, "MCP uses OAuth: run /mcp in Claude Code, choose quipu and authenticate (a browser opens Quipu's consent page).")
			if useHTTP {
				p.Notes = append(p.Notes, fmt.Sprintf("The UserPromptSubmit http hook still reads %s from the environment; use --hook-mode command to rely on client.toml only.", o.KeyEnv))
			}
		default:
			p.Notes = append(p.Notes, fmt.Sprintf("Claude Code must see the API key: export %s=qp_... in the shell that starts claude (the MCP server and http hooks read it from the environment).", o.KeyEnv))
		}
		if o.Scope == ScopeProject {
			p.Notes = append(p.Notes, "Project scope: Claude Code asks you to approve the project's .mcp.json server the first time it starts in this directory.")
		}
	}
	return p, nil
}

// ownsMCP reports whether the existing quipu MCP entry was written by Quipu
// (pointing at serverURL or running `quipu mcp stdio`).
func ownsMCP(servers *Object, serverURL string) bool {
	v, ok := servers.Get(MCPName)
	if !ok {
		return false
	}
	o, ok := v.(*Object)
	if !ok {
		return false
	}
	u := str(mustGet(o, "url")) + str(mustGet(o, "httpUrl")) + str(mustGet(o, "serverUrl"))
	if u == serverURL+"/mcp" {
		return true
	}
	if cmd := str(mustGet(o, "command")); strings.Contains(cmd, "quipu") {
		args := arr(mustGet(o, "args"))
		if len(args) >= 2 && str(args[0]) == "mcp" && str(args[1]) == "stdio" {
			return true
		}
	}
	return false
}

func prefixed(prefix string, names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = prefix + n
	}
	return out
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func removeStrings(list []any, drop []string) []any {
	d := map[string]bool{}
	for _, s := range drop {
		d[s] = true
	}
	var out []any
	for _, v := range list {
		if s, ok := v.(string); ok && d[s] {
			continue
		}
		out = append(out, v)
	}
	return out
}
