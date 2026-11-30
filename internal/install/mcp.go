package install

import (
	"fmt"
	"strings"
)

// setMCPServer adds (or, with remove, deletes) the "quipu" entry of an
// {"mcpServers": {...}} document. On remove the entry is deleted only when
// Quipu created it (manifest) or it points at serverURL. It returns
// whether the entry counts as added by Quipu, for the manifest.
func setMCPServer(doc *Object, path string, prev *Manifest, serverURL string, srv *Object, remove bool) (bool, error) {
	servers, ok := doc.Obj("mcpServers")
	if !ok {
		return false, fmt.Errorf("%s: \"mcpServers\" is not an object", path)
	}
	_, existed := servers.Get(MCPName)
	added := !existed || (prev != nil && prev.AddedMCP)
	if remove {
		if prev == nil || prev.AddedMCP || ownsMCP(servers, serverURL) {
			servers.Delete(MCPName)
		}
	} else {
		servers.Set(MCPName, srv)
	}
	if servers.Len() == 0 {
		doc.Delete("mcpServers")
	}
	return added, nil
}

// existingBearer returns the literal Authorization header of an existing
// "quipu" MCP entry ("" when absent or when it is a variable reference).
func existingBearer(doc *Object) string {
	servers, ok := doc.Get("mcpServers")
	if !ok {
		return ""
	}
	so, ok := servers.(*Object)
	if !ok {
		return ""
	}
	v, ok := so.Get(MCPName)
	if !ok {
		return ""
	}
	e, ok := v.(*Object)
	if !ok {
		return ""
	}
	h, ok := mustGet(e, "headers").(*Object)
	if !ok {
		return ""
	}
	a := str(mustGet(h, "Authorization"))
	if strings.HasPrefix(a, "Bearer qp_") {
		return a
	}
	return ""
}

// MCPSnippet is the generic Streamable HTTP MCP configuration printed by
// `quipu install mcp --print`, for clients without an installer. key is
// the literal API key when one was just created; otherwise the snippet
// references the environment variable keyEnv in the most common syntax and
// the notes explain the per-client spelling.
func MCPSnippet(serverURL, keyEnv, key string) string {
	serverURL = strings.TrimRight(serverURL, "/")
	auth := "Bearer ${" + keyEnv + "}"
	if key != "" {
		auth = "Bearer " + key
	}
	srv := NewObject()
	srv.Set("type", "http")
	srv.Set("url", serverURL+"/mcp")
	hdr := NewObject()
	hdr.Set("Authorization", auth)
	srv.Set("headers", hdr)
	servers := NewObject()
	servers.Set(MCPName, srv)
	doc := NewObject()
	doc.Set("mcpServers", servers)
	b, _ := FormatJSON(doc)
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Quipu MCP server (Streamable HTTP)\n#   URL:    %s/mcp\n#   Header: Authorization: %s\n#\n", serverURL, auth)
	sb.WriteString("# Generic mcpServers snippet; merge it into your client's MCP configuration:\n")
	sb.Write(b)
	sb.WriteString(`#
# Field names differ per client (see docs/harness-setup.md):
#   Cursor          ~/.cursor/mcp.json        "url", "${env:VAR}" in headers (or: quipu install cursor)
#   VS Code         .vscode/mcp.json          top-level "servers", "type": "http", "${env:VAR}" or "${input:id}"
#   Devin Desktop   ~/.config/devin/mcp_config.json  "url", "transport": "http" (formerly Windsurf)
#   Zed             settings.json             "context_servers": {"quipu": {"url", "headers"}} (literal key)
#   Antigravity     ~/.gemini/config/mcp_config.json (or: quipu install antigravity)
# Read-only tools: memory_search, memory_get, project_list. Write tools: memory_add, memory_update, memory_archive.
`)
	return sb.String()
}
