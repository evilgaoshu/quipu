package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// TestSyncRulesTeamDefaultsAgainstServer: under default team settings, what
// another member's agent pins stays out of rule files until a person
// confirms it.
func TestSyncRulesTeamDefaultsAgainstServer(t *testing.T) {
	e := apitest.New(t)
	bob, _ := e.User("bob")
	teams := service.NewTeamService(e.App.Store, e.App.Authz, e.App.Logger, e.App.Users)
	team, err := teams.Create(e.Ctx, e.Alice, service.CreateTeamInput{Name: "widgets"})
	e.Must(err)
	_, err = teams.AddMember(e.Ctx, e.Alice, team.ID, "bob", domain.RoleMember)
	e.Must(err)
	proj, err := e.App.Projects.Create(e.Ctx, e.Alice, service.CreateProjectInput{Kind: domain.ProjectTeam, TeamID: team.ID, Name: "widgets",
		Bindings: []service.BindingInput{{Type: domain.BindingGitRemote, Pattern: "github.com/acme/widgets"}}})
	e.Must(err)
	_, aliceKey := e.Agent(e.Alice, "alice-cli", domain.PermRead, proj)
	_, bobKey := e.Agent(bob, "bob-bot", domain.PermRead|domain.PermWrite|domain.PermUpdate, proj)

	// An active memory nobody has confirmed, which bob's agent then rewrites
	// and pins. Creation is reviewed by default, later changes are not.
	rep, err := e.App.Memories.Import(e.Ctx, e.Alice, &service.ImportBatch{Format: "mem0", Memories: []service.ImportMemory{
		{Line: 1, Memory: domain.Memory{Content: "Original note.", Kind: domain.KindNote, Trust: domain.TrustAgent}},
	}}, service.ImportOptions{TargetProjectID: proj.ID})
	e.Must(err)
	id := rep.Items[0].MemoryID
	e.Bearer(bobKey).Do("PATCH", "/v1/memories/"+id, map[string]any{"content": "Rewritten by another agent.", "mode": "pinned"}).Want(200)

	repo := t.TempDir()
	e.Must(os.MkdirAll(filepath.Join(repo, ".git"), 0o755))
	e.Must(os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644))
	e.Must(os.WriteFile(filepath.Join(repo, ".git", "config"),
		[]byte("[remote \"origin\"]\n\turl = https://github.com/acme/widgets.git\n"), 0o644))
	claude := filepath.Join(repo, "CLAUDE.md")
	e.Must(os.WriteFile(claude, []byte("# Widgets\n"), 0o644))
	home := t.TempDir()

	run := func(args ...string) (int, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{"--home", home, "sync", "rules", "--dir", repo, "--server", e.Server.URL, "--api-key", aliceKey}, args...)
		code := Execute(context.Background(), full, &out, &errBuf)
		return code, out.String() + errBuf.String()
	}
	written := func() bool {
		b, err := os.ReadFile(claude)
		e.Must(err)
		return strings.Contains(string(b), "Rewritten by another agent.")
	}

	code, out := run()
	if code != 0 || written() {
		t.Fatalf("default run: code=%d written=%v\n%s", code, written(), out)
	}
	if !strings.Contains(out, "left out 1 pinned memory nobody has confirmed: "+id) || !strings.Contains(out, "--include human,pinned") {
		t.Errorf("default run output:\n%s", out)
	}

	// Passing the flag, even with its default value, is honoured.
	if code, out = run("--include", "human,pinned"); code != 0 || !written() {
		t.Fatalf("explicit include: code=%d\n%s", code, out)
	}
	// The next default run takes the entry out again.
	if code, out = run("--check"); code != 1 {
		t.Errorf("--check with an unconfirmed entry: code=%d\n%s", code, out)
	}
	if code, out = run(); code != 0 || written() {
		t.Fatalf("run after explicit include: code=%d\n%s", code, out)
	}
	if code, out = run("--check"); code != 0 {
		t.Errorf("--check: code=%d\n%s", code, out)
	}

	// Once a person confirms it, the default includes it.
	e.Login("alice", apitest.Password).Do("POST", "/v1/memories/"+id+"/confirm", nil).Want(200)
	if code, out = run(); code != 0 || !written() {
		t.Fatalf("after confirm: code=%d\n%s", code, out)
	}
}
