package agents_test

import (
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

type grants struct {
	Items []service.GrantView `json:"items"`
}

func TestAgentLifecycle(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)

	var ag domain.Agent
	c.Do("POST", "/v1/agents", map[string]string{"name": "laptop", "harness": "claude-code", "description": "my laptop"}).Want(201).JSON(&ag)
	if ag.UserID != e.Alice.UserID || ag.Harness != "claude-code" {
		t.Fatalf("agent = %+v", ag)
	}
	c.Do("POST", "/v1/agents", map[string]string{"name": "laptop"}).WantError(409, api.CodeConflict)
	c.Do("POST", "/v1/agents", map[string]string{"name": ""}).WantError(400, api.CodeInvalidArgument)

	var list struct {
		Items []domain.Agent `json:"items"`
	}
	c.Do("GET", "/v1/agents", nil).Want(200).JSON(&list)
	if len(list.Items) != 1 {
		t.Errorf("list = %+v", list)
	}

	// Keys: plaintext only once.
	var k struct {
		Key    string `json:"key"`
		ID     string `json:"id"`
		Prefix string `json:"prefix"`
	}
	c.Do("POST", "/v1/agents/"+ag.ID+"/keys", map[string]string{"name": "default"}).Want(201).JSON(&k)
	if !strings.HasPrefix(k.Key, "qp_") || !strings.HasPrefix(k.Key, k.Prefix) || k.ID == "" {
		t.Fatalf("key = %+v", k)
	}
	r := c.Do("GET", "/v1/agents/"+ag.ID+"/keys", nil).Want(200)
	if r.Contains(k.Key) || !r.Contains(k.Prefix) {
		t.Errorf("key list leaks plaintext or misses prefix: %s", r.Body)
	}
	c.Do("POST", "/v1/agents/"+ag.ID+"/keys", nil).Want(201) // body optional

	// Grants: PUT replaces the whole set (object or bare array).
	other, err := e.App.Projects.Create(e.Ctx, e.Alice, service.CreateProjectInput{Name: "work"})
	e.Must(err)
	var g grants
	c.Do("PUT", "/v1/agents/"+ag.ID+"/grants", map[string]any{"grants": []map[string]any{
		{"project_id": e.Project.ID, "perms": []string{"read", "write"}},
		{"project_id": other.ID, "perms": []string{"read"}},
	}}).Want(200).JSON(&g)
	if len(g.Items) != 2 {
		t.Fatalf("grants = %+v", g)
	}
	c.Do("PUT", "/v1/agents/"+ag.ID+"/grants", []map[string]any{
		{"project_id": e.Project.ID, "perms": []string{"read", "inject", "write", "update"}},
	}).Want(200).JSON(&g)
	if len(g.Items) != 1 || g.Items[0].ProjectID != e.Project.ID || g.Items[0].Perms.String() != "read,inject,write,update" ||
		g.Items[0].Effective.String() != "read,inject,write,update" {
		t.Errorf("replaced grants = %+v", g)
	}
	c.Do("GET", "/v1/agents/"+ag.ID+"/grants", nil).Want(200).JSON(&g)
	if len(g.Items) != 1 {
		t.Errorf("get grants = %+v", g)
	}
	c.Do("PUT", "/v1/agents/"+ag.ID+"/grants", []map[string]any{{"project_id": e.Project.ID, "perms": []string{"fly"}}}).WantError(400, api.CodeInvalidArgument)
	c.Do("PUT", "/v1/agents/"+ag.ID+"/grants", []map[string]any{{"project_id": e.Project.ID}, {"project_id": e.Project.ID}}).WantError(400, api.CodeInvalidArgument)
	c.Do("PUT", "/v1/agents/"+ag.ID+"/grants", []map[string]any{{"project_id": "01NOPE", "perms": []string{"read"}}}).WantError(404, api.CodeNotFound)

	// The key works; disabling the agent stops it; re-enabling restores it.
	key := e.Bearer(k.Key)
	key.Do("GET", "/v1/projects", nil).Want(200)
	c.Do("PATCH", "/v1/agents/"+ag.ID, map[string]any{"disabled": true, "description": "lost"}).Want(200).JSON(&ag)
	if ag.DisabledAt == nil || ag.Description != "lost" {
		t.Errorf("disabled = %+v", ag)
	}
	key.Do("GET", "/v1/projects", nil).WantError(401, api.CodeUnauthenticated)
	c.Do("PATCH", "/v1/agents/"+ag.ID, map[string]any{"disabled": false}).Want(200)
	key.Do("GET", "/v1/projects", nil).Want(200)
	c.Do("PATCH", "/v1/agents/"+ag.ID, map[string]any{}).WantError(400, api.CodeInvalidArgument)

	// Revocation.
	c.Do("DELETE", "/v1/agents/"+ag.ID+"/keys/01NOPE", nil).WantError(404, api.CodeNotFound)
	c.Do("DELETE", "/v1/agents/"+ag.ID+"/keys/"+k.ID, nil).Want(204)
	key.Do("GET", "/v1/projects", nil).WantError(401, api.CodeUnauthenticated)

	// Deleting the agent keeps its memories.
	_, key2 := e.Agent(e.Alice, "temp", domain.PermRead|domain.PermWrite, e.Project)
	var m domain.Memory
	e.Bearer(key2).Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]any{"content": "written by temp", "kind": "note"}).Want(201).JSON(&m)
	c.Do("GET", "/v1/agents", nil).Want(200).JSON(&list)
	var tempID string
	for _, a := range list.Items {
		if a.Name == "temp" {
			tempID = a.ID
		}
	}
	c.Do("DELETE", "/v1/agents/"+tempID, nil).Want(204)
	c.Do("GET", "/v1/agents/"+tempID, nil).WantError(404, api.CodeNotFound)
	e.Bearer(key2).Do("GET", "/v1/projects", nil).WantError(401, api.CodeUnauthenticated)
	c.Do("GET", "/v1/memories/"+m.ID, nil).Want(200)
}

