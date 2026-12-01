package memories_test

import (
	"fmt"
	"net/url"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

type page struct {
	Items      []domain.Memory `json:"items"`
	NextCursor string          `json:"next_cursor"`
}

type queued struct {
	Memory domain.Memory `json:"memory"`
	Review domain.Review `json:"review"`
}

func TestCreateGetList(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	base := "/v1/projects/" + e.Project.ID + "/memories"

	var m domain.Memory
	c.Do("POST", base, map[string]any{"content": "Builds run on the remote machine de", "kind": "procedure", "mode": "pinned",
		"scope": map[string]any{"tags": []string{"Build"}}, "source": map[string]string{"repo": "git@github.com:o/r.git"}}).Want(201).JSON(&m)
	if m.Trust != domain.TrustHuman || m.Mode != domain.ModePinned || m.Version != 1 || m.Source.Repo != "github.com/o/r" ||
		len(m.Scope.Tags) != 1 || m.Scope.Tags[0] != "build" || m.CreatedBy.Type != domain.ActorUser {
		t.Errorf("created = %+v", m)
	}
	c.Do("GET", "/v1/memories/"+m.ID, nil).Want(200)
	c.Do("POST", base, map[string]any{"content": "x", "kind": "rumour"}).WantError(400, api.CodeInvalidArgument)
	c.Do("POST", base, map[string]any{"content": "   ", "kind": "fact"}).WantError(400, api.CodeInvalidArgument)
	c.Do("POST", base, map[string]any{"content": "x", "kind": "fact", "trust": "human"}).WantError(400, api.CodeInvalidJSON)

	// Agent writes are trust=agent and carry the agent as source.
	agentID, key := e.Agent(e.Alice, "laptop", domain.PermRead|domain.PermWrite, e.Project)
	var am domain.Memory
	e.Bearer(key).Do("POST", base, map[string]any{"content": "Agents prefer small commits", "kind": "preference"}).Want(201).JSON(&am)
	if am.Trust != domain.TrustAgent || am.Source.AgentID != agentID || am.CreatedBy.Type != domain.ActorAgent {
		t.Errorf("agent memory = %+v", am)
	}

	for i := 0; i < 5; i++ {
		c.Do("POST", base, map[string]any{"content": fmt.Sprintf("note number %d about sqlite", i), "kind": "note"}).Want(201)
	}

	// Pagination with an opaque cursor, newest first, no duplicates.
	seen := map[string]bool{}
	cursor, pages := "", 0
	for {
		var p page
		c.Do("GET", base+"?limit=3&cursor="+url.QueryEscape(cursor), nil).Want(200).JSON(&p)
		pages++
		for _, it := range p.Items {
			if seen[it.ID] {
				t.Fatalf("duplicate %s across pages", it.ID)
			}
			seen[it.ID] = true
		}
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
	}
	if len(seen) != 7 || pages != 3 {
		t.Errorf("paged %d memories in %d pages", len(seen), pages)
	}
	c.Do("GET", base+"?cursor=garbage!", nil).WantError(400, api.CodeInvalidArgument)
	c.Do("GET", base+"?limit=-1", nil).WantError(400, api.CodeInvalidArgument)

	// Filters.
	var p page
	c.Do("GET", base+"?kind=note", nil).Want(200).JSON(&p)
	if len(p.Items) != 5 {
		t.Errorf("kind=note: %d", len(p.Items))
	}
	c.Do("GET", base+"?kind=procedure,preference", nil).Want(200).JSON(&p)
	if len(p.Items) != 2 {
		t.Errorf("kind=procedure,preference: %d", len(p.Items))
	}
	c.Do("GET", base+"?trust=agent", nil).Want(200).JSON(&p)
	if len(p.Items) != 1 || p.Items[0].ID != am.ID {
		t.Errorf("trust=agent: %+v", p.Items)
	}
	c.Do("GET", base+"?mode=pinned", nil).Want(200).JSON(&p)
	if len(p.Items) != 1 || p.Items[0].ID != m.ID {
		t.Errorf("mode=pinned: %+v", p.Items)
	}
	c.Do("GET", base+"?q=remote+machine", nil).Want(200).JSON(&p)
	if len(p.Items) != 1 || p.Items[0].ID != m.ID {
		t.Errorf("q: %+v", p.Items)
	}
	c.Do("GET", base+"?q=nothing-matches-this", nil).Want(200).JSON(&p)
	if len(p.Items) != 0 {
		t.Errorf("q no match: %+v", p.Items)
	}
	c.Do("GET", base+"?status=bogus", nil).WantError(400, api.CodeInvalidArgument)
	c.Do("GET", base+"?kind=bogus", nil).WantError(400, api.CodeInvalidArgument)
}

func TestUpdateVersionsRestore(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	var m domain.Memory
	c.Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]any{"content": "Go 1.24", "kind": "fact"}).Want(201).JSON(&m)

	c.Do("PATCH", "/v1/memories/"+m.ID, map[string]any{"content": "Go 1.25", "reason": "upgrade", "expected_version": 1}).Want(200).JSON(&m)
	if m.Version != 2 || m.Content != "Go 1.25" {
		t.Fatalf("update = %+v", m)
	}
	// Optimistic concurrency.
	c.Do("PATCH", "/v1/memories/"+m.ID, map[string]any{"content": "Go 1.26", "expected_version": 1}).WantError(409, api.CodeConflict)
	c.Do("PATCH", "/v1/memories/"+m.ID, map[string]any{}).WantError(400, api.CodeInvalidArgument)
	c.Do("PATCH", "/v1/memories/"+m.ID, map[string]any{"mode": "sometimes"}).WantError(400, api.CodeInvalidArgument)

	var vs struct {
		Items []domain.MemoryVersion `json:"items"`
	}
	c.Do("GET", "/v1/memories/"+m.ID+"/versions", nil).Want(200).JSON(&vs)
	if len(vs.Items) != 2 || vs.Items[0].Version != 2 || vs.Items[0].Reason != "upgrade" || vs.Items[1].Snapshot.Content != "Go 1.24" {
		t.Fatalf("versions = %+v", vs)
	}

	c.Do("POST", "/v1/memories/"+m.ID+"/restore", map[string]any{"version": 1, "reason": "rollback"}).Want(200).JSON(&m)
	if m.Version != 3 || m.Content != "Go 1.24" {
		t.Errorf("restore = %+v", m)
	}
	c.Do("POST", "/v1/memories/"+m.ID+"/restore", map[string]any{"version": 99}).WantError(404, api.CodeNotFound)

	c.Do("POST", "/v1/memories/"+m.ID+"/archive", map[string]any{"reason": "obsolete"}).Want(200).JSON(&m)
	if m.Status != domain.StatusArchived {
		t.Errorf("archive = %+v", m)
	}
	c.Do("POST", "/v1/memories/"+m.ID+"/archive", nil).WantError(409, api.CodeConflict)
	var p page
	c.Do("GET", "/v1/projects/"+e.Project.ID+"/memories", nil).Want(200).JSON(&p)
	if len(p.Items) != 0 {
		t.Errorf("archived listed by default")
	}
	c.Do("GET", "/v1/projects/"+e.Project.ID+"/memories?status=archived", nil).Want(200).JSON(&p)
	if len(p.Items) != 1 {
		t.Errorf("status=archived: %d", len(p.Items))
	}

	// Soft delete and undelete (version 0).
	c.Do("POST", "/v1/memories/"+m.ID+"/delete", map[string]any{"reason": "mistake"}).Want(200).JSON(&m)
	if m.Status != domain.StatusDeleted || m.DeletedAt == nil {
		t.Errorf("delete = %+v", m)
	}
	var undeleted domain.Memory
	c.Do("POST", "/v1/memories/"+m.ID+"/restore", map[string]any{"version": 0}).Want(200).JSON(&undeleted)
	if undeleted.Status != domain.StatusArchived || undeleted.DeletedAt != nil {
		t.Errorf("undelete = %+v", undeleted)
	}

	// Hard delete removes everything.
	c.Do("DELETE", "/v1/memories/"+m.ID+"?reason=cleanup", nil).Want(204)
	c.Do("GET", "/v1/memories/"+m.ID, nil).WantError(404, api.CodeNotFound)
	c.Do("GET", "/v1/memories/"+m.ID+"/versions", nil).WantError(404, api.CodeNotFound)
}

