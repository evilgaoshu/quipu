package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

type env struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	svc   *Services
	alice *domain.Principal // admin, owns "personal"
	proj  *domain.Project
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "q.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc := New(st, authz.New(st), slog.New(slog.DiscardHandler))
	res, err := svc.Users.Bootstrap(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, ctx: ctx, st: st, svc: svc, alice: PrincipalFor(res.User), proj: res.Project}
}

func (e *env) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

// agent creates an agent for owner with perms on projects and returns its
// principal as produced by authenticating a real key.
func (e *env) agent(owner *domain.Principal, name string, perms domain.Perm, projects ...*domain.Project) *domain.Principal {
	e.t.Helper()
	a, err := e.svc.Agents.Create(e.ctx, owner, CreateAgentInput{Name: name})
	e.must(err)
	for _, p := range projects {
		_, err := e.svc.Grants.Put(e.ctx, owner, a.ID, p.ID, perms)
		e.must(err)
	}
	_, key, err := e.svc.Agents.CreateKey(e.ctx, owner, a.ID, CreateKeyInput{})
	e.must(err)
	p, err := e.svc.Agents.Authenticate(e.ctx, key)
	e.must(err)
	return p
}

func (e *env) user(name string) *domain.Principal {
	e.t.Helper()
	u, err := e.svc.Users.Create(e.ctx, domain.SystemPrincipal(), CreateUserInput{Username: name})
	e.must(err)
	return PrincipalFor(u)
}

func (e *env) create(p *domain.Principal, content string) *domain.Memory {
	e.t.Helper()
	res, err := e.svc.Memories.Create(e.ctx, p, CreateMemoryInput{ProjectID: e.proj.ID, Content: content, Kind: domain.KindFact})
	e.must(err)
	return res.Memory
}

func ptr[T any](v T) *T { return &v }

func TestBootstrapIdempotent(t *testing.T) {
	e := newEnv(t)
	res, err := e.svc.Users.Bootstrap(e.ctx, "someone-else")
	e.must(err)
	if res.CreatedUser || res.CreatedProject || res.User.ID != e.alice.UserID || res.Project.ID != e.proj.ID {
		t.Errorf("second bootstrap should reuse: %+v", res)
	}
	if !res.User.IsAdmin || e.proj.Kind != domain.ProjectPersonal || e.proj.Name != DefaultProjectName {
		t.Errorf("unexpected bootstrap state: %+v %+v", res.User, e.proj)
	}
}

