// Package bootstrap discovers existing project convention files (CLAUDE.md,
// AGENTS.md, .cursorrules, .claude/CLAUDE.md, and Claude Code native project
// memory files) and optional recent local session transcripts, strips any
// Quipu-managed sync blocks, parses atomic candidate memories, redacts secrets
// with internal/secrets, deduplicates against the target project, and seeds
// Quipu so new users never start from an empty database.
package bootstrap

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
)

// SourceKind classifies where a discovered convention file came from.
type SourceKind string

const (
	// SourceRepoRule is a repository-level convention file (CLAUDE.md, AGENTS.md, etc.).
	SourceRepoRule SourceKind = "repo_rule"
	// SourceClaudeMemory is a Claude Code native project memory markdown file.
	SourceClaudeMemory SourceKind = "claude_memory"
)

// RepoRuleFiles lists the convention files checked inside a repository or
// working directory, in deterministic discovery order.
var RepoRuleFiles = []string{
	"CLAUDE.md",
	"AGENTS.md",
	".cursorrules",
	".claude/CLAUDE.md",
}

// MaxFileBytes caps the amount read from any single convention file.
const MaxFileBytes = 2 << 20 // 2 MiB

// Environment variable overrides for Claude Code and Codex locations (also
// useful in tests).
const (
	EnvClaudeDir       = "QUIPU_CLAUDE_DIR"
	EnvClaudeMemoryDir = "QUIPU_CLAUDE_MEMORY_DIR"
	EnvCodexHome       = "CODEX_HOME"
)

// RepoContext describes the working directory and optional git metadata.
type RepoContext struct {
	Dir     string // absolute working directory
	BaseDir string // git root when inside a repository, else Dir
	Repo    string // normalized git remote, if any
	Branch  string // current git branch, if any
	Commit  string // HEAD commit SHA, if any
}

// ResolveRepoContext resolves dir (defaulting to os.Getwd) and reads git
// metadata directly from .git without spawning git.
func ResolveRepoContext(dir string) (RepoContext, error) {
	if strings.TrimSpace(dir) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return RepoContext{}, err
		}
		dir = wd
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return RepoContext{}, err
	}
	st, err := os.Stat(absDir)
	if err != nil {
		return RepoContext{}, err
	}
	if !st.IsDir() {
		return RepoContext{}, domain.Invalidf("%s is not a directory", absDir)
	}
	rc := RepoContext{Dir: absDir, BaseDir: absDir}
	if gi, ok := harness.ReadGit(absDir); ok {
		rc.BaseDir = gi.Root
		rc.Branch = gi.Branch
		rc.Commit = gi.Commit
		if gi.Remote != "" {
			rc.Repo = domain.NormalizeGitRemote(gi.Remote)
		}
	}
	return rc, nil
}

// DiscoveredFile represents one discovered convention or native memory file.
type DiscoveredFile struct {
	Path        string     `json:"path"`
	DisplayPath string     `json:"display_path"`
	Kind        SourceKind `json:"kind"`
	Harness     string     `json:"harness"`
}

// DiscoverOptions configure convention file discovery.
type DiscoverOptions struct {
	ClaudeDir       string
	ClaudeMemoryDir string
	SkipClaudeMem   bool
	Getenv          func(string) string
}