func TestTrustRulesAndConfirm(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	_, key := e.Agent(e.Alice, "laptop", domain.PermAll, e.Project)
	ag := e.Bearer(key)

	var human domain.Memory
	c.Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]any{"content": "Use tabs", "kind": "preference"}).Want(201).JSON(&human)

	// An agent editing a human memory goes to review: 202, memory unchanged.
	var q queued
	ag.Do("PATCH", "/v1/memories/"+human.ID, map[string]any{"content": "Use spaces", "reason": "style guide changed"}).Want(202).JSON(&q)
	if q.Review.ID == "" || q.Review.Op != "update" || q.Memory.Content != "Use tabs" || q.Memory.Version != 1 {
		t.Errorf("queued = %+v", q)
	}
	ag.Do("POST", "/v1/memories/"+human.ID+"/archive", map[string]any{"reason": "obsolete"}).Want(202)
	var cur domain.Memory
	c.Do("GET", "/v1/memories/"+human.ID, nil).Want(200).JSON(&cur)
	if cur.Content != "Use tabs" || cur.Status != domain.StatusActive {
		t.Errorf("human memory changed: %+v", cur)
	}

	// An agent's own memory is edited directly; a user confirming it makes it human.
	var am domain.Memory
	ag.Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]any{"content": "CI uses GitHub Actions", "kind": "fact"}).Want(201).JSON(&am)
	ag.Do("PATCH", "/v1/memories/"+am.ID, map[string]any{"content": "CI uses GitHub Actions on ubuntu-latest", "reason": "detail"}).Want(200).JSON(&am)
	if am.Version != 2 || am.Trust != domain.TrustAgent {
		t.Errorf("agent edit = %+v", am)
	}
	ag.Do("POST", "/v1/memories/"+am.ID+"/confirm", nil).WantError(403, api.CodeForbidden)
	c.Do("POST", "/v1/memories/"+am.ID+"/confirm", map[string]string{"reason": "checked"}).Want(200).JSON(&am)
	if am.Trust != domain.TrustHuman || am.Version != 3 {
		t.Errorf("confirm = %+v", am)
	}
	c.Do("POST", "/v1/memories/"+am.ID+"/confirm", nil).Want(200).JSON(&am)
	if am.Version != 3 {
		t.Errorf("second confirm should be a no-op: %+v", am)
	}
	ag.Do("PATCH", "/v1/memories/"+am.ID, map[string]any{"content": "changed again", "reason": "x"}).Want(202)

	// Agents never hard-delete, even with delete permission.
	ag.Do("DELETE", "/v1/memories/"+am.ID, nil).WantError(403, api.CodeForbidden)
	ag.Do("POST", "/v1/memories/"+am.ID+"/delete", map[string]any{"reason": "x"}).Want(202)
}