func TestMemoryLifecycleAndVersions(t *testing.T) {
	e := newEnv(t)
	m := e.create(e.alice, "  Run heavy builds on the remote machine  ")
	if m.Content != "Run heavy builds on the remote machine" || m.Version != 1 || m.Trust != domain.TrustHuman || m.Status != domain.StatusActive {
		t.Fatalf("created: %+v", m)
	}

	res, err := e.svc.Memories.Update(e.ctx, e.alice, m.ID, UpdateMemoryInput{Content: ptr("Run builds on de"), Mode: ptr(domain.ModePinned), Reason: "shorter"})
	e.must(err)
	if res.Queued() || res.Memory.Version != 2 || res.Memory.Mode != domain.ModePinned {
		t.Fatalf("update: %+v", res)
	}
	_, err = e.svc.Memories.Update(e.ctx, e.alice, m.ID, UpdateMemoryInput{Content: ptr("x"), ExpectedVersion: 1})
	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("stale expected_version: %v", err)
	}
	if _, err := e.svc.Memories.Update(e.ctx, e.alice, m.ID, UpdateMemoryInput{}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("empty update: %v", err)
	}

	res, err = e.svc.Memories.Archive(e.ctx, e.alice, m.ID, "obsolete")
	e.must(err)
	if res.Memory.Status != domain.StatusArchived || res.Memory.Version != 3 {
		t.Fatalf("archive: %+v", res.Memory)
	}
	res, err = e.svc.Memories.Delete(e.ctx, e.alice, m.ID, "cleanup")
	e.must(err)
	if res.Memory.Status != domain.StatusDeleted || res.Memory.DeletedAt == nil || res.Memory.Version != 4 {
		t.Fatalf("delete: %+v", res.Memory)
	}
	if _, err := e.svc.Memories.Update(e.ctx, e.alice, m.ID, UpdateMemoryInput{Content: ptr("y")}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("update of deleted memory: %v", err)
	}

	// Undelete restores the latest non-deleted version (archived).
	res, err = e.svc.Memories.Restore(e.ctx, e.alice, m.ID, 0, "oops")
	e.must(err)
	if res.Memory.Status != domain.StatusArchived || res.Memory.DeletedAt != nil || res.Memory.Version != 5 {
		t.Fatalf("undelete: %+v", res.Memory)
	}
	// Restore version 1: original content, mode and active status.
	res, err = e.svc.Memories.Restore(e.ctx, e.alice, m.ID, 1, "back to original")
	e.must(err)
	if res.Memory.Content != "Run heavy builds on the remote machine" || res.Memory.Mode != domain.ModeAuto ||
		res.Memory.Status != domain.StatusActive || res.Memory.Version != 6 {
		t.Fatalf("restore v1: %+v", res.Memory)
	}

	vs, err := e.svc.Memories.Versions(e.ctx, e.alice, m.ID)
	e.must(err)
	var ops []string
	for i, v := range vs {
		if v.Version != i+1 {
			t.Errorf("version %d has number %d", i+1, v.Version)
		}
		if v.Snapshot.Version != v.Version {
			t.Errorf("snapshot of v%d records version %d", v.Version, v.Snapshot.Version)
		}
		ops = append(ops, string(v.Op))
	}
	if got := strings.Join(ops, ","); got != "create,update,archive,delete,restore,restore" {
		t.Errorf("ops = %s", got)
	}
	if vs[1].Reason != "shorter" || vs[1].Actor.ID != e.alice.UserID || vs[1].Snapshot.Content != "Run builds on de" {
		t.Errorf("version 2: %+v", vs[1])
	}
	if _, err := e.svc.Memories.Restore(e.ctx, e.alice, m.ID, 99, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("restore missing version: %v", err)
	}
}

func TestMemoryValidation(t *testing.T) {
	e := newEnv(t)
	cases := []CreateMemoryInput{
		{ProjectID: e.proj.ID, Content: "", Kind: domain.KindFact},
		{ProjectID: e.proj.ID, Content: strings.Repeat("x", domain.MemoryHardLimit+1), Kind: domain.KindFact},
		{ProjectID: e.proj.ID, Content: "ok", Kind: "opinion"},
		{ProjectID: e.proj.ID, Content: "ok", Kind: domain.KindFact, Mode: "sometimes"},
	}
	for i, in := range cases {
		if _, err := e.svc.Memories.Create(e.ctx, e.alice, in); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("case %d: %v", i, err)
		}
	}
	if _, err := e.svc.Memories.Create(e.ctx, e.alice, CreateMemoryInput{ProjectID: "nope", Content: "x", Kind: domain.KindFact}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing project: %v", err)
	}
	if _, err := e.svc.Memories.Create(e.ctx, nil, CreateMemoryInput{}); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("nil principal: %v", err)
	}
}

