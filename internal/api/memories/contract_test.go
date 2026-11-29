package memories_test

import (
	"testing"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
)

// Issue #33 items handled in the memories module and its neighbours.
func TestContractAdditions(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	base := "/v1/projects/" + e.Project.ID + "/memories"
	var m domain.Memory
	c.Do("POST", base, map[string]any{"content": "sqlite runs in WAL mode", "kind": "fact"}).Want(201).JSON(&m)

	// Unarchive.
	c.Do("POST", "/v1/memories/"+m.ID+"/unarchive", nil).WantError(409, api.CodeConflict)
	c.Do("POST", "/v1/memories/"+m.ID+"/archive", map[string]any{"reason": "old"}).Want(200)
	var un domain.Memory
	c.Do("POST", "/v1/memories/"+m.ID+"/unarchive", map[string]any{"reason": "still true"}).Want(200).JSON(&un)
	if un.Status != domain.StatusActive || un.Version != 3 {
		t.Errorf("unarchived = %+v", un)
	}
	// An agent unarchiving a human memory proposes it.
	_, key := e.Agent(e.Alice, "cc", domain.PermRead|domain.PermUpdate|domain.PermWrite, e.Project)
	ag := e.Bearer(key)
	c.Do("POST", "/v1/memories/"+m.ID+"/archive", nil).Want(200)
	var q queued
	ag.Do("POST", "/v1/memories/"+m.ID+"/unarchive", nil).Want(202).JSON(&q)
	if q.Review.Op != "unarchive" || q.Memory.Status != domain.StatusArchived {
		t.Errorf("agent unarchive = %+v", q)
	}
	var d struct {
		Memory domain.Memory `json:"memory"`
		Review struct {
			DecidedByName string `json:"decided_by_name"`
			ProposerName  string `json:"proposer_name"`
		} `json:"review"`
	}
	c.Do("POST", "/v1/reviews/"+q.Review.ID+"/approve", nil).Want(200).JSON(&d)
	if d.Memory.Status != domain.StatusActive || d.Review.DecidedByName != "alice" || d.Review.ProposerName != "cc" {
		t.Errorf("approved unarchive = %+v", d)
	}

	// Versions carry actor names.
	var vs struct {
		Items []struct {
			Version   int    `json:"version"`
			ActorName string `json:"actor_name"`
		} `json:"items"`
	}
	c.Do("GET", "/v1/memories/"+m.ID+"/versions", nil).Want(200).JSON(&vs)
	if len(vs.Items) == 0 || vs.Items[0].ActorName != "alice" {
		t.Errorf("versions = %+v", vs.Items)
	}

	// Cross-project listing.
	work := struct {
		Project domain.Project `json:"project"`
	}{}
	c.Do("POST", "/v1/projects", map[string]any{"name": "work"}).Want(201).JSON(&work)
	c.Do("POST", "/v1/projects/"+work.Project.ID+"/memories", map[string]any{"content": "work uses postgres", "kind": "fact"}).Want(201)
	var all page
	c.Do("GET", "/v1/memories", nil).Want(200).JSON(&all)
	if len(all.Items) != 2 {
		t.Errorf("all projects: %d", len(all.Items))
	}
	c.Do("GET", "/v1/memories?project_id="+work.Project.ID+"&kind=fact", nil).Want(200).JSON(&all)
	if len(all.Items) != 1 || all.Items[0].ProjectID != work.Project.ID {
		t.Errorf("one project: %+v", all.Items)
	}
	bob, _ := e.User("bob")
	_ = bob
	e.Login("bob", apitest.Password).Do("GET", "/v1/memories?project_id="+work.Project.ID, nil).WantError(404, api.CodeNotFound)

	// Review count.
	var cnt struct {
		Pending   int            `json:"pending"`
		ByProject map[string]int `json:"by_project"`
	}
	ag.Do("PATCH", "/v1/memories/"+m.ID, map[string]any{"content": "x", "reason": "r"}).Want(202)
	ag.Do("POST", "/v1/memories/"+m.ID+"/archive", map[string]any{"reason": "r"}).Want(202)
	c.Do("GET", "/v1/reviews/count", nil).Want(200).JSON(&cnt)
	if cnt.Pending != 2 || cnt.ByProject[e.Project.ID] != 2 {
		t.Errorf("count = %+v", cnt)
	}
	ag.Do("GET", "/v1/reviews/count", nil).WantError(403, api.CodeForbidden)

	// Hard delete: reason in the body (query still accepted).
	var gone domain.Memory
	c.Do("POST", base, map[string]any{"content": "temporary", "kind": "note"}).Want(201).JSON(&gone)
	c.Do("DELETE", "/v1/memories/"+gone.ID, map[string]any{"reason": "typo"}).Want(204)

	// error.field on validation errors and unknown fields.
	r := c.Do("POST", base, map[string]any{"content": "", "kind": "fact"}).WantError(400, api.CodeInvalidArgument)
	if !r.Contains(`"field":"content"`) {
		t.Errorf("content field: %s", r.Body)
	}
	r = c.Do("POST", base, map[string]any{"content": "x", "kind": "rumour"}).WantError(400, api.CodeInvalidArgument)
	if !r.Contains(`"field":"kind"`) {
		t.Errorf("kind field: %s", r.Body)
	}
	r = c.Do("POST", base, map[string]any{"content": "x", "kind": "fact", "trust": "human"}).WantError(400, api.CodeInvalidJSON)
	if !r.Contains(`"field":"trust"`) {
		t.Errorf("unknown field: %s", r.Body)
	}
	r = c.Do("PUT", "/v1/projects/"+e.Project.ID+"/settings", map[string]any{"extraction": "maybe"}).WantError(400, api.CodeInvalidArgument)
	if !r.Contains(`"field":"extraction"`) {
		t.Errorf("settings field: %s", r.Body)
	}

	// Archived projects still accept PATCH and settings (metadata), not memory writes.
	c.Do("POST", "/v1/projects/"+work.Project.ID+"/archive", nil).Want(200)
	c.Do("PATCH", "/v1/projects/"+work.Project.ID, map[string]any{"description": "old project"}).Want(200)
	c.Do("PUT", "/v1/projects/"+work.Project.ID+"/settings", map[string]any{}).Want(200)
	c.Do("POST", "/v1/projects/"+work.Project.ID+"/memories", map[string]any{"content": "y", "kind": "fact"}).WantError(403, api.CodeForbidden)

	// Index status tells the UI whether rebuild is allowed.
	var st map[string]any
	c.Do("GET", "/v1/index/status", nil).Want(200).JSON(&st)
	if st["can_rebuild"] != true {
		t.Errorf("admin can_rebuild = %v", st["can_rebuild"])
	}
	e.Login("bob", apitest.Password).Do("GET", "/v1/index/status", nil).Want(200).JSON(&st)
	if st["can_rebuild"] != false {
		t.Errorf("user can_rebuild = %v", st["can_rebuild"])
	}
}

