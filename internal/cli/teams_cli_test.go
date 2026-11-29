package cli

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserTeamImportExportCommands(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	h := func(args ...string) (int, string, string) {
		t.Helper()
		return run(t, append([]string{"--home", home}, args...)...)
	}
	if code, out, errOut := h("init", "--username", "root"); code != 0 {
		t.Fatalf("init: %s %s", out, errOut)
	}
	if code, out, errOut := h("user", "add", "bob", "--display-name", "Bob"); code != 0 || !strings.Contains(out, "Created user bob") {
		t.Fatalf("user add: %d %s %s", code, out, errOut)
	}
	if code, _, _ := h("user", "add", "bob"); code == 0 {
		t.Error("duplicate user add succeeded")
	}
	code, out, _ := h("user", "list")
	if code != 0 || !strings.Contains(out, "bob") || !strings.Contains(out, "root") {
		t.Errorf("user list: %s", out)
	}
	if code, out, _ := h("user", "disable", "bob"); code != 0 || !strings.Contains(out, "disabled") {
		t.Errorf("user disable: %s", out)
	}
	if code, out, _ := h("user", "enable", "bob"); code != 0 || !strings.Contains(out, "enabled") {
		t.Errorf("user enable: %s", out)
	}

	if code, out, errOut := h("team", "create", "backend"); code != 0 || !strings.Contains(out, "owner root") {
		t.Fatalf("team create: %s %s", out, errOut)
	}
	if code, out, errOut := h("team", "add", "backend", "bob", "--role", "viewer"); code != 0 {
		t.Fatalf("team add: %s %s", out, errOut)
	}
	if code, out, _ := h("team", "role", "backend", "bob", "member"); code != 0 || !strings.Contains(out, "member") {
		t.Errorf("team role: %s", out)
	}
	code, out, _ = h("team", "members", "backend")
	if code != 0 || !strings.Contains(out, "bob") || !strings.Contains(out, "owner") {
		t.Errorf("team members: %s", out)
	}
	if code, out, errOut := h("team", "project", "backend", "shared", "--repo", "git@github.com:o/r.git"); code != 0 {
		t.Fatalf("team project: %s %s", out, errOut)
	}
	code, out, _ = h("team", "invite", "backend", "--role", "viewer")
	if code != 0 || !strings.Contains(out, "qi_") {
		t.Errorf("team invite: %s", out)
	}
	if code, _, errOut := h("team", "remove", "backend", "root"); code == 0 || !strings.Contains(errOut, "owner") {
		t.Errorf("removing the last owner: %d %s", code, errOut)
	}

	// Import a Markdown file, export it again in both formats.
	md := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(md, []byte("# notes\n\n## Facts\n\n- The API listens on 7737\n- Builds run on de\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := h("import", md, "--project", "shared", "--dry-run")
	if code != 0 || !strings.Contains(out, "Dry run") || !strings.Contains(out, "2 created") {
		t.Fatalf("import dry run: %d %s %s", code, out, errOut)
	}
	code, out, _ = h("import", md, "--project", "shared")
	if code != 0 || !strings.Contains(out, "2 created") {
		t.Fatalf("import: %s", out)
	}
	code, out, _ = h("import", md, "--project", "shared")
	if code != 0 || !strings.Contains(out, "2 duplicates") {
		t.Errorf("re-import: %s", out)
	}
	code, out, _ = h("export", "--project", "shared")
	if code != 0 || !strings.Contains(out, `"format":"quipu-jsonl"`) || !strings.Contains(out, "The API listens on 7737") {
		t.Errorf("export jsonl: %s", out)
	}
	dir := filepath.Join(t.TempDir(), "md")
	if code, _, errOut := h("export", "--format", "markdown", "--out", dir); code != 0 {
		t.Fatalf("export markdown: %s", errOut)
	}
	b, err := os.ReadFile(filepath.Join(dir, "shared.md"))
	if err != nil || !strings.Contains(string(b), "## Facts") {
		t.Errorf("shared.md: %v %s", err, b)
	}
	if code, _, errOut := h("export", "--format", "markdown"); code == 0 || !strings.Contains(errOut, "--out") {
		t.Errorf("markdown of several projects to stdout: %d %s", code, errOut)
	}
}

func TestServeInitFromEnvironment(t *testing.T) {
	home := filepath.Join(t.TempDir(), "data")
	pwFile := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pwFile, []byte("container-pass-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envAdminUser, "ops")
	t.Setenv(envAdminPasswordFile, pwFile)
	g := &globalFlags{home: home}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := initForServe(context.Background(), g, log); err != nil {
		t.Fatal(err)
	}
	// Idempotent; does not overwrite the password.
	t.Setenv(envAdminPasswordFile, "")
	t.Setenv(envAdminPassword, "another-password")
	if err := initForServe(context.Background(), g, log); err != nil {
		t.Fatal(err)
	}
	code, out, _ := run(t, "--home", home, "user", "list")
	if code != 0 || !strings.Contains(out, "ops") || !strings.Contains(out, "yes") {
		t.Errorf("user list after serve --init: %s", out)
	}
}