func TestAgentWritesAreAgentTrustWithProvenance(t *testing.T) {
	e := newEnv(t)
	ag := e.agent(e.alice, "cc", domain.PermRead|domain.PermWrite|domain.PermUpdate, e.proj)
	res, err := e.svc.Memories.Create(e.ctx, ag, CreateMemoryInput{
		ProjectID: e.proj.ID, Content: "Use pnpm", Kind: domain.KindPreference,
		Source: domain.Source{AgentID: "spoofed", Harness: "claude-code", Repo: "git@github.com:o/r.git", Branch: "main", Excerpt: "user: use pnpm"},
		Scope:  domain.Scope{Tags: []string{" JS ", "js"}},
	})
	e.must(err)
	m := res.Memory
	if m.Trust != domain.TrustAgent || m.Source.AgentID != ag.AgentID || m.CreatedBy.Type != domain.ActorAgent {
		t.Errorf("trust/provenance: %+v", m)
	}
	if m.Source.Repo != "github.com/o/r" || m.Source.Branch != "main" || m.Source.Excerpt != "user: use pnpm" {
		t.Errorf("source: %+v", m.Source)
	}
	if strings.Join(m.Scope.Tags, ",") != "js" {
		t.Errorf("scope tags not normalised: %v", m.Scope.Tags)
	}

	// The agent may edit its own (agent-trust) memory directly.
	up, err := e.svc.Memories.Update(e.ctx, ag, m.ID, UpdateMemoryInput{Content: ptr("Use pnpm 9")})
	e.must(err)
	if up.Queued() || up.Memory.Trust != domain.TrustAgent || up.Memory.Version != 2 {
		t.Errorf("agent edit of agent memory: %+v", up)
	}
	// A human edit confirms it.
	up, err = e.svc.Memories.Update(e.ctx, e.alice, m.ID, UpdateMemoryInput{Kind: ptr(domain.KindDecision)})
	e.must(err)
	if up.Memory.Trust != domain.TrustHuman {
		t.Errorf("human edit should set trust=human: %+v", up.Memory)
	}
}

func TestAgentCannotOverwriteHumanMemory(t *testing.T) {
	e := newEnv(t)
	ag := e.agent(e.alice, "cc", domain.PermAll, e.proj)
	m := e.create(e.alice, "Commit messages are written in Chinese")

	check := func(name string, res *MutationResult, err error, op string) {
		t.Helper()
		e.must(err)
		if !res.Queued() || res.Review.Op != op || res.Review.Status != domain.ReviewPending || res.Review.BaseVersion != 1 {
			t.Errorf("%s: expected queued review, got %+v", name, res)
		}
		cur, err := e.svc.Memories.Get(e.ctx, e.alice, m.ID)
		e.must(err)
		if cur.Version != 1 || cur.Content != m.Content || cur.Status != domain.StatusActive {
			t.Errorf("%s: memory changed: %+v", name, cur)
		}
		stored, err := e.st.GetReview(e.ctx, res.Review.ID)
		e.must(err)
		if stored.Proposer.ID != ag.AgentID || stored.MemoryID != m.ID {
			t.Errorf("%s: stored review: %+v", name, stored)
		}
	}
	res, err := e.svc.Memories.Update(e.ctx, ag, m.ID, UpdateMemoryInput{Content: ptr("Commit messages in English"), Reason: "repo is public"})
	check("update", res, err, "update")
	var proposed map[string]any
	e.must(json.Unmarshal(res.Review.Proposed, &proposed))
	if proposed["content"] != "Commit messages in English" {
		t.Errorf("proposed: %v", proposed)
	}
	res, err = e.svc.Memories.Archive(e.ctx, ag, m.ID, "")
	check("archive", res, err, "archive")
	res, err = e.svc.Memories.Delete(e.ctx, ag, m.ID, "")
	check("delete", res, err, "delete")
	res, err = e.svc.Memories.Restore(e.ctx, ag, m.ID, 1, "")
	check("restore", res, err, "restore")
}

