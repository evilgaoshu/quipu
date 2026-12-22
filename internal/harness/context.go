package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// MaxContextFileBytes caps each rule file snapshot read at Stop time.
	MaxContextFileBytes = 128 << 10
	// MaxContextFiles caps how many rule files are collected per Stop event.
	MaxContextFiles = 32
	// UserClaudeRulePath is the canonical path label stored when opt-in
	// user-level ~/.claude/CLAUDE.md capture is enabled.
	UserClaudeRulePath = "~/.claude/CLAUDE.md"
	// ContextKindRule marks repository rule files.
	ContextKindRule = "rule"
	// ContextKindUserRule marks opt-in user-level rule files.
	ContextKindUserRule = "user_rule"
)

// ContextSnapshot is a rule file snapshot captured at Stop time.
// Experimental (may change in 1.x).
type ContextSnapshot struct {
	Path    string `json:"path"`              // repo-relative slash path or "~/.claude/CLAUDE.md"
	Kind    string `json:"kind,omitempty"`    // "rule" | "user_rule"
	Hash    string `json:"hash"`              // lowercase hex SHA-256 of redacted content
	Content string `json:"content,omitempty"` // omitted when unchanged (hash-only ref)
}

// ContextReadOptions configures ReadContextSnapshots.
type ContextReadOptions struct {
	// UserHome is the home directory checked when IncludeUserClaude is true.
	UserHome string
	// IncludeUserClaude opts into reading ~/.claude/CLAUDE.md (default false).
	IncludeUserClaude bool
}

// ValidateContextPath reports whether p is an allowed relative rule file path.
// Absolute paths, traversal segments, and unrelated filenames are rejected.
func ValidateContextPath(p string) (kind string, ok bool) {
	if p == UserClaudeRulePath {
		return ContextKindUserRule, true
	}
	if p == "CLAUDE.md" || p == "AGENTS.md" {
		return ContextKindRule, true
	}
	if strings.HasPrefix(p, ".cursor/rules/") && strings.HasSuffix(p, ".mdc") {
		name := strings.TrimPrefix(p, ".cursor/rules/")
		if name != "" && name != ".mdc" && !strings.ContainsAny(name, `/\`) && !strings.Contains(name, "..") && !strings.ContainsRune(name, '\x00') {
			return ContextKindRule, true
		}
	}
	return "", false
}

// SHA256Hex returns the lowercase hex SHA-256 digest of s.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ReadContextSnapshots reads repository rule files (CLAUDE.md, AGENTS.md, and
// .cursor/rules/*.mdc) from repoRoot without following symlinks that escape
// repoRoot, skipping files larger than MaxContextFileBytes. When
// opts.IncludeUserClaude is true, ~/.claude/CLAUDE.md is also read under
// UserClaudeRulePath. Returned Content is raw (callers must redact before
// hashing and uploading).
func ReadContextSnapshots(repoRoot string, opts ContextReadOptions) []ContextSnapshot {
	var out []ContextSnapshot
	if repoRoot != "" {
		if rootReal, err := filepath.EvalSymlinks(repoRoot); err == nil {
			for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
				if content, ok := readContainedFile(rootReal, rel); ok {
					out = append(out, ContextSnapshot{Path: rel, Kind: ContextKindRule, Content: content})
				}
			}
			out = append(out, readCursorRules(rootReal, MaxContextFiles-len(out))...)
		}
	}
	if opts.IncludeUserClaude && opts.UserHome != "" {
		p := filepath.Join(opts.UserHome, ".claude", "CLAUDE.md")
		if content, ok := readBoundedRegularFile(p); ok {
			out = append(out, ContextSnapshot{Path: UserClaudeRulePath, Kind: ContextKindUserRule, Content: content})
		}
	}
	return out
}

func readCursorRules(rootReal string, limit int) []ContextSnapshot {
	if limit <= 0 {
		return nil
	}
	rulesDir := filepath.Join(rootReal, ".cursor", "rules")
	resolvedDir, err := filepath.EvalSymlinks(rulesDir)
	if err != nil || !isWithin(rootReal, resolvedDir) {
		return nil
	}
	ents, err := os.ReadDir(resolvedDir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range ents {
		name := e.Name()
		if !strings.HasSuffix(name, ".mdc") {
			continue
		}
		if _, ok := ValidateContextPath(".cursor/rules/" + name); ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var out []ContextSnapshot
	for _, name := range names {
		if len(out) >= limit {
			break
		}
		rel := ".cursor/rules/" + name
		if content, ok := readContainedFile(rootReal, rel); ok {
			out = append(out, ContextSnapshot{Path: rel, Kind: ContextKindRule, Content: content})
		}
	}
	return out
}

func readContainedFile(rootReal, relSlash string) (string, bool) {
	cand := filepath.Join(rootReal, filepath.FromSlash(relSlash))
	if _, err := os.Lstat(cand); err != nil {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(cand)
	if err != nil || !isWithin(rootReal, resolved) {
		return "", false
	}
	return readBoundedRegularFile(resolved)
}

func isWithin(rootReal, target string) bool {
	rel, err := filepath.Rel(rootReal, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func readBoundedRegularFile(path string) (string, bool) {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > MaxContextFileBytes {
		return "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxContextFileBytes+1))
	if err != nil || len(data) == 0 || len(data) > MaxContextFileBytes {
		return "", false
	}
	return string(data), true
}
