package cli

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
)

type stubPrompter struct {
	answers []string
	err     error
	asked   int
}

func (s *stubPrompter) Ask(string, string) (string, error) {
	s.asked++
	if s.err != nil {
		return "", s.err
	}
	if len(s.answers) == 0 {
		return "n", nil
	}
	a := s.answers[0]
	s.answers = s.answers[1:]
	return a, nil
}

func (s *stubPrompter) Secret(string) (string, error) { return "", nil }
func (s *stubPrompter) Say(string, ...any)            {}

func TestAgentGrantSessionsAndAllCLI(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")

	if code, out, errOut := run(t, "--home", home, "init", "--username", "tester"); code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}
	if code, out, errOut := run(t, "--home", home, "agent", "create", "a1"); code != 0 {
		t.Fatalf("agent create: %d %s %s", code, out, errOut)
	}

	// "all" must not grant sessions.
	code, out, errOut := run(t, "--home", home, "agent", "grant", "a1", "personal", "all")
	if code != 0 || strings.Contains(out, "sessions") {
		t.Fatalf("grant all: %d %s %s", code, out, errOut)
	}

	// Explicit sessions grant succeeds.
	code, out, errOut = run(t, "--home", home, "agent", "grant", "a1", "personal", "read,sessions")
	if code != 0 || !strings.Contains(out, "read,sessions") {
		t.Fatalf("grant read,sessions: %d %s %s", code, out, errOut)
	}

	// Revoking sessions takes effect immediately.
	code, out, errOut = run(t, "--home", home, "agent", "grant", "a1", "personal", "read")
	if code != 0 || strings.Contains(out, "sessions") {
		t.Fatalf("revoke sessions: %d %s %s", code, out, errOut)
	}
}

func TestInstallCreateAgentSessionsModes(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")
	if code, out, errOut := run(t, "--home", home, "init", "--username", "tester"); code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}

	// Verify flag exists on install command.
	cmd := newInstallCmd(&globalFlags{home: home}, false)
	if fl := cmd.Flags().Lookup("grant-sessions"); fl == nil || fl.DefValue != "false" {
		t.Fatalf("expected --grant-sessions flag defaulting to false, got %+v", fl)
	}

	ctx := context.Background()
	cfg, err := config.Load(config.Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	aClosed := false
	defer func() {
		if !aClosed {
			a.Close()
		}
	}()

	p, err := defaultUser(ctx, a, "")
	if err != nil {
		t.Fatal(err)
	}
	checkHasSessions := func(name string, want bool) {
		t.Helper()
		ag, err := a.Agents.Find(ctx, p, name)
		if err != nil {
			t.Fatalf("find %s: %v", name, err)
		}
		gs, err := a.Grants.List(ctx, p, ag.ID)
		if err != nil {
			t.Fatalf("list grants %s: %v", name, err)
		}
		if len(gs) != 1 {
			t.Fatalf("%s grants len = %d, want 1", name, len(gs))
		}
		if got := gs[0].Perms.Has(domain.PermSessions); got != want {
			t.Errorf("%s has sessions=%v, want %v (perms=%v)", name, got, want, gs[0].Perms)
		}
	}

	// Non-interactive default: no sessions.
	if _, err := createAgentWithKey(ctx, a, harness.ClaudeCode, "nonint-default", false, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	checkHasSessions("nonint-default", false)

	// Non-interactive explicit flag: grants sessions.
	if _, err := createAgentWithKey(ctx, a, harness.ClaudeCode, "nonint-flag", true, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	checkHasSessions("nonint-flag", true)

	// Interactive default (EOF / empty / "n"): no sessions.
	prEOF := &stubPrompter{err: io.EOF}
	if _, err := createAgentWithKey(ctx, a, harness.ClaudeCode, "int-eof", false, prEOF, io.Discard); err != nil {
		t.Fatal(err)
	}
	if prEOF.asked != 1 {
		t.Errorf("int-eof asked=%d, want 1", prEOF.asked)
	}
	checkHasSessions("int-eof", false)

	// Interactive "y": grants sessions.
	prYes := &stubPrompter{answers: []string{"y"}}
	if _, err := createAgentWithKey(ctx, a, harness.ClaudeCode, "int-yes", false, prYes, io.Discard); err != nil {
		t.Fatal(err)
	}
	if prYes.asked != 1 {
		t.Errorf("int-yes asked=%d, want 1", prYes.asked)
	}
	checkHasSessions("int-yes", true)

	// Existing agent: ensureHarnessAgent never prompts and leaves permissions untouched.
	prExisting := &stubPrompter{answers: []string{"y"}}
	var buf bytes.Buffer
	g := &globalFlags{home: home}
	aClosed = true
	a.Close() // release lock before ensureHarnessAgent opens it
	if _, err := ensureHarnessAgent(ctx, g, harness.ClaudeCode, "nonint-default", false, prExisting, &buf); err != nil {
		t.Fatal(err)
	}
	if prExisting.asked != 0 {
		t.Errorf("existing agent must not prompt, asked=%d", prExisting.asked)
	}
	a2, err := app.New(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a2.Close()
	ag, err := a2.Agents.Find(ctx, p, "nonint-default")
	if err != nil {
		t.Fatal(err)
	}
	gs, err := a2.Grants.List(ctx, p, ag.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gs) != 1 || gs[0].Perms.Has(domain.PermSessions) {
		t.Errorf("existing agent permissions changed: %+v", gs)
	}
}
