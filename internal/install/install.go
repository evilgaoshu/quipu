// Package install writes and removes Quipu's harness integrations: hooks
// and the MCP server entry for Claude Code, Codex CLI, Gemini CLI and
// Antigravity, the MCP server and a project rule for Cursor, and a generic
// MCP snippet for other clients (MCPSnippet).
//
// Rules: installs are idempotent (re-running replaces Quipu's own entries
// and leaves everything else alone), configuration is merged rather than
// overwritten (JSON key order is preserved; Codex's config.toml gets a
// marked block), every file is backed up before it is changed
// (<file>.quipu-backup-<time>), --dry-run prints a diff instead of writing,
// and uninstall removes only what Quipu added (hooks whose command runs
// "quipu hook" or whose URL is a Quipu hook endpoint, and the "quipu" MCP
// server when Quipu created it, as recorded in the install manifest).
package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/harness"
)

// Scope selects user-wide or per-project configuration.
type Scope string

// Scopes.
const (
	ScopeUser    Scope = "user"
	ScopeProject Scope = "project"
)

// Hook modes for Claude Code (the only harness with http hooks).
const (
	// HookModeAuto: command hooks (reading client.toml, no env var needed).
	HookModeAuto    = "auto"
	HookModeCommand = "command"
	HookModeHTTP    = "http"
)

// MCPName is the MCP server name Quipu registers.
const MCPName = "quipu"

// Options configure an install or uninstall.
type Options struct {
	Harness harness.Name
	Scope   Scope
	// UserHome is the user's home directory (default os.UserHomeDir).
	UserHome string
	// ProjectDir is the project root for ScopeProject (default cwd).
	ProjectDir string
	// CodexHome overrides $CODEX_HOME (default <UserHome>/.codex).
	CodexHome string
	// QuipuHome is the Quipu client home (manifest, client.toml).
	QuipuHome string
	// QuipuBin is the absolute path of the quipu binary used in command
	// hooks.
	QuipuBin string
	// ServerURL is the Quipu server base URL.
	ServerURL string
	// KeyEnv is the environment variable holding the API key (default
	// QUIPU_API_KEY).
	KeyEnv string
	// HookMode applies to Claude Code: auto | command | http.
	HookMode string
	// ApproveWrites also pre-approves the write tools (memory_add,
	// memory_update, memory_archive); read-only tools are always approved.
	ApproveWrites bool
	// TrustHooks records Codex hook trust hashes so the hooks run without
	// a manual review in the TUI (default true for Codex).
	TrustHooks bool
	// APIKey is the agent key, for harnesses whose MCP configuration
	// cannot read it from the environment (Antigravity documents no
	// variable expansion in headers, so the key is written literally).
	APIKey string
	// MCPAuth is how the harness authenticates to /mcp:
	//   - "auto" (default): "stdio" for local claude-code/codex, else "key"
	//   - "stdio": `quipu mcp stdio` proxy reading client.toml (Experimental)
	//   - "key": Streamable HTTP with Bearer API key from KeyEnv
	//   - "oauth": Streamable HTTP without Authorization header (OAuth 2.1)
	MCPAuth string
	// Now stamps backups (tests).
	Now func() time.Time
}