func TestMemoryPermissions(t *testing.T) {
	e := apitest.New(t)
	bob, bobProj := e.User("bob")
	bobC := e.Login("bob", apitest.Password)
	var bm domain.Memory
	bobC.Do("POST", "/v1/projects/"+bobProj.ID+"/memories", map[string]any{"content": "bob's secret plan", "kind": "note"}).Want(201).JSON(&bm)

	alice := e.Login("alice", apitest.Password)
	alice.Do("GET", "/v1/memories/"+bm.ID, nil).WantError(404, api.CodeNotFound)
	alice.Do("PATCH", "/v1/memories/"+bm.ID, map[string]any{"content": "mine"}).WantError(404, api.CodeNotFound)
	alice.Do("DELETE", "/v1/memories/"+bm.ID, nil).WantError(404, api.CodeNotFound)
	alice.Do("GET", "/v1/projects/"+bobProj.ID+"/memories", nil).WantError(404, api.CodeNotFound)
	alice.Do("POST", "/v1/projects/"+bobProj.ID+"/memories", map[string]any{"content": "x", "kind": "fact"}).WantError(404, api.CodeNotFound)

	// Read-only agent: can read, cannot write or update.
	_, key := e.Agent(bob, "reader", domain.PermRead, bobProj)
	ro := e.Bearer(key)
	ro.Do("GET", "/v1/memories/"+bm.ID, nil).Want(200)
	ro.Do("POST", "/v1/projects/"+bobProj.ID+"/memories", map[string]any{"content": "x", "kind": "fact"}).WantError(403, api.CodeForbidden)
	ro.Do("POST", "/v1/memories/"+bm.ID+"/archive", map[string]any{"reason": "x"}).WantError(403, api.CodeForbidden)
	// Not granted on alice's project at all.
	ro.Do("GET", "/v1/projects/"+e.Project.ID+"/memories", nil).WantError(404, api.CodeNotFound)
	// Unauthenticated.
	e.Anon().Do("GET", "/v1/memories/"+bm.ID, nil).WantError(401, api.CodeUnauthenticated)
}

