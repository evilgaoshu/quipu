package install

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/evilgaoshu/quipu/internal/harness"
)

// Gemini CLI: hooks and the MCP server in ~/.gemini/settings.json (or
// <project>/.gemini/settings.json). Gemini CLI only has command hooks;
// timeouts are in milliseconds. MCP uses httpUrl (Streamable HTTP; "url"
// is the legacy SSE transport) and expands $VAR in headers.
func planGemini(o *Options, remove bool) (*Plan, error) {
	p := &Plan{Harness: o.Harness, Scope: o.Scope}
	path := filepath.Join(o.UserHome, ".gemini", "settings.json")
	if o.Scope == ScopeProject {
		path = filepath.Join(o.ProjectDir, ".gemini", "settings.json")
	}
	prev := loadManifest(o)
	before, err := readFile(path)
	if err != nil {
		return nil, err
	}
	doc, err := ParseJSON(before)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	hooks, ok := doc.Obj("hooks")
	if !ok {
		return nil, fmt.Errorf("%s: \"hooks\" is not an object", path)
	}
	want := map[string]*Object{}
	var order []string
	for _, k := range harness.Events(harness.GeminiCLI) {
		ev := harness.HookEventName(harness.GeminiCLI, k)
		order = append(order, ev)
		ms := 10000
		if k.Injects() {
			ms = 5000
		}
		h := NewObject()
		h.Set("name", "quipu")
		h.Set("type", "command")
		h.Set("command", hookCommand(o, ev))
		h.Set("timeout", json.Number(strconv.Itoa(ms)))
		want[ev] = h
	}
	mergeHookEvents(hooks, harness.GeminiCLI, want, order, remove)
	if hooks.Len() == 0 {
		doc.Delete("hooks")
	}
	servers, ok := doc.Obj("mcpServers")
	if !ok {
		return nil, fmt.Errorf("%s: \"mcpServers\" is not an object", path)
	}
	_, existed := servers.Get(MCPName)
	added := !existed || (prev != nil && prev.AddedMCP)
	if remove {
		if prev == nil || prev.AddedMCP || ownsMCP(servers, o.ServerURL) {
			servers.Delete(MCPName)
		}
	} else {
		srv := NewObject()
		srv.Set("httpUrl", o.ServerURL+"/mcp")
		if !o.oauthMCP() {
			hdr := NewObject()
			hdr.Set("Authorization", "Bearer $"+o.KeyEnv)
			srv.Set("headers", hdr)
		}
		// trust skips confirmation for every tool of the server, so it is
		// only set when writes are pre-approved too.
		srv.Set("trust", o.ApproveWrites)
		servers.Set(MCPName, srv)
	}
	if servers.Len() == 0 {
		doc.Delete("mcpServers")
	}
	after, err := FormatJSON(doc)
	if err != nil {
		return nil, err
	}
	if doc.Len() == 0 && (before == nil || remove) {
		after = nil
	}
	p.add(path, before, after, fileMode(path, defaultFileMode(o, 0o644)))
	if !remove {
		p.Manifest = &Manifest{Harness: string(o.Harness), Scope: string(o.Scope), Files: []string{path},
			AddedMCP: added, ServerURL: o.ServerURL, QuipuBin: o.QuipuBin, MCPAuth: o.EffectiveMCPAuth(), HookMode: HookModeCommand}
		if o.oauthMCP() {
			p.Notes = append(p.Notes, "MCP uses OAuth: Gemini CLI discovers Quipu's authorization server on the first 401; authenticate with /mcp auth quipu.")
		} else {
			p.Notes = append(p.Notes, fmt.Sprintf("Gemini CLI expands $%s in the MCP headers; export it in the shell that starts gemini.", o.KeyEnv))
		}
		p.Notes = append(p.Notes, "Gemini CLI runs hooks only in trusted folders (headless: GEMINI_CLI_TRUST_WORKSPACE=true or --skip-trust).")
		if !o.ApproveWrites {
			p.Notes = append(p.Notes, "Gemini CLI asks before each Quipu tool call (per-server trust only); --approve-writes sets trust=true.")
		}
	}
	return p, nil
}