// DiscoverFiles locates existing convention files in rc and (unless skipped)
// Claude Code native project memory markdown files.
func DiscoverFiles(rc RepoContext, opts DiscoverOptions) ([]DiscoveredFile, error) {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	seen := map[string]bool{}
	var out []DiscoveredFile

	addIfFile := func(fullPath, displayPath string, kind SourceKind, h string) {
		clean := filepath.Clean(fullPath)
		if eval, err := filepath.EvalSymlinks(clean); err == nil {
			clean = eval
		}
		if seen[clean] {
			return
		}
		st, err := os.Stat(fullPath)
		if err != nil || st.IsDir() || st.Size() == 0 {
			return
		}
		seen[clean] = true
		out = append(out, DiscoveredFile{
			Path:        fullPath,
			DisplayPath: filepath.ToSlash(displayPath),
			Kind:        kind,
			Harness:     h,
		})
	}

	// 1. Repository root (and working directory if different).
	dirs := []string{rc.BaseDir}
	if rc.Dir != "" && filepath.Clean(rc.Dir) != filepath.Clean(rc.BaseDir) {
		dirs = append(dirs, rc.Dir)
	}
	for _, d := range dirs {
		for _, rel := range RepoRuleFiles {
			full := filepath.Join(d, filepath.FromSlash(rel))
			disp := rel
			if r, err := filepath.Rel(rc.BaseDir, full); err == nil && !strings.HasPrefix(r, "..") {
				disp = filepath.ToSlash(r)
			}
			addIfFile(full, disp, SourceRepoRule, "bootstrap")
		}
	}

	// 2. Claude Code native project memory files (~/.claude/projects/<encoded>/memory/*.md).
	if !opts.SkipClaudeMem {
		memDirs := resolveClaudeMemoryDirs(rc, opts.ClaudeDir, opts.ClaudeMemoryDir, getenv)
		for _, md := range memDirs {
			entries, err := os.ReadDir(md)
			if err != nil {
				continue
			}
			var names []string
			for _, e := range entries {
				if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				if strings.EqualFold(filepath.Ext(e.Name()), ".md") {
					names = append(names, e.Name())
				}
			}
			sort.Strings(names)
			for _, name := range names {
				full := filepath.Join(md, name)
				addIfFile(full, "claude-memory/"+name, SourceClaudeMemory, string(harness.ClaudeCode))
			}
		}
	}

	return out, nil
}

// HasConventionFiles returns the relative names of repo convention files found
// in dir (or its git root). It is fast, non-blocking, and ignores errors.
func HasConventionFiles(dir string) []string {
	rc, err := ResolveRepoContext(dir)
	if err != nil {
		return nil
	}
	files, err := DiscoverFiles(rc, DiscoverOptions{SkipClaudeMem: true})
	if err != nil || len(files) == 0 {
		return nil
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.DisplayPath)
	}
	return out
}

// EncodeClaudeProjectPaths returns the candidate Claude Code project slug
// encodings for dir (deduplicated). Claude Code replaces characters outside
// [A-Za-z0-9-] with '-'; we also include the simple path-separator variant as
// a fallback.
func EncodeClaudeProjectPaths(dir string) []string {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return nil
	}
	var b strings.Builder
	b.Grow(len(clean))
	for _, r := range clean {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else if unicode.IsPrint(r) {
			b.WriteByte('-')
		}
	}
	canonical := b.String()
	slashOnly := strings.NewReplacer("/", "-", `\`, "-").Replace(clean)
	if canonical == slashOnly || slashOnly == "" {
		return []string{canonical}
	}
	return []string{canonical, slashOnly}
}

func resolveClaudeDir(explicit string, getenv func(string) string) string {
	if v := strings.TrimSpace(explicit); v != "" {
		return v
	}
	if v := strings.TrimSpace(getenv(EnvClaudeDir)); v != "" {
		return v
	}
	if home := strings.TrimSpace(getenv("HOME")); home != "" {
		return filepath.Join(home, ".claude")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".claude")
	}
	return ""
}

func resolveClaudeMemoryDirs(rc RepoContext, claudeDir, explicitMemDir string, getenv func(string) string) []string {
	if v := strings.TrimSpace(explicitMemDir); v != "" {
		return []string{v}
	}
	if v := strings.TrimSpace(getenv(EnvClaudeMemoryDir)); v != "" {
		return []string{v}
	}
	cdir := resolveClaudeDir(claudeDir, getenv)
	if cdir == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, target := range uniqueDirs(rc.BaseDir, rc.Dir) {
		for _, slug := range EncodeClaudeProjectPaths(target) {
			p := filepath.Join(cdir, "projects", slug, "memory")
			clean := filepath.Clean(p)
			if seen[clean] {
				continue
			}
			if st, err := os.Stat(clean); err == nil && st.IsDir() {
				seen[clean] = true
				out = append(out, clean)
			}
		}
	}
	return out
}

func uniqueDirs(dirs ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		clean := filepath.Clean(d)
		if !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
		if eval, err := filepath.EvalSymlinks(clean); err == nil && !seen[eval] {
			seen[eval] = true
			out = append(out, eval)
		}
	}
	return out
}