func TestReviewPolicies(t *testing.T) {
	e := newEnv(t)
	on := true
	_, err := e.svc.Projects.Update(e.ctx, e.alice, e.proj.ID, UpdateProjectInput{Settings: &domain.ProjectSettings{AgentWriteReview: &on}})
	e.must(err)
	ag := e.agent(e.alice, "cc", domain.PermRead|domain.PermWrite, e.proj)
	res, err := e.svc.Memories.Create(e.ctx, ag, CreateMemoryInput{ProjectID: e.proj.ID, Content: "x is y", Kind: domain.KindFact})
	e.must(err)
	if res.Memory.Status != domain.StatusPending || !res.Queued() || res.Review.Op != "add" {
		t.Errorf("agent_write_review: %+v", res)
	}
	// Users are not subject to agent_write_review.
	m := e.create(e.alice, "human note")
	if m.Status != domain.StatusActive {
		t.Errorf("user write: %+v", m)
	}
	// Auto-captured memories in a personal project are not reviewed by default.
	res, err = e.svc.Memories.Create(e.ctx, domain.SystemPrincipal(), CreateMemoryInput{ProjectID: e.proj.ID, Content: "captured", Kind: domain.KindNote, AutoCaptured: true})
	e.must(err)
	if res.Memory.Status != domain.StatusActive || res.Memory.Trust != domain.TrustAgent {
		t.Errorf("auto capture: %+v", res.Memory)
	}
}

func TestPermissionEnforcement(t *testing.T) {
	e := newEnv(t)
	m := e.create(e.alice, "secret plan")
	reader := e.agent(e.alice, "reader", domain.PermRead|domain.PermInject, e.proj)
	writer := e.agent(e.alice, "writer", domain.PermRead|domain.PermWrite, e.proj)
	nogrant := e.agent(e.alice, "nogrant", domain.PermNone)

	// read-only agent
	if _, err := e.svc.Memories.Get(e.ctx, reader, m.ID); err != nil {
		t.Errorf("reader get: %v", err)
	}
	if _, err := e.svc.Memories.Create(e.ctx, reader, CreateMemoryInput{ProjectID: e.proj.ID, Content: "x", Kind: domain.KindFact}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("reader create: %v", err)
	}
	// writer can create but not update, archive or delete
	if _, err := e.svc.Memories.Create(e.ctx, writer, CreateMemoryInput{ProjectID: e.proj.ID, Content: "x", Kind: domain.KindFact}); err != nil {
		t.Errorf("writer create: %v", err)
	}
	if _, err := e.svc.Memories.Update(e.ctx, writer, m.ID, UpdateMemoryInput{Content: ptr("y")}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("writer update: %v", err)
	}
	if _, err := e.svc.Memories.Archive(e.ctx, writer, m.ID, ""); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("writer archive: %v", err)
	}
	if _, err := e.svc.Memories.Delete(e.ctx, writer, m.ID, ""); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("writer delete: %v", err)
	}
	// agent without a grant cannot even see the project or memory
	if _, err := e.svc.Memories.Get(e.ctx, nogrant, m.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("nogrant get: %v", err)
	}
	if _, err := e.svc.Projects.Get(e.ctx, nogrant, e.proj.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("nogrant project get: %v", err)
	}
	list, err := e.svc.Memories.List(e.ctx, nogrant, ListMemoriesInput{})
	e.must(err)
	if len(list) != 0 {
		t.Errorf("nogrant list: %d memories", len(list))
	}
	if _, err := e.svc.Memories.List(e.ctx, nogrant, ListMemoriesInput{ProjectIDs: []string{e.proj.ID}}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("nogrant explicit list: %v", err)
	}
	// Agents cannot purge; users can.
	if err := e.svc.Memories.Purge(e.ctx, writer, m.ID, ""); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent purge: %v", err)
	}
	e.must(e.svc.Memories.Purge(e.ctx, e.alice, m.ID, "test"))
	if _, err := e.st.GetMemory(e.ctx, m.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("purged memory still present: %v", err)
	}
	if vs, _ := e.st.ListVersions(e.ctx, m.ID); len(vs) != 0 {
		t.Errorf("purge left %d versions", len(vs))
	}
	var auditContent int
	e.must(e.st.DB().QueryRow(`SELECT count(*) FROM audit_log WHERE action = 'memory.purge' AND meta NOT LIKE '%secret plan%'`).Scan(&auditContent))
	if auditContent != 1 {
		t.Errorf("purge should leave one content-free audit entry, got %d", auditContent)
	}
}