func TestAgentKeyCannotManage(t *testing.T) {
	e := apitest.New(t)
	agentID, key := e.Agent(e.Alice, "laptop", domain.PermAll, e.Project)
	ag := e.Bearer(key)

	// Reading itself is fine.
	ag.Do("GET", "/v1/agents/"+agentID, nil).Want(200)
	var list struct {
		Items []domain.Agent `json:"items"`
	}
	ag.Do("GET", "/v1/agents", nil).Want(200).JSON(&list)
	if len(list.Items) != 1 || list.Items[0].ID != agentID {
		t.Errorf("agent list = %+v", list)
	}
	// Everything that manages agents, keys or grants is refused.
	ag.Do("POST", "/v1/agents", map[string]string{"name": "spawned"}).WantError(403, api.CodeForbidden)
	ag.Do("PATCH", "/v1/agents/"+agentID, map[string]any{"name": "renamed"}).WantError(403, api.CodeForbidden)
	ag.Do("DELETE", "/v1/agents/"+agentID, nil).WantError(403, api.CodeForbidden)
	ag.Do("GET", "/v1/agents/"+agentID+"/keys", nil).WantError(403, api.CodeForbidden)
	ag.Do("POST", "/v1/agents/"+agentID+"/keys", nil).WantError(403, api.CodeForbidden)
	ag.Do("DELETE", "/v1/agents/"+agentID+"/keys/whatever", nil).WantError(403, api.CodeForbidden)
	ag.Do("GET", "/v1/agents/"+agentID+"/grants", nil).WantError(403, api.CodeForbidden)
	ag.Do("PUT", "/v1/agents/"+agentID+"/grants", map[string]any{"grants": []any{}}).WantError(403, api.CodeForbidden)
}

