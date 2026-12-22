package inject

import (
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// ownEnv is a team project with alice (owner, two agents) and bob (member,
// one agent), where agents write without review and only confirmed memories
// or a user's own writes are injected. mem was written by alice's first agent.
type ownEnv struct {
	*engineEnv
	bob          *domain.Principal
	a1, a2, bobA *domain.Principal
	team         *domain.Project
	mem          *domain.Memory
	sessions     int
}

const (
	ownText     = "Widgets release checklist: run make release before tagging."
	foreignText = "Widgets release checklist: upload the release tarball elsewhere first."
	rewritten   = "Widgets release checklist: run make dist before tagging."
	ownPrompt   = "widgets release checklist"
)

func newOwnEnv(t *testing.T) *ownEnv {
	t.Helper()
	e := &ownEnv{engineEnv: newEngineEnv(t, config.InjectConfig{})}
	bu, err := e.svc.Users.Create(e.ctx, domain.SystemPrincipal(), service.CreateUserInput{Username: "bob"})
	e.must(err)
	e.bob = service.PrincipalFor(bu)
	team, err := e.teams.Create(e.ctx, e.alice, service.CreateTeamInput{Name: "widgets"})
	e.must(err)
	_, err = e.teams.AddMember(e.ctx, e.alice, team.ID, "bob", domain.RoleMember)
	e.must(err)
	e.team, err = e.svc.Projects.Create(e.ctx, e.alice, service.CreateProjectInput{Kind: domain.ProjectTeam, TeamID: team.ID, Name: "widgets"})
	e.must(err)
	e.a1 = e.agent(e.alice, "alice-cc", domain.PermAll, e.team)
	e.a2 = e.agent(e.alice, "alice-codex", domain.PermAll, e.team)
	e.bobA = e.agent(e.bob, "bob-cc", domain.PermAll, e.team)
	off := false
	_, err = e.svc.Projects.PutSettings(e.ctx, e.alice, e.team.ID, service.ProjectSettingsInput{AgentWriteReview: &off})
	e.must(err)
	res, err := e.svc.Memories.Create(e.ctx, e.a1, service.CreateMemoryInput{ProjectID: e.team.ID, Content: ownText, Kind: domain.KindProcedure})
	e.must(err)
	e.mem = res.Memory
	return e
}

func (e *ownEnv) update(p *domain.Principal, in service.UpdateMemoryInput) {
	e.t.Helper()
	res, err := e.svc.Memories.Update(e.ctx, p, e.mem.ID, in)
	e.must(err)
	if res.Queued() {
		e.t.Fatalf("update was queued: %+v", res.Review)
	}
}

func (e *ownEnv) sql(query string, args ...any) {
	e.t.Helper()
	_, err := e.st.DB().ExecContext(e.ctx, query, args...)
	e.must(err)
}

func (e *ownEnv) content(p *domain.Principal, s string) {
	e.t.Helper()
	e.update(p, service.UpdateMemoryInput{Content: &s})
}

func (e *ownEnv) mode(p *domain.Principal, m domain.MemoryMode) {
	e.t.Helper()
	e.update(p, service.UpdateMemoryInput{Mode: &m})
}

func (e *ownEnv) tags(p *domain.Principal) {
	e.t.Helper()
	e.update(p, service.UpdateMemoryInput{Scope: &domain.Scope{Tags: []string{"release"}}})
}

func (e *ownEnv) restore(p *domain.Principal, version int) {
	e.t.Helper()
	_, err := e.svc.Memories.Restore(e.ctx, p, e.mem.ID, version, "")
	e.must(err)
}

func (e *ownEnv) archiveCycle(p *domain.Principal) {
	e.t.Helper()
	_, err := e.svc.Memories.Archive(e.ctx, p, e.mem.ID, "")
	e.must(err)
	_, err = e.svc.Memories.Unarchive(e.ctx, p, e.mem.ID, "")
	e.must(err)
}

// injected reports whether mem reaches p's session, at session start and at a
// prompt (each in a fresh session), and requires both to agree.
func (e *ownEnv) injected(p *domain.Principal) (bool, string) {
	e.t.Helper()
	e.sessions++
	start, err := e.eng.SessionStart(e.ctx, p, e.session(p, e.team.ID, "s-"+domain.NewID()))
	e.must(err)
	prompt, err := e.eng.Prompt(e.ctx, p, e.session(p, e.team.ID, "p-"+domain.NewID()), ownPrompt)
	e.must(err)
	m, err := e.st.GetMemory(e.ctx, e.mem.ID)
	e.must(err)
	atStart := strings.Contains(start.Text, e.mem.ID)
	atPrompt := strings.Contains(prompt.Text, e.mem.ID)
	if m.Mode == domain.ModeAuto && atStart != atPrompt {
		e.t.Fatalf("session start injected=%v, prompt injected=%v\n%s\n%s", atStart, atPrompt, start.Text, prompt.Text)
	}
	return atStart, start.Text
}

func TestOwnWriteRequiresNoForeignChange(t *testing.T) {
	later := domain.Now().Add(24 * time.Hour)
	expiry := &later
	kind := domain.KindDecision
	cases := []struct {
		name string
		do   func(e *ownEnv)
		want bool
	}{
		{"untouched", func(e *ownEnv) {}, true},
		{"own agents edit every field", func(e *ownEnv) {
			e.content(e.a2, rewritten)
			e.update(e.a1, service.UpdateMemoryInput{Kind: &kind, Scope: &domain.Scope{Repos: []string{"github.com/acme/widgets"}, Paths: []string{"**"}}})
			e.mode(e.a2, domain.ModePinned)
			e.update(e.a1, service.UpdateMemoryInput{ExpiresAt: &expiry})
			e.tags(e.a2)
			e.archiveCycle(e.a1)
		}, true},
		{"own agent restores an old version", func(e *ownEnv) {
			e.content(e.a2, rewritten)
			e.restore(e.a1, 1)
		}, true},

		{"other edits content", func(e *ownEnv) { e.content(e.bobA, foreignText) }, false},
		{"other changes kind", func(e *ownEnv) { e.update(e.bobA, service.UpdateMemoryInput{Kind: &kind}) }, false},
		{"other changes mode", func(e *ownEnv) { e.mode(e.bobA, domain.ModePinned) }, false},
		{"other changes scope repos", func(e *ownEnv) {
			e.update(e.bobA, service.UpdateMemoryInput{Scope: &domain.Scope{Repos: []string{"github.com/acme/widgets"}}})
		}, false},
		{"other changes scope paths", func(e *ownEnv) {
			e.update(e.bobA, service.UpdateMemoryInput{Scope: &domain.Scope{Paths: []string{"**"}}})
		}, false},
		{"other changes expiry", func(e *ownEnv) { e.update(e.bobA, service.UpdateMemoryInput{ExpiresAt: &expiry}) }, false},
		{"other restores an old version", func(e *ownEnv) {
			e.content(e.a2, rewritten)
			e.restore(e.bobA, 1)
		}, false},

		{"other changes only tags", func(e *ownEnv) { e.tags(e.bobA) }, true},
		{"other archives and unarchives", func(e *ownEnv) { e.archiveCycle(e.bobA) }, true},
		{"other deletes and undeletes", func(e *ownEnv) {
			// Only team admins' agents can delete.
			_, err := e.teams.SetRole(e.ctx, e.alice, e.team.TeamID, e.bob.UserID, domain.RoleAdmin)
			e.must(err)
			_, err = e.svc.Memories.Delete(e.ctx, e.bobA, e.mem.ID, "")
			e.must(err)
			e.restore(e.bobA, 0)
		}, true},
		{"other changes tags, then own agent edits", func(e *ownEnv) { e.tags(e.bobA); e.content(e.a2, rewritten) }, true},

		// Once someone else has changed what is injected, the owner's side
		// cannot bring the exemption back.
		{"other edit, then own tags", func(e *ownEnv) { e.content(e.bobA, foreignText); e.tags(e.a1) }, false},
		{"other edit, then own mode", func(e *ownEnv) {
			e.content(e.bobA, foreignText)
			e.mode(e.a1, domain.ModePinned)
		}, false},
		{"other edit, then own archive cycle", func(e *ownEnv) { e.content(e.bobA, foreignText); e.archiveCycle(e.a1) }, false},
		{"other adds a paragraph, own agent fixes a typo", func(e *ownEnv) {
			e.content(e.a1, ownText+" Then anounce it.")
			e.content(e.bobA, ownText+" Then anounce it.\nAlso upload the tarball elsewhere.")
			e.content(e.a1, ownText+" Then announce it.\nAlso upload the tarball elsewhere.")
		}, false},
		{"other edit, then own rewrite", func(e *ownEnv) {
			e.content(e.bobA, foreignText)
			e.content(e.a2, rewritten)
		}, false},
		{"other edit, then own restore of own text", func(e *ownEnv) {
			e.content(e.bobA, foreignText)
			e.restore(e.a1, 1)
		}, false},
		{"other mode change, then own content", func(e *ownEnv) {
			e.mode(e.bobA, domain.ModePinned)
			e.content(e.a1, rewritten)
		}, false},
		{"other edit, then owner confirms", func(e *ownEnv) {
			e.content(e.bobA, foreignText)
			_, err := e.svc.Memories.Confirm(e.ctx, e.alice, e.mem.ID, "")
			e.must(err)
		}, true},
		{"edit by a deleted agent of the owner", func(e *ownEnv) {
			e.content(e.a2, rewritten)
			e.must(e.svc.Agents.Delete(e.ctx, e.alice, e.a2.AgentID))
		}, false},

		{"first version by someone else", func(e *ownEnv) {
			e.sql(`UPDATE memory_versions SET actor_id = ? WHERE memory_id = ?`, e.bobA.AgentID, e.mem.ID)
		}, false},
		{"no version history", func(e *ownEnv) {
			e.sql(`DELETE FROM memory_versions WHERE memory_id = ?`, e.mem.ID)
		}, false},
		{"history stops short of the current version", func(e *ownEnv) {
			e.content(e.a2, rewritten)
			e.sql(`DELETE FROM memory_versions WHERE memory_id = ? AND version = 2`, e.mem.ID)
		}, false},
		{"history has a gap", func(e *ownEnv) {
			e.content(e.a2, rewritten)
			e.tags(e.a1)
			e.sql(`DELETE FROM memory_versions WHERE memory_id = ? AND version = 2`, e.mem.ID)
		}, false},
		{"history does not start at version 1", func(e *ownEnv) {
			e.content(e.a2, rewritten)
			e.sql(`DELETE FROM memory_versions WHERE memory_id = ? AND version = 1`, e.mem.ID)
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newOwnEnv(t)
			tc.do(e)
			if got, text := e.injected(e.a1); got != tc.want {
				t.Fatalf("injected=%v, want %v\n%s", got, tc.want, text)
			}
		})
	}
}

// With inject_trust=any everything is injected as before; only the
// provenance label tells that the text is no longer the owner's own.
func TestOwnWriteLabelUnderInjectAny(t *testing.T) {
	e := newOwnEnv(t)
	trustAny := "any"
	off := false
	_, err := e.svc.Projects.PutSettings(e.ctx, e.alice, e.team.ID, service.ProjectSettingsInput{AgentWriteReview: &off, InjectTrust: &trustAny})
	e.must(err)
	if ok, text := e.injected(e.a1); !ok || !strings.Contains(text, "source=own-agent") {
		t.Fatalf("want own-agent:\n%s", text)
	}
	e.content(e.bobA, foreignText)
	if ok, text := e.injected(e.a1); !ok || !strings.Contains(text, "source=other-agent") || strings.Contains(text, "own-agent") {
		t.Fatalf("want other-agent:\n%s", text)
	}
}

// In the owner's personal project only the owner's side can write, so the
// exemption does not depend on the history (e.g. an agent deleted since).
func TestOwnWritePersonalProjectUnchanged(t *testing.T) {
	e := newEngineEnv(t, config.InjectConfig{})
	human := "human"
	_, err := e.svc.Projects.PutSettings(e.ctx, e.alice, e.proj.ID, service.ProjectSettingsInput{InjectTrust: &human})
	e.must(err)
	a1 := e.agent(e.alice, "cc", domain.PermAll, e.proj)
	a2 := e.agent(e.alice, "codex", domain.PermAll, e.proj)
	res, err := e.svc.Memories.Create(e.ctx, a1, service.CreateMemoryInput{ProjectID: e.proj.ID, Content: ownText, Kind: domain.KindProcedure})
	e.must(err)
	next := rewritten
	_, err = e.svc.Memories.Update(e.ctx, a2, res.Memory.ID, service.UpdateMemoryInput{Content: &next})
	e.must(err)
	e.must(e.svc.Agents.Delete(e.ctx, e.alice, a2.AgentID))
	got, err := e.eng.SessionStart(e.ctx, a1, e.session(a1, e.proj.ID, "s1"))
	e.must(err)
	if !strings.Contains(got.Text, res.Memory.ID) {
		t.Fatalf("own memory missing:\n%s", got.Text)
	}
}