func TestDeletedMemoriesHiddenFromAgents(t *testing.T) {
	e := newEnv(t)
	ag := e.agent(e.alice, "cc", domain.PermAll, e.proj)
	res, err := e.svc.Memories.Create(e.ctx, ag, CreateMemoryInput{ProjectID: e.proj.ID, Content: "temp", Kind: domain.KindNote})
	e.must(err)
	_, err = e.svc.Memories.Delete(e.ctx, ag, res.Memory.ID, "")
	e.must(err)
	if _, err := e.svc.Memories.Get(e.ctx, ag, res.Memory.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("agent get deleted: %v", err)
	}
	list, err := e.svc.Memories.List(e.ctx, ag, ListMemoriesInput{Statuses: []domain.MemoryStatus{domain.StatusDeleted}})
	e.must(err)
	if len(list) != 0 {
		t.Errorf("agent listed deleted memories")
	}
	// The user still sees it and the agent can restore it (it has delete).
	if _, err := e.svc.Memories.Get(e.ctx, e.alice, res.Memory.ID); err != nil {
		t.Errorf("user get deleted: %v", err)
	}
	r, err := e.svc.Memories.Restore(e.ctx, ag, res.Memory.ID, 0, "")
	e.must(err)
	if r.Memory.Status != domain.StatusActive {
		t.Errorf("restored: %+v", r.Memory)
	}
}

func TestCrossUserIsolation(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	bobProj, err := e.svc.Projects.Create(e.ctx, bob, CreateProjectInput{Name: "bob-notes"})
	e.must(err)
	bobMem, err := e.svc.Memories.Create(e.ctx, bob, CreateMemoryInput{ProjectID: bobProj.ID, Content: "bob's", Kind: domain.KindNote})
	e.must(err)
	aliceAgent := e.agent(e.alice, "cc", domain.PermAll, e.proj)

	// Alice cannot grant her agent Bob's personal project.
	a, err := e.svc.Agents.Get(e.ctx, e.alice, aliceAgent.AgentID)
	e.must(err)
	if _, err := e.svc.Grants.Put(e.ctx, e.alice, a.ID, bobProj.ID, domain.PermAll); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("grant on other's personal project: %v", err)
	}
	// Bob cannot grant Alice's agent anything (he cannot see it).
	if _, err := e.svc.Grants.Put(e.ctx, bob, a.ID, bobProj.ID, domain.PermAll); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("grant to other's agent: %v", err)
	}
	// Even a grant row inserted behind the service's back confers nothing.
	now := domain.Now()
	e.must(e.st.PutGrant(e.ctx, &domain.Grant{AgentID: a.ID, ProjectID: bobProj.ID, Perms: domain.PermAll, CreatedAt: now, UpdatedAt: now}))
	if _, err := e.svc.Memories.Get(e.ctx, aliceAgent, bobMem.Memory.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("forged grant read: %v", err)
	}
	pl, err := e.svc.Projects.List(e.ctx, aliceAgent)
	e.must(err)
	for _, pa := range pl {
		if pa.Project.ID == bobProj.ID {
			t.Error("forged grant made bob's project accessible")
		}
	}
	// Users cannot read each other's memories, and cannot manage each other's projects.
	if _, err := e.svc.Memories.Get(e.ctx, e.alice, bobMem.Memory.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("alice reads bob: %v", err)
	}
	if _, err := e.svc.Projects.Update(e.ctx, e.alice, bobProj.ID, UpdateProjectInput{Name: ptr("mine")}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("alice manages bob's project: %v", err)
	}
	// Agents cannot create projects or agents.
	if _, err := e.svc.Projects.Create(e.ctx, aliceAgent, CreateProjectInput{Name: "x"}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent creates project: %v", err)
	}
	if _, err := e.svc.Agents.Create(e.ctx, aliceAgent, CreateAgentInput{Name: "x"}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent creates agent: %v", err)
	}
}