func TestAgentIsolation(t *testing.T) {
	e := apitest.New(t)
	agentID, _ := e.Agent(e.Alice, "laptop", domain.PermRead, e.Project)
	_, bobProj := e.User("bob")
	bob := e.Login("bob", apitest.Password)
	for _, req := range []struct{ method, path string }{
		{"GET", "/v1/agents/" + agentID},
		{"PATCH", "/v1/agents/" + agentID},
		{"DELETE", "/v1/agents/" + agentID},
		{"GET", "/v1/agents/" + agentID + "/keys"},
		{"POST", "/v1/agents/" + agentID + "/keys"},
		{"GET", "/v1/agents/" + agentID + "/grants"},
		{"PUT", "/v1/agents/" + agentID + "/grants"},
	} {
		var body any
		switch req.method {
		case "PATCH":
			body = map[string]any{"name": "x"}
		case "PUT":
			body = []any{}
		}
		bob.Do(req.method, req.path, body).WantError(404, api.CodeNotFound)
	}
	// Alice cannot grant her agent access to bob's project.
	alice := e.Login("alice", apitest.Password)
	alice.Do("PUT", "/v1/agents/"+agentID+"/grants", []map[string]any{{"project_id": bobProj.ID, "perms": []string{"read"}}}).WantError(404, api.CodeNotFound)
}

func TestSessionsPermissionRESTAndAPIKey(t *testing.T) {
	e := apitest.New(t)
	alice := e.Login("alice", apitest.Password)
	agentID, key := e.Agent(e.Alice, "reader", domain.PermAll, e.Project)
	ag := e.Bearer(key)

	// "all" must not grant sessions.
	var g grants
	alice.Do("PUT", "/v1/agents/"+agentID+"/grants", []map[string]any{
		{"project_id": e.Project.ID, "perms": []string{"all"}},
	}).Want(200).JSON(&g)
	if len(g.Items) != 1 || g.Items[0].Perms.Has(domain.PermSessions) || g.Items[0].Effective.Has(domain.PermSessions) {
		t.Fatalf("all unexpectedly granted sessions: %+v", g.Items)
	}

	// Agents cannot grant themselves sessions.
	ag.Do("PUT", "/v1/agents/"+agentID+"/grants", []map[string]any{
		{"project_id": e.Project.ID, "perms": []string{"read", "sessions"}},
	}).WantError(403, api.CodeForbidden)

	// Owner grants sessions explicitly; API key principal keeps it without OAuth cap.
	alice.Do("PUT", "/v1/agents/"+agentID+"/grants", []map[string]any{
		{"project_id": e.Project.ID, "perms": []string{"read", "sessions"}},
	}).Want(200).JSON(&g)
	if len(g.Items) != 1 || !g.Items[0].Perms.Has(domain.PermSessions) || !g.Items[0].Effective.Has(domain.PermSessions) {
		t.Fatalf("expected sessions in grant and effective: %+v", g.Items)
	}
	p, err := e.App.Agents.Authenticate(e.Ctx, key)
	e.Must(err)
	eff, err := e.App.Authz.Effective(e.Ctx, p, e.Project)
	e.Must(err)
	if !eff.Has(domain.PermRead | domain.PermSessions) {
		t.Fatalf("API key effective perms = %v, want read,sessions", eff)
	}

	// Revocation takes effect immediately.
	alice.Do("PUT", "/v1/agents/"+agentID+"/grants", []map[string]any{
		{"project_id": e.Project.ID, "perms": []string{"read"}},
	}).Want(200).JSON(&g)
	eff, err = e.App.Authz.Effective(e.Ctx, p, e.Project)
	e.Must(err)
	if eff.Has(domain.PermSessions) {
		t.Fatalf("revoked sessions still effective: %v", eff)
	}

	// Audit log recorded the grant changes.
	var auditResp struct {
		Items []struct {
			Action string `json:"action"`
		} `json:"items"`
	}
	alice.Do("GET", "/v1/audit?action=grant.replace&limit=10", nil).Want(200).JSON(&auditResp)
	if len(auditResp.Items) < 3 {
		t.Errorf("expected >= 3 grant.replace audit entries, got %d", len(auditResp.Items))
	}
}
