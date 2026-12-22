package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateContextPath(t *testing.T) {
	valid := []string{"CLAUDE.md", "AGENTS.md", ".cursor/rules/quipu.mdc", ".cursor/rules/go-style.mdc", UserClaudeRulePath}
	for _, p := range valid {
		if _, ok := ValidateContextPath(p); !ok {
			t.Errorf("ValidateContextPath(%q) = false, want true", p)
		}
	}
	invalid := []string{
		"",
		"/etc/passwd",
		"/repo/CLAUDE.md",
		"../CLAUDE.md",
		".cursor/rules/../secret.mdc",
		".cursor/rules/sub/a.mdc",
		".cursor/rules/.mdc",
		".cursor/rules/a.md",
		"README.md",
		"foo\\bar.mdc",
	}
	for _, p := range invalid {
		if _, ok := ValidateContextPath(p); ok {
			t.Errorf("ValidateContextPath(%q) = true, want false", p)
		}
	}
}

func TestReadContextSnapshots(t *testing.T) {
	repo := t.TempDir()
	outside := t.TempDir()
	userHome := t.TempDir()

	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(filepath.Join(repo, "CLAUDE.md"), "# repo claude")
	write(filepath.Join(repo, "internal-rules.md"), "# internal")
	// In-repo symlink is allowed.
	if err := os.Symlink(filepath.Join(repo, "internal-rules.md"), filepath.Join(repo, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	// Out-of-repo symlink must be ignored.
	write(filepath.Join(outside, "secret.mdc"), "TOP SECRET")
	if err := os.MkdirAll(filepath.Join(repo, ".cursor", "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.mdc"), filepath.Join(repo, ".cursor", "rules", "escape.mdc")); err != nil {
		t.Fatal(err)
	}
	// Valid .mdc and oversized .mdc (must be skipped).
	write(filepath.Join(repo, ".cursor", "rules", "good.mdc"), "use gofmt")
	write(filepath.Join(repo, ".cursor", "rules", "huge.mdc"), strings.Repeat("x", MaxContextFileBytes+1))
	// Non-.mdc file is ignored.
	write(filepath.Join(repo, ".cursor", "rules", "notes.txt"), "ignore me")
	// User-level CLAUDE.md exists.
	write(filepath.Join(userHome, ".claude", "CLAUDE.md"), "# user claude")

	// Default: user-level CLAUDE.md is NOT collected.
	snaps := ReadContextSnapshots(repo, ContextReadOptions{UserHome: userHome})
	gotPaths := map[string]string{}
	for _, s := range snaps {
		gotPaths[s.Path] = s.Content
	}
	if len(gotPaths) != 3 {
		t.Fatalf("got %+v, want 3 repo rule files", gotPaths)
	}
	if gotPaths["CLAUDE.md"] != "# repo claude" || gotPaths["AGENTS.md"] != "# internal" || gotPaths[".cursor/rules/good.mdc"] != "use gofmt" {
		t.Fatalf("unexpected snapshots: %+v", gotPaths)
	}
	if _, leaked := gotPaths[".cursor/rules/escape.mdc"]; leaked {
		t.Fatalf("followed symlink outside repo")
	}
	if _, huge := gotPaths[".cursor/rules/huge.mdc"]; huge {
		t.Fatalf("read oversized file")
	}
	if _, user := gotPaths[UserClaudeRulePath]; user {
		t.Fatalf("user CLAUDE.md must not be collected by default")
	}

	// Explicit opt-in includes ~/.claude/CLAUDE.md.
	snaps = ReadContextSnapshots(repo, ContextReadOptions{UserHome: userHome, IncludeUserClaude: true})
	foundUser := false
	for _, s := range snaps {
		if s.Path == UserClaudeRulePath && s.Kind == ContextKindUserRule && s.Content == "# user claude" {
			foundUser = true
		}
	}
	if !foundUser {
		t.Fatalf("opt-in user CLAUDE.md missing: %+v", snaps)
	}

	// Symlinked .cursor/rules directory escaping repo must be skipped.
	repo2 := t.TempDir()
	extRules := t.TempDir()
	write(filepath.Join(extRules, "leak.mdc"), "leak")
	if err := os.MkdirAll(filepath.Join(repo2, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extRules, filepath.Join(repo2, ".cursor", "rules")); err != nil {
		t.Fatal(err)
	}
	if got := ReadContextSnapshots(repo2, ContextReadOptions{UserHome: userHome}); len(got) != 0 {
		t.Fatalf("followed .cursor/rules symlink outside repo: %+v", got)
	}
}

// User-level instructions must stay out without the opt-in, whatever is a
// repository.
func TestReadContextSnapshotsKeepsUserFilesPrivate(t *testing.T) {
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	write(filepath.Join(home, ".claude", "CLAUDE.md"), "private")
	write(filepath.Join(home, ".claude", "skills", "x", "CLAUDE.md"), "private")
	write(filepath.Join(home, ".cursor", "rules", "mine.mdc"), "private")
	link(filepath.Join(home, ".claude", "CLAUDE.md"), filepath.Join(home, "CLAUDE.md"))
	cfg := t.TempDir()
	write(filepath.Join(cfg, "CLAUDE.md"), "private")
	alias := filepath.Join(t.TempDir(), "alias")
	link(filepath.Join(home, ".claude"), alias)

	for name, root := range map[string]string{
		"home is a repository":            home,
		"parent of home":                  filepath.Dir(home),
		"~/.claude is a repository":       filepath.Join(home, ".claude"),
		"below ~/.claude":                 filepath.Join(home, ".claude", "skills", "x"),
		"~/.claude through a link":        alias,
		"CLAUDE_CONFIG_DIR is repository": cfg,
	} {
		if got := ReadContextSnapshots(root, ContextReadOptions{UserHome: home, ClaudeConfigDir: cfg}); len(got) != 0 {
			t.Errorf("%s: collected %+v", name, got)
		}
	}

	project := filepath.Join(home, "src", "app")
	write(filepath.Join(project, "CLAUDE.md"), "project")
	write(filepath.Join(project, ".env"), "PASSWORD=x")
	link(filepath.Join(project, ".env"), filepath.Join(project, "AGENTS.md"))
	got := ReadContextSnapshots(project, ContextReadOptions{UserHome: home, ClaudeConfigDir: cfg})
	if len(got) != 1 || got[0].Path != "CLAUDE.md" || got[0].Content != "project" {
		t.Errorf("project below home: %+v, want only its CLAUDE.md", got)
	}
	write(filepath.Join(home, ".codex", "AGENTS.md"), "private")
	if got := ReadContextSnapshots(filepath.Join(home, ".codex"), ContextReadOptions{UserHome: home}); len(got) != 0 {
		t.Errorf("~/.codex: collected %+v", got)
	}

	// ~/.claude/CLAUDE.md linking into a dotfiles repository.
	home2 := t.TempDir()
	dotfiles := filepath.Join(home2, "dotfiles")
	write(filepath.Join(dotfiles, "CLAUDE.md"), "private")
	write(filepath.Join(dotfiles, "AGENTS.md"), "repo rule")
	if err := os.MkdirAll(filepath.Join(home2, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join(dotfiles, "CLAUDE.md"), filepath.Join(home2, ".claude", "CLAUDE.md"))
	if got := ReadContextSnapshots(dotfiles, ContextReadOptions{UserHome: home2}); len(got) != 1 || got[0].Path != "AGENTS.md" {
		t.Errorf("dotfiles repository: %+v, want only AGENTS.md", got)
	}
	if got := ReadContextSnapshots(project, ContextReadOptions{}); len(got) != 0 {
		t.Errorf("unknown home: collected %+v", got)
	}
}