func TestTeamMembershipDrivesAccess(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	now := domain.Now()
	team := &domain.Team{ID: domain.NewID(), Name: "backend", CreatedAt: now, UpdatedAt: now}
	e.must(e.st.CreateTeam(e.ctx, team))
	e.must(e.st.PutTeamMember(e.ctx, &domain.TeamMember{TeamID: team.ID, UserID: e.alice.UserID, Role: domain.RoleOwner, CreatedAt: now, UpdatedAt: now}))
	e.must(e.st.PutTeamMember(e.ctx, &domain.TeamMember{TeamID: team.ID, UserID: bob.UserID, Role: domain.RoleMember, CreatedAt: now, UpdatedAt: now}))

	if _, err := e.svc.Projects.Create(e.ctx, bob, CreateProjectInput{Kind: domain.ProjectTeam, TeamID: team.ID, Name: "x"}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member creates team project: %v", err)
	}
	tp, err := e.svc.Projects.Create(e.ctx, e.alice, CreateProjectInput{Kind: domain.ProjectTeam, TeamID: team.ID, Name: "backend-facts",
		Bindings: []BindingInput{{Type: domain.BindingGitRemote, Pattern: "https://github.com/org/backend.git"}}})
	e.must(err)
	if tp.Bindings[0].Pattern != "github.com/org/backend" {
		t.Errorf("binding not normalised: %v", tp.Bindings)
	}
	pol := tp.Settings.Policy(tp.Kind)
	if !pol.AutoCaptureReview || pol.InjectMinTrust != domain.TrustHuman {
		t.Errorf("team defaults: %+v", pol)
	}

	bobAgent := e.agent(bob, "bob-cc", domain.PermAll, tp)
	pa, err := e.svc.Projects.Get(e.ctx, bobAgent, tp.ID)
	e.must(err)
	if want := domain.PermRead | domain.PermInject | domain.PermWrite | domain.PermUpdate; pa.Perms != want {
		t.Errorf("member agent effective = %v, want %v", pa.Perms, want)
	}
	res, err := e.svc.Memories.Create(e.ctx, bobAgent, CreateMemoryInput{ProjectID: tp.ID, Content: "API uses gRPC", Kind: domain.KindFact})
	e.must(err)
	if _, err := e.svc.Memories.Delete(e.ctx, bobAgent, res.Memory.ID, ""); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member agent delete: %v", err)
	}

	// Demote to viewer: write disappears without touching the grant.
	e.must(e.st.PutTeamMember(e.ctx, &domain.TeamMember{TeamID: team.ID, UserID: bob.UserID, Role: domain.RoleViewer, CreatedAt: now, UpdatedAt: domain.Now()}))
	if _, err := e.svc.Memories.Create(e.ctx, bobAgent, CreateMemoryInput{ProjectID: tp.ID, Content: "x", Kind: domain.KindFact}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("viewer agent create: %v", err)
	}
	// Remove from team: all access gone immediately.
	e.must(e.st.RemoveTeamMember(e.ctx, team.ID, bob.UserID))
	if _, err := e.svc.Memories.Get(e.ctx, bobAgent, res.Memory.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("removed member agent get: %v", err)
	}
	gv, err := e.svc.Grants.List(e.ctx, bob, bobAgent.AgentID)
	e.must(err)
	if len(gv) != 1 || gv[0].Perms != domain.PermAll || gv[0].Effective != domain.PermNone {
		t.Errorf("grant view after removal: %+v", gv)
	}

	// Archived project: read only.
	_, err = e.svc.Projects.Archive(e.ctx, e.alice, tp.ID, true)
	e.must(err)
	aliceAgent := e.agent(e.alice, "alice-cc", domain.PermAll, tp)
	pa, err = e.svc.Projects.Get(e.ctx, aliceAgent, tp.ID)
	e.must(err)
	if pa.Perms != domain.PermRead {
		t.Errorf("archived project perms = %v", pa.Perms)
	}
}

