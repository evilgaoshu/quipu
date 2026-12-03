package install

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/evilgaoshu/quipu/internal/harness"
)

// Antigravity (App, IDE and CLI share the configuration; documentation
// only, not run against a real install): hooks in ~/.gemini/config/hooks.json
// (or <project>/.agents/hooks.json), the MCP server in
// ~/.gemini/config/mcp_config.json (or <project>/.agents/mcp_config.json).
//
// hooks.json maps a hook name to its events; for events other than
// PreToolUse/PostToolUse the handlers sit directly under the event key:
//
//	{"quipu": {"SessionStart": [{"type": "command", "command": "...", "timeout": 5}],
//	           "Stop": [{"type": "command", "command": "...", "timeout": 10}]}}
//
// Quipu owns the whole "quipu" hook. Antigravity has no prompt, compaction
// or session-end event: SessionStart injects, Stop reports (extraction is
// debounced by volume), and the server's idle timeout ends the session.
// MCP uses serverUrl (Streamable HTTP; httpUrl is not supported). The docs
// do not mention variable expansion in headers, so the API key is written
// literally (file mode 0600) when it is known.
func planAntigravity(o *Options, remove bool) (*Plan, error) {
	p := &Plan{Harness: o.Harness, Scope: o.Scope}
	dir := filepath.Join(o.UserHome, ".gemini", "config")
	if o.Scope == ScopeProject {
		dir = filepath.Join(o.ProjectDir, ".agents")
	}
	hooksPath := filepath.Join(dir, "hooks.json")
	mcpPath := filepath.Join(dir, "mcp_config.json")
	prev := loadManifest(o)

	before, err := readFile(hooksPath)
	if err != nil {
		return nil, err
	}
	doc, err := ParseJSON(before)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", hooksPath, err)
	}
	if v, ok := doc.Get(MCPName); ok {
		ho, isObj := v.(*Object)
		if !isObj || !antigravityHookIsQuipu(ho) {
			if !remove {
				return nil, fmt.Errorf("%s already defines a hook named %q that Quipu did not write; rename or remove it and run the install again", hooksPath, MCPName)
			}
		} else {
			doc.Delete(MCPName)
		}
	}
	if !remove {
		hk := NewObject()
		for _, k := range harness.Events(harness.Antigravity) {
			ev := harness.HookEventName(harness.Antigravity, k)
			t := 10
			if k.Injects() {
				t = 5
			}
			h := NewObject()
			h.Set("type", "command")
			h.Set("command", hookCommand(o, ev))
			h.Set("timeout", json.Number(strconv.Itoa(t)))
			hk.Set(ev, []any{h})
		}
		doc.Set(MCPName, hk)
	}
	after, err := FormatJSON(doc)
	if err != nil {
		return nil, err
	}
	if doc.Len() == 0 && (before == nil || remove) {
		after = nil
	}
	p.add(hooksPath, before, after, fileMode(hooksPath, defaultFileMode(o, 0o644)))

	mb, err := readFile(mcpPath)
	if err != nil {
		return nil, err
	}
	mdoc, err := ParseJSON(mb)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", mcpPath, err)
	}
	// Never write a literal API key into a project-scoped (git-tracked) file.
	auth := ""
	if o.Scope == ScopeUser {
		if o.APIKey != "" {
			auth = "Bearer " + o.APIKey
		} else if a := existingBearer(mdoc); a != "" {
			auth = a // keep the key written by an earlier install
		}
	}
	if auth == "" {
		auth = "Bearer ${" + o.KeyEnv + "}"
	}
	srv := NewObject()
	srv.Set("serverUrl", o.ServerURL+"/mcp")
	hdr := NewObject()
	hdr.Set("Authorization", auth)
	srv.Set("headers", hdr)
	added, err := setMCPServer(mdoc, mcpPath, prev, o.ServerURL, srv, remove)
	if err != nil {
		return nil, err
	}
	mafter, err := FormatJSON(mdoc)
	if err != nil {
		return nil, err
	}
	if mdoc.Len() == 0 && (mb == nil || remove) {
		mafter = nil
	}
	if o.Scope == ScopeUser {
		p.add(mcpPath, mb, mafter, 0o600)
	} else {
		p.add(mcpPath, mb, mafter, fileMode(mcpPath, 0o644))
	}

	if !remove {
		p.Manifest = &Manifest{Harness: string(o.Harness), Scope: string(o.Scope), Files: []string{hooksPath, mcpPath},
			AddedMCP: added, ServerURL: o.ServerURL, QuipuBin: o.QuipuBin, MCPAuth: o.EffectiveMCPAuth(), HookMode: HookModeCommand}
		p.Notes = append(p.Notes,
			"Antigravity support follows its documentation and has not been tested against a real install yet.",
			"Antigravity has no prompt or session-end hook: memories are injected at session start only (search on demand with the memory_search tool), turns are reported on Stop, and extraction runs when enough has accumulated or after 30 minutes of inactivity.")
		if auth == "Bearer ${"+o.KeyEnv+"}" {
			p.Notes = append(p.Notes, fmt.Sprintf("Antigravity's docs do not say whether ${%s} is expanded in MCP headers: if the MCP tools fail with 401, run the install again with --api-key qp_... (or --create-agent) to write the key into %s (mode 0600).", o.KeyEnv, mcpPath))
		} else {
			p.Notes = append(p.Notes, fmt.Sprintf("The API key is written into %s (mode 0600), because Antigravity documents no variable expansion in MCP headers.", mcpPath))
		}
		p.Notes = append(p.Notes, "Antigravity asks before each MCP tool call until you allow them (policy mcp(quipu/*) or per tool).")
	}
	return p, nil
}

// antigravityHookIsQuipu reports whether every handler of the "quipu" hook
// runs `quipu hook antigravity`.
func antigravityHookIsQuipu(h *Object) bool {
	n := 0
	for _, ev := range h.Keys() {
		if ev == "enabled" {
			continue
		}
		for _, x := range arr(mustGet(h, ev)) {
			ho, ok := x.(*Object)
			if !ok || !isQuipuHandler(ho, harness.Antigravity) {
				return false
			}
			n++
		}
	}
	return n > 0
}