func (o *Options) defaults() error {
	if o.Scope == "" {
		o.Scope = ScopeUser
	}
	if o.Scope != ScopeUser && o.Scope != ScopeProject {
		return fmt.Errorf("scope %q: want user|project", o.Scope)
	}
	if o.UserHome == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		o.UserHome = h
	}
	if o.Scope == ScopeProject && o.ProjectDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		o.ProjectDir = wd
	}
	if o.CodexHome == "" {
		if v := os.Getenv("CODEX_HOME"); v != "" {
			o.CodexHome = v
		} else {
			o.CodexHome = filepath.Join(o.UserHome, ".codex")
		}
	}
	if o.QuipuHome == "" {
		o.QuipuHome = filepath.Join(o.UserHome, ".quipu")
	}
	if o.QuipuBin == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		o.QuipuBin = exe
	}
	if o.ServerURL == "" {
		o.ServerURL = "http://127.0.0.1:7737"
	}
	o.ServerURL = strings.TrimRight(o.ServerURL, "/")
	if _, err := url.Parse(o.ServerURL); err != nil {
		return fmt.Errorf("server url: %w", err)
	}
	if o.KeyEnv == "" {
		o.KeyEnv = "QUIPU_API_KEY"
	}
	if o.HookMode == "" {
		o.HookMode = HookModeAuto
	}
	switch o.HookMode {
	case HookModeAuto, HookModeCommand, HookModeHTTP:
	default:
		return fmt.Errorf("hook mode %q: want auto|command|http", o.HookMode)
	}
	switch o.MCPAuth {
	case "":
		o.MCPAuth = MCPAuthAuto
	case MCPAuthAuto, MCPAuthStdio, MCPAuthKey, MCPAuthOAuth:
	default:
		return fmt.Errorf("mcp auth %q: want auto|stdio|key|oauth", o.MCPAuth)
	}
	if o.MCPAuth == MCPAuthOAuth && o.Harness == harness.Antigravity {
		return errors.New("--mcp-auth oauth is not supported for antigravity (its documentation describes no OAuth for MCP); use an API key")
	}
	if o.MCPAuth == MCPAuthStdio && o.Harness != harness.ClaudeCode && o.Harness != harness.Codex {
		return fmt.Errorf("--mcp-auth stdio is currently supported for claude-code and codex (got %s)", o.Harness)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return nil
}

// MCP authentication modes (Options.MCPAuth).
const (
	MCPAuthAuto  = "auto"
	MCPAuthStdio = "stdio"
	MCPAuthKey   = "key"
	MCPAuthOAuth = "oauth"
)

// EffectiveMCPAuth resolves MCPAuthAuto to a concrete mode for the harness and server.
func (o *Options) EffectiveMCPAuth() string {
	m := o.MCPAuth
	if m == "" || m == MCPAuthAuto {
		if (o.Harness == harness.ClaudeCode || o.Harness == harness.Codex) && IsLocalURL(o.ServerURL) {
			return MCPAuthStdio
		}
		return MCPAuthKey
	}
	return m
}

// EffectiveHookMode resolves HookModeAuto to a concrete hook mode for Claude Code.
func (o *Options) EffectiveHookMode() string {
	if o.HookMode == HookModeHTTP {
		return HookModeHTTP
	}
	return HookModeCommand
}

// NeedsKeyEnv reports whether the installed configuration references KeyEnv in
// the environment (true for key-auth HTTP MCP or Claude Code HTTP hooks).
func (o *Options) NeedsKeyEnv() bool {
	if o.Harness == harness.ClaudeCode && o.EffectiveHookMode() == HookModeHTTP {
		return true
	}
	if o.Harness == harness.Antigravity && o.Scope == ScopeUser && o.APIKey != "" {
		return false
	}
	return o.EffectiveMCPAuth() == MCPAuthKey
}

// oauthMCP reports whether the MCP entry is written without a key.
func (o *Options) oauthMCP() bool { return o.EffectiveMCPAuth() == MCPAuthOAuth }

// stdioMCP reports whether the MCP entry uses `quipu mcp stdio`.
func (o *Options) stdioMCP() bool { return o.EffectiveMCPAuth() == MCPAuthStdio }

// mcpStdioArgs returns the argument list for `quipu mcp stdio`.
func mcpStdioArgs(o *Options) []string {
	return []string{"mcp", "stdio", "--harness", string(o.Harness)}
}

// defaultFileMode returns 0600 for user-scope files and projectDef for project-scope files.
func defaultFileMode(o *Options, projectDef os.FileMode) os.FileMode {
	if o.Scope == ScopeUser {
		return 0o600
	}
	return projectDef
}

// Change is one file to write (or delete when After is nil).
type Change struct {
	Path   string
	Before []byte // nil: file does not exist
	After  []byte // nil: delete the file
	Mode   os.FileMode
}