func TestAgentWriteReviewPolicy(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	c.Do("PUT", "/v1/projects/"+e.Project.ID+"/settings", map[string]any{"agent_write_review": true}).Want(200)
	_, key := e.Agent(e.Alice, "laptop", domain.PermRead|domain.PermWrite, e.Project)
	var q queued
	e.Bearer(key).Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]any{"content": "pending one", "kind": "fact"}).Want(202).JSON(&q)
	if q.Memory.Status != domain.StatusPending || q.Review.Op != "add" {
		t.Errorf("queued add = %+v", q)
	}
}

func TestProvenanceCommitAndAgentHarnessDefault(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	base := "/v1/projects/" + e.Project.ID + "/memories"

	// Commit SHA is normalized to lowercase; invalid commits are rejected.
	var m domain.Memory
	c.Do("POST", base, map[string]any{
		"content": "Commit provenance test",
		"kind":    "fact",
		"source":  map[string]string{"repo": "github.com/o/r", "branch": "main", "commit": "DAED53E1234"},
	}).Want(201).JSON(&m)
	if m.Source.Commit != "daed53e1234" {
		t.Fatalf("commit = %q, want daed53e1234", m.Source.Commit)
	}
	c.Do("POST", base, map[string]any{
		"content": "Bad commit",
		"kind":    "fact",
		"source":  map[string]string{"commit": "not-a-sha!"},
	}).WantError(400, api.CodeInvalidArgument)
	c.Do("POST", base, map[string]any{
		"content": "Too short commit",
		"kind":    "fact",
		"source":  map[string]string{"commit": "abc"},
	}).WantError(400, api.CodeInvalidArgument)

	// Agent write without source.harness inherits agent.harness and returns agent_name.
	ag, err := e.App.Agents.Create(e.Ctx, e.Alice, service.CreateAgentInput{Name: "cursor-dev", Harness: "cursor"})
	e.Must(err)
	_, err = e.App.Grants.Put(e.Ctx, e.Alice, ag.ID, e.Project.ID, domain.PermRead|domain.PermWrite)
	e.Must(err)
	_, key, err := e.App.Agents.CreateKey(e.Ctx, e.Alice, ag.ID, service.CreateKeyInput{Name: "k"})
	e.Must(err)

	var am domain.Memory
	e.Bearer(key).Do("POST", base, map[string]any{
		"content": "Cursor MCP write inherits harness",
		"kind":    "fact",
		"source":  map[string]string{"commit": "abcdef0123456789"},
	}).Want(201).JSON(&am)
	if am.Source.Harness != "cursor" || am.Source.AgentName != "cursor-dev" || am.Source.Commit != "abcdef0123456789" {
		t.Fatalf("agent memory source = %+v", am.Source)
	}
}