func TestAPIKeys(t *testing.T) {
	e := newEnv(t)
	a, err := e.svc.Agents.Create(e.ctx, e.alice, CreateAgentInput{Name: "laptop", Harness: "claude-code"})
	e.must(err)
	k, key, err := e.svc.Agents.CreateKey(e.ctx, e.alice, a.ID, CreateKeyInput{Name: "default"})
	e.must(err)
	if !strings.HasPrefix(key, "qp_") || len(key) != 3+keyBodyLen || k.Prefix != key[:keyDisplayChars] {
		t.Fatalf("key format: %q prefix %q", key, k.Prefix)
	}
	// Only the hash is stored.
	var hash string
	e.must(e.st.DB().QueryRow(`SELECT key_hash FROM api_keys WHERE id = ?`, k.ID).Scan(&hash))
	if hash != HashKey(key) || len(hash) != 64 {
		t.Errorf("stored hash = %q", hash)
	}
	var leaks int
	e.must(e.st.DB().QueryRow(`SELECT count(*) FROM api_keys WHERE key_hash = ? OR prefix = ? OR name = ?`, key, key, key).Scan(&leaks))
	if leaks != 0 {
		t.Error("plaintext key stored")
	}
	var auditLeak int
	e.must(e.st.DB().QueryRow(`SELECT count(*) FROM audit_log WHERE meta LIKE ?`, "%"+key+"%").Scan(&auditLeak))
	if auditLeak != 0 {
		t.Error("plaintext key in audit log")
	}

	p, err := e.svc.Agents.Authenticate(e.ctx, key)
	e.must(err)
	if p.Type != domain.ActorAgent || p.AgentID != a.ID || p.UserID != e.alice.UserID || p.KeyID != k.ID || p.AgentName != "laptop" {
		t.Errorf("principal: %+v", p)
	}
	keys, err := e.svc.Agents.ListKeys(e.ctx, e.alice, a.ID)
	e.must(err)
	if len(keys) != 1 || keys[0].LastUsedAt == nil {
		t.Errorf("last_used_at not recorded: %+v", keys)
	}

	for _, bad := range []string{"", "Bearer x", "qp_", "qp_" + strings.Repeat("A", keyBodyLen), key + "x", strings.Repeat("q", 200)} {
		if _, err := e.svc.Agents.Authenticate(e.ctx, bad); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Errorf("bad key %q: %v", bad, err)
		}
	}

	// Expired keys.
	future := domain.Now().Add(time.Hour)
	k2, key2, err := e.svc.Agents.CreateKey(e.ctx, e.alice, a.ID, CreateKeyInput{ExpiresAt: &future})
	e.must(err)
	_, err = e.st.DB().Exec(`UPDATE api_keys SET expires_at = ? WHERE id = ?`, store.FormatTime(domain.Now().Add(-time.Minute)), k2.ID)
	e.must(err)
	if _, err := e.svc.Agents.Authenticate(e.ctx, key2); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("expired key: %v", err)
	}
	if _, _, err := e.svc.Agents.CreateKey(e.ctx, e.alice, a.ID, CreateKeyInput{ExpiresAt: ptr(domain.Now().Add(-time.Hour))}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("past expiry: %v", err)
	}

	// Disabled agent.
	_, err = e.svc.Agents.SetDisabled(e.ctx, e.alice, a.ID, true)
	e.must(err)
	if _, err := e.svc.Agents.Authenticate(e.ctx, key); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("disabled agent: %v", err)
	}
	_, err = e.svc.Agents.SetDisabled(e.ctx, e.alice, a.ID, false)
	e.must(err)

	// Agents cannot manage keys, not even their own.
	if err := e.svc.Agents.RevokeKey(e.ctx, p, k.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent revoking its key: %v", err)
	}
	if _, err := e.svc.Agents.ListKeys(e.ctx, p, a.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent listing keys: %v", err)
	}
	// Revocation is immediate.
	e.must(e.svc.Agents.RevokeKey(e.ctx, e.alice, k.ID))
	if _, err := e.svc.Agents.Authenticate(e.ctx, key); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("revoked key: %v", err)
	}

	// Other users cannot see or use the agent.
	bob := e.user("bob")
	if _, err := e.svc.Agents.Get(e.ctx, bob, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("bob sees alice's agent: %v", err)
	}
	if _, _, err := e.svc.Agents.CreateKey(e.ctx, bob, a.ID, CreateKeyInput{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("bob creates key for alice's agent: %v", err)
	}
	if _, err := e.svc.Agents.Create(e.ctx, e.alice, CreateAgentInput{Name: "laptop"}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate agent name: %v", err)
	}
}

func TestKeysAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		k, err := GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		if seen[k] || len(k) != 3+keyBodyLen {
			t.Fatalf("bad or duplicate key %q", k)
		}
		seen[k] = true
	}
}

func TestMemoryHooksRunInTransaction(t *testing.T) {
	e := newEnv(t)
	var ops []string
	e.svc.Memories.AddHook(func(ctx context.Context, q *store.Q, ev MemoryEvent) error {
		ops = append(ops, string(ev.Op))
		if ev.Memory.Content == "reject me" {
			return errors.New("hook says no")
		}
		return nil
	})
	m := e.create(e.alice, "hooked")
	_, err := e.svc.Memories.Update(e.ctx, e.alice, m.ID, UpdateMemoryInput{Content: ptr("reject me")})
	if err == nil {
		t.Fatal("hook error should abort the update")
	}
	cur, err := e.svc.Memories.Get(e.ctx, e.alice, m.ID)
	e.must(err)
	if cur.Content != "hooked" || cur.Version != 1 {
		t.Errorf("aborted update was applied: %+v", cur)
	}
	if vs, _ := e.st.ListVersions(e.ctx, m.ID); len(vs) != 1 {
		t.Errorf("aborted update left a version: %d", len(vs))
	}
	if strings.Join(ops, ",") != "create,update" {
		t.Errorf("ops = %v", ops)
	}
}

func TestProjectFindAndBindings(t *testing.T) {
	e := newEnv(t)
	pa, err := e.svc.Projects.Find(e.ctx, e.alice, "PERSONAL")
	e.must(err)
	if pa.Project.ID != e.proj.ID || pa.Perms != domain.PermValid {
		t.Errorf("find: %+v", pa)
	}
	b, err := e.svc.Projects.AddBinding(e.ctx, e.alice, e.proj.ID, BindingInput{Type: domain.BindingGitRemote, Pattern: "git@github.com:evilgaoshu/quipu.git"})
	e.must(err)
	if b.Pattern != "github.com/evilgaoshu/quipu" {
		t.Errorf("pattern = %q", b.Pattern)
	}
	if _, err := e.svc.Projects.AddBinding(e.ctx, e.alice, e.proj.ID, BindingInput{Type: "url", Pattern: "x"}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("bad binding type: %v", err)
	}
	if _, err := e.svc.Projects.AddBinding(e.ctx, e.alice, e.proj.ID, BindingInput{Type: domain.BindingGitRemote, Pattern: "https://github.com/evilgaoshu/quipu"}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate binding: %v", err)
	}
	e.must(e.svc.Projects.RemoveBinding(e.ctx, e.alice, e.proj.ID, b.ID))
	if _, err := e.svc.Projects.Find(e.ctx, e.alice, "nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("find missing: %v", err)
	}
}