// Plan is the set of changes for an install or uninstall, with notes for
// the user (approval steps, environment variables).
type Plan struct {
	Harness  harness.Name
	Scope    Scope
	Changes  []Change
	Notes    []string
	Manifest *Manifest
}

// Manifest records what an install added, for uninstall.
type Manifest struct {
	Harness   string    `json:"harness"`
	Scope     string    `json:"scope"`
	Files     []string  `json:"files"`
	AddedMCP  bool      `json:"added_mcp"`
	ServerURL string    `json:"server_url"`
	QuipuBin  string    `json:"quipu_bin"`
	MCPAuth   string    `json:"mcp_auth,omitempty"`
	HookMode  string    `json:"hook_mode,omitempty"`
	TrustKeys []string  `json:"trust_keys,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

func manifestPath(o *Options) string {
	name := string(o.Harness) + "-" + string(o.Scope)
	if o.Scope == ScopeProject {
		sum := shortHash(o.ProjectDir)
		name += "-" + sum
	}
	return filepath.Join(o.QuipuHome, "install", name+".json")
}

func loadManifest(o *Options) *Manifest {
	b, err := os.ReadFile(manifestPath(o))
	if err != nil {
		return nil
	}
	var m Manifest
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return &m
}

// Install computes the changes that install the harness integration.
func Install(o Options) (*Plan, error) {
	if err := o.defaults(); err != nil {
		return nil, err
	}
	switch o.Harness {
	case harness.ClaudeCode:
		return planClaude(&o, false)
	case harness.Codex:
		return planCodex(&o, false)
	case harness.GeminiCLI:
		return planGemini(&o, false)
	case harness.Antigravity:
		return planAntigravity(&o, false)
	case harness.Cursor:
		return planCursor(&o, false)
	}
	return nil, fmt.Errorf("unsupported harness %q", o.Harness)
}

// Uninstall computes the changes that remove Quipu's entries.
func Uninstall(o Options) (*Plan, error) {
	if err := o.defaults(); err != nil {
		return nil, err
	}
	switch o.Harness {
	case harness.ClaudeCode:
		return planClaude(&o, true)
	case harness.Codex:
		return planCodex(&o, true)
	case harness.GeminiCLI:
		return planGemini(&o, true)
	case harness.Antigravity:
		return planAntigravity(&o, true)
	case harness.Cursor:
		return planCursor(&o, true)
	}
	return nil, fmt.Errorf("unsupported harness %q", o.Harness)
}

// readFile returns the file content, or nil if it does not exist.
func readFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

func fileMode(path string, def os.FileMode) os.FileMode {
	if st, err := os.Stat(path); err == nil {
		return st.Mode().Perm()
	}
	return def
}

// add appends a change if the content differs.
func (p *Plan) add(path string, before, after []byte, mode os.FileMode) {
	if before != nil && after != nil && bytes.Equal(before, after) {
		return
	}
	if before == nil && after == nil {
		return
	}
	p.Changes = append(p.Changes, Change{Path: path, Before: before, After: after, Mode: mode})
}

// Diff renders the plan as a diff.
func (p *Plan) Diff() string {
	var b strings.Builder
	for _, c := range p.Changes {
		switch {
		case c.Before == nil:
			fmt.Fprintf(&b, "(new file)\n")
		case c.After == nil:
			fmt.Fprintf(&b, "(delete file)\n")
		}
		b.WriteString(Diff(c.Path, c.Before, c.After))
		b.WriteByte('\n')
	}
	return b.String()
}

// Apply writes the plan: each existing file is first copied to
// <file>.quipu-backup-<timestamp>; files are replaced atomically. The
// manifest is updated last. It returns the backup paths.
func (p *Plan) Apply(now time.Time, manifestFile string, w io.Writer) ([]string, error) {
	var backups []string
	stamp := now.UTC().Format("20060102-150405")
	for _, c := range p.Changes {
		if c.Before != nil {
			bk := c.Path + ".quipu-backup-" + stamp
			if err := os.WriteFile(bk, c.Before, 0o600); err != nil {
				return backups, fmt.Errorf("backup %s: %w", c.Path, err)
			}
			backups = append(backups, bk)
		}
		if c.After == nil {
			if err := os.Remove(c.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return backups, err
			}
			continue
		}
		if err := writeAtomic(c.Path, c.After, c.Mode); err != nil {
			return backups, err
		}
		if w != nil {
			fmt.Fprintf(w, "wrote %s\n", c.Path)
		}
	}
	if manifestFile != "" {
		if p.Manifest == nil {
			_ = os.Remove(manifestFile)
		} else {
			p.Manifest.UpdatedAt = now.UTC()
			b, _ := json.MarshalIndent(p.Manifest, "", "  ")
			if err := writeAtomic(manifestFile, append(b, '\n'), 0o600); err != nil {
				return backups, err
			}
		}
	}
	return backups, nil
}

// ManifestPath returns where the manifest of o is stored.
func ManifestPath(o Options) (string, error) {
	if err := o.defaults(); err != nil {
		return "", err
	}
	return manifestPath(&o), nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	if mode == 0 {
		mode = 0o644
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".quipu-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ---- shared helpers ----

// hookCommand is the command line of a command hook.
func hookCommand(o *Options, event string) string {
	return shellQuote(o.QuipuBin) + " hook " + string(o.Harness) + " " + event
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`!*?[]{}()<>|&;#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// isQuipuHandler reports whether a hook handler object was written by
// Quipu: a command running "quipu hook <harness>" or a URL ending in
// /v1/hooks/<harness>.
func isQuipuHandler(h *Object, hn harness.Name) bool {
	if cmd := str(mustGet(h, "command")); cmd != "" {
		return strings.Contains(cmd, "quipu") && strings.Contains(cmd, " hook "+string(hn))
	}
	if u := str(mustGet(h, "url")); u != "" {
		return strings.Contains(u, "/v1/hooks/"+string(hn))
	}
	return false
}

func mustGet(o *Object, k string) any {
	v, _ := o.Get(k)
	return v
}

// mergeHookEvents updates a Claude-Code-style hooks object
// ({"<Event>": [{"matcher"?, "hooks": [handler...]}]}): Quipu's handlers
// are removed from every event, then (unless remove) want[event] is
// appended as a new group. Empty groups and events are dropped.
func mergeHookEvents(hooks *Object, hn harness.Name, want map[string]*Object, order []string, remove bool) {
	for _, ev := range hooks.Keys() {
		groups := arr(mustGet(hooks, ev))
		var kept []any
		for _, g := range groups {
			gobj, ok := g.(*Object)
			if !ok {
				kept = append(kept, g)
				continue
			}
			hs := arr(mustGet(gobj, "hooks"))
			var keepH []any
			for _, h := range hs {
				if ho, ok := h.(*Object); ok && isQuipuHandler(ho, hn) {
					continue
				}
				keepH = append(keepH, h)
			}
			if len(keepH) == 0 && len(hs) > 0 {
				continue
			}
			if len(hs) > 0 {
				gobj.Set("hooks", keepH)
			}
			kept = append(kept, gobj)
		}
		if len(kept) == 0 {
			hooks.Delete(ev)
		} else {
			hooks.Set(ev, kept)
		}
	}
	if remove {
		return
	}
	for _, ev := range order {
		h, ok := want[ev]
		if !ok {
			continue
		}
		group := NewObject()
		group.Set("hooks", []any{h})
		groups := arr(mustGet(hooks, ev))
		hooks.Set(ev, append(groups, group))
	}
}

// readOnlyTools are pre-approved by every installer.
var readOnlyTools = []string{"memory_search", "memory_get", "project_list"}

// writeTools are approved only with --approve-writes.
var writeTools = []string{"memory_add", "memory_update", "memory_archive"}

func shortHash(s string) string {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return fmt.Sprintf("%08x", h)
}

// IsLocalURL reports loopback server URLs.
func IsLocalURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func isLocalURL(raw string) bool { return IsLocalURL(raw) }