func TestSearchFilters(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	base := "/v1/projects/" + e.Project.ID + "/memories"
	c.Do("POST", base, map[string]any{"content": "deploy with make release", "kind": "procedure", "mode": "pinned"}).Want(201)
	c.Do("POST", base, map[string]any{"content": "deploy only on weekdays", "kind": "preference", "mode": "manual"}).Want(201)
	var arch domain.Memory
	c.Do("POST", base, map[string]any{"content": "deploy from the old jenkins", "kind": "fact"}).Want(201).JSON(&arch)
	c.Do("POST", "/v1/memories/"+arch.ID+"/archive", nil).Want(200)
	_, key := e.Agent(e.Alice, "cc", domain.PermRead|domain.PermWrite, e.Project)
	e.Bearer(key).Do("POST", base, map[string]any{"content": "deploy needs a green build", "kind": "fact"}).Want(201)

	type res struct {
		Items []struct {
			Memory domain.Memory `json:"memory"`
		} `json:"items"`
	}
	search := func(body map[string]any) res {
		t.Helper()
		var r res
		body["query"] = "deploy"
		c.Do("POST", "/v1/search", body).Want(200).JSON(&r)
		return r
	}
	if r := search(map[string]any{}); len(r.Items) != 3 {
		t.Errorf("default: %d hits (archived must be excluded)", len(r.Items))
	}
	if r := search(map[string]any{"modes": []string{"pinned"}}); len(r.Items) != 1 || r.Items[0].Memory.Mode != "pinned" {
		t.Errorf("modes: %+v", r.Items)
	}
	if r := search(map[string]any{"trusts": []string{"agent"}}); len(r.Items) != 1 || r.Items[0].Memory.Trust != "agent" {
		t.Errorf("trusts: %+v", r.Items)
	}
	if r := search(map[string]any{"statuses": []string{"archived"}}); len(r.Items) != 1 || r.Items[0].Memory.ID != arch.ID {
		t.Errorf("statuses: %+v", r.Items)
	}
	c.Do("POST", "/v1/search", map[string]any{"query": "deploy", "modes": []string{"loud"}}).WantError(400, api.CodeInvalidArgument)
}

func TestPromoteToTeam(t *testing.T) {
	e := apitest.New(t)
	alice := e.Login("alice", apitest.Password)
	var tm struct{ ID string }
	alice.Do("POST", "/v1/teams", map[string]any{"name": "backend"}).Want(201).JSON(&tm)
	var tp struct {
		Project domain.Project `json:"project"`
	}
	alice.Do("POST", "/v1/projects", map[string]any{"name": "shared", "kind": "team", "team_id": tm.ID}).Want(201).JSON(&tp)
	var work struct {
		Project domain.Project `json:"project"`
	}
	alice.Do("POST", "/v1/projects", map[string]any{"name": "work"}).Want(201).JSON(&work)

	// An agent-written personal memory: promoting it makes a human copy.
	_, key := e.Agent(e.Alice, "cc", domain.PermRead|domain.PermWrite|domain.PermUpdate, e.Project, &tp.Project)
	var src domain.Memory
	e.Bearer(key).Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]any{"content": "CI caches go modules", "kind": "fact",
		"scope": map[string]any{"tags": []string{"ci"}}}).Want(201).JSON(&src)

	var out struct {
		Memory domain.Memory `json:"memory"`
		Source domain.Memory `json:"source"`
	}
	e.Bearer(key).Do("POST", "/v1/memories/"+src.ID+"/promote", map[string]any{"project_id": tp.Project.ID}).WantError(403, api.CodeForbidden)
	alice.Do("POST", "/v1/memories/"+src.ID+"/promote", map[string]any{"project_id": work.Project.ID}).WantError(400, api.CodeInvalidArgument)
	alice.Do("POST", "/v1/memories/"+src.ID+"/promote", map[string]any{"project_id": tp.Project.ID, "archive_source": true, "reason": "useful for all"}).
		Want(201).JSON(&out)
	n := out.Memory
	if n.ProjectID != tp.Project.ID || n.Trust != domain.TrustHuman || n.Status != domain.StatusActive || n.Version != 1 ||
		n.Content != src.Content || len(n.Scope.Tags) != 1 || n.PromotedFrom == nil || n.PromotedFrom.MemoryID != src.ID ||
		n.PromotedFrom.ProjectID != e.Project.ID || n.CreatedBy.Type != domain.ActorUser {
		t.Errorf("promoted = %+v", n)
	}
	if out.Source.Status != domain.StatusArchived || len(out.Source.PromotedTo) != 1 || out.Source.PromotedTo[0].MemoryID != n.ID {
		t.Errorf("source = %+v", out.Source)
	}
	// Promoting the same content again conflicts (source is archived now, so restore a copy first).
	var again domain.Memory
	alice.Do("POST", "/v1/projects/"+work.Project.ID+"/memories", map[string]any{"content": "CI caches go modules", "kind": "fact"}).Want(201).JSON(&again)
	alice.Do("POST", "/v1/memories/"+again.ID+"/promote", map[string]any{"project_id": tp.Project.ID}).WantError(409, api.CodeConflict)
	// Archived sources cannot be promoted.
	alice.Do("POST", "/v1/memories/"+src.ID+"/promote", map[string]any{"project_id": tp.Project.ID}).WantError(409, api.CodeConflict)

	// A viewer cannot promote into the team project.
	e.User("bob")
	alice.Do("POST", "/v1/teams/"+tm.ID+"/members", map[string]any{"user": "bob", "role": "viewer"}).Want(201)
	bob := e.Login("bob", apitest.Password)
	var bobs struct {
		Items []struct{ Project domain.Project }
	}
	bob.Do("GET", "/v1/projects", nil).Want(200).JSON(&bobs)
	var bobPersonal string
	for _, it := range bobs.Items {
		if it.Project.Kind == domain.ProjectPersonal {
			bobPersonal = it.Project.ID
		}
	}
	var bm domain.Memory
	bob.Do("POST", "/v1/projects/"+bobPersonal+"/memories", map[string]any{"content": "bob's tip", "kind": "note"}).Want(201).JSON(&bm)
	bob.Do("POST", "/v1/memories/"+bm.ID+"/promote", map[string]any{"project_id": tp.Project.ID}).WantError(403, api.CodeForbidden)
	// Nobody else can promote bob's personal memory.
	alice.Do("POST", "/v1/memories/"+bm.ID+"/promote", map[string]any{"project_id": tp.Project.ID}).WantError(404, api.CodeNotFound)
}
