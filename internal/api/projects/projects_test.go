package projects_test

import (
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

type access struct {
	Project   domain.Project `json:"project"`
	Perms     []string       `json:"perms"`
	CanManage bool           `json:"can_manage"`
}

func TestProjectCRUD(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)

	var created access
	c.Do("POST", "/v1/projects", map[string]any{
		"name": "quipu", "description": "the repo",
		"bindings": []map[string]string{{"type": "repo", "value": "git@github.com:evilgaoshu/quipu.git"}},
	}).Want(201).JSON(&created)
	if created.Project.Kind != domain.ProjectPersonal || !created.CanManage || len(created.Perms) != 5 ||
		len(created.Project.Bindings) != 1 || created.Project.Bindings[0].Pattern != "github.com/evilgaoshu/quipu" ||
		created.Project.Bindings[0].Type != domain.BindingGitRemote {
		t.Fatalf("created = %+v", created)
	}
	id := created.Project.ID
	c.Do("POST", "/v1/projects", map[string]any{"name": "QUIPU"}).WantError(409, api.CodeConflict)
	c.Do("POST", "/v1/projects", map[string]any{"name": " "}).WantError(400, api.CodeInvalidArgument)
	c.Do("POST", "/v1/projects", map[string]any{"name": "t", "kind": "team"}).WantError(400, api.CodeInvalidArgument)

	var list struct {
		Items []access `json:"items"`
	}
	c.Do("GET", "/v1/projects", nil).Want(200).JSON(&list)
	if len(list.Items) != 2 {
		t.Errorf("list = %+v", list)
	}

	var got access
	c.Do("PATCH", "/v1/projects/"+id, map[string]any{"name": "quipu-main", "description": "renamed"}).Want(200).JSON(&got)
	if got.Project.Name != "quipu-main" || got.Project.Description != "renamed" {
		t.Errorf("patch = %+v", got)
	}
	c.Do("PATCH", "/v1/projects/"+id, map[string]any{}).WantError(400, api.CodeInvalidArgument)
	c.Do("PATCH", "/v1/projects/"+id, map[string]any{"settings": map[string]any{}}).WantError(400, api.CodeInvalidJSON)

	c.Do("POST", "/v1/projects/"+id+"/archive", nil).Want(200).JSON(&got)
	if got.Project.ArchivedAt == nil || strings.Join(got.Perms, ",") != "read" {
		t.Errorf("archived = %+v", got)
	}
	c.Do("POST", "/v1/projects/"+id+"/memories", map[string]any{"content": "x", "kind": "fact"}).WantError(403, api.CodeForbidden)
	var unarchived access
	c.Do("POST", "/v1/projects/"+id+"/unarchive", nil).Want(200).JSON(&unarchived)
	if unarchived.Project.ArchivedAt != nil {
		t.Errorf("unarchived = %+v", unarchived)
	}
	c.Do("GET", "/v1/projects/01UNKNOWN", nil).WantError(404, api.CodeNotFound)
}

func TestSettings(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	path := "/v1/projects/" + e.Project.ID + "/settings"

	var s service.ProjectSettingsView
	c.Do("GET", path, nil).Want(200).JSON(&s)
	want := service.ProjectSettingsView{InjectBudgetTokens: 1500, PromptBudgetTokens: 800, AutoInjectLimit: 8,
		Extraction: "on", AgentWriteReview: false, InjectTrust: "any", Decay: "flag", DecayDays: 90, PoisonDefense: domain.PoisonDefenseReview}
	if s != want {
		t.Errorf("defaults = %+v", s)
	}
	c.Do("PUT", path, map[string]any{"inject_budget_tokens": 2000, "auto_inject_limit": 3, "extraction": "review",
		"agent_write_review": true, "inject_trust": "human", "decay": "demote", "decay_days": 30, "poison_defense": "warn"}).Want(200).JSON(&s)
	want = service.ProjectSettingsView{InjectBudgetTokens: 2000, PromptBudgetTokens: 800, AutoInjectLimit: 3,
		Extraction: "review", AgentWriteReview: true, InjectTrust: "human", Decay: "demote", DecayDays: 30, PoisonDefense: domain.PoisonDefenseWarn}
	if s != want {
		t.Errorf("after put = %+v", s)
	}
	// Stored as domain overrides, readable through the policy.
	pol, _, err := e.App.Projects.Policy(e.Ctx, e.Alice, e.Project.ID)
	e.Must(err)
	if !pol.AutoCapture || !pol.AutoCaptureReview || !pol.AgentWriteReview || pol.InjectMinTrust != domain.TrustHuman || pol.SessionStartBudget != 2000 || pol.PoisonDefense != domain.PoisonDefenseWarn {
		t.Errorf("policy = %+v", pol)
	}
	// PUT replaces: omitted fields revert to defaults.
	c.Do("PUT", path, map[string]any{"extraction": "off"}).Want(200).JSON(&s)
	if s.Extraction != "off" || s.InjectBudgetTokens != 1500 || s.AgentWriteReview || s.PoisonDefense != domain.PoisonDefenseReview {
		t.Errorf("replace = %+v", s)
	}
	for _, bad := range []map[string]any{
		{"extraction": "sometimes"}, {"inject_trust": "agents"}, {"auto_inject_limit": 0},
		{"auto_inject_limit": 1000}, {"inject_budget_tokens": -1}, {"decay": "sometimes"}, {"decay_days": 0}, {"decay_days": 99999},
		{"poison_defense": "block"},
	} {
		c.Do("PUT", path, bad).WantError(400, api.CodeInvalidArgument)
	}
	c.Do("PUT", path, map[string]any{"bogus": 1}).WantError(400, api.CodeInvalidJSON)

	// Agents may read settings (hooks need them) but not change them.
	_, key := e.Agent(e.Alice, "hook", domain.PermRead|domain.PermInject, e.Project)
	e.Bearer(key).Do("GET", path, nil).Want(200)
	e.Bearer(key).Do("PUT", path, map[string]any{}).WantError(403, api.CodeForbidden)
}

func TestBindings(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	path := "/v1/projects/" + e.Project.ID + "/bindings"
	var b domain.Binding
	c.Do("POST", path, map[string]string{"type": "git_remote", "pattern": "https://github.com/Org/Repo.git"}).Want(201).JSON(&b)
	if b.Pattern != "github.com/Org/Repo" || b.ProjectID != e.Project.ID {
		t.Errorf("binding = %+v", b)
	}
	c.Do("POST", path, map[string]string{"type": "path", "pattern": "/home/me/work"}).Want(201)
	c.Do("POST", path, map[string]string{"type": "path", "pattern": "/home/me/work"}).WantError(409, api.CodeConflict)
	c.Do("POST", path, map[string]string{"type": "default", "pattern": "x"}).WantError(400, api.CodeInvalidArgument)
	var list struct {
		Items []domain.Binding `json:"items"`
	}
	c.Do("GET", path, nil).Want(200).JSON(&list)
	if len(list.Items) != 2 {
		t.Fatalf("bindings = %+v", list)
	}
	c.Do("DELETE", path+"/"+b.ID, nil).Want(204)
	c.Do("DELETE", path+"/"+b.ID, nil).WantError(404, api.CodeNotFound)
	c.Do("GET", path, nil).Want(200).JSON(&list)
	if len(list.Items) != 1 {
		t.Errorf("after delete = %+v", list)
	}
}

func TestProjectPermissions(t *testing.T) {
	e := apitest.New(t)
	_, bobProj := e.User("bob")
	alice := e.Login("alice", apitest.Password)
	bob := e.Login("bob", apitest.Password)

	// Other users' projects do not exist for you.
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/v1/projects/" + bobProj.ID, nil},
		{"PATCH", "/v1/projects/" + bobProj.ID, map[string]any{"name": "mine"}},
		{"POST", "/v1/projects/" + bobProj.ID + "/archive", nil},
		{"GET", "/v1/projects/" + bobProj.ID + "/settings", nil},
		{"PUT", "/v1/projects/" + bobProj.ID + "/settings", map[string]any{}},
		{"GET", "/v1/projects/" + bobProj.ID + "/bindings", nil},
		{"POST", "/v1/projects/" + bobProj.ID + "/bindings", map[string]any{"type": "path", "pattern": "/x"}},
		{"GET", "/v1/projects/" + bobProj.ID + "/memories", nil},
	} {
		alice.Do(req.method, req.path, req.body).WantError(404, api.CodeNotFound)
	}
	var list struct {
		Items []authz.ProjectAccess `json:"items"`
	}
	bob.Do("GET", "/v1/projects", nil).Want(200).JSON(&list)
	if len(list.Items) != 1 || list.Items[0].Project.ID != bobProj.ID {
		t.Errorf("bob's list = %+v", list)
	}

	// Agents cannot create or manage projects.
	_, key := e.Agent(e.Alice, "a", domain.PermAll, e.Project)
	ag := e.Bearer(key)
	ag.Do("POST", "/v1/projects", map[string]any{"name": "agent-made"}).WantError(403, api.CodeForbidden)
	ag.Do("PATCH", "/v1/projects/"+e.Project.ID, map[string]any{"name": "renamed"}).WantError(403, api.CodeForbidden)
	ag.Do("POST", "/v1/projects/"+e.Project.ID+"/archive", nil).WantError(403, api.CodeForbidden)
	ag.Do("POST", "/v1/projects/"+e.Project.ID+"/bindings", map[string]string{"type": "path", "pattern": "/x"}).WantError(403, api.CodeForbidden)
	var one access
	ag.Do("GET", "/v1/projects/"+e.Project.ID, nil).Want(200).JSON(&one)
	if one.CanManage || len(one.Perms) != 5 {
		t.Errorf("agent view = %+v", one)
	}
}

// Released 1.x clients fail to decode a project response that lists a
// permission they do not know, so "sessions" is only reported by grants.
func TestProjectResponsesHideSessionsPerm(t *testing.T) {
	e := apitest.New(t)
	_, key := e.Agent(e.Alice, "reader", domain.PermRead|domain.PermWrite|domain.PermSessions, e.Project)
	for name, c := range map[string]*apitest.Client{"agent": e.Bearer(key), "user": e.Login("alice", apitest.Password)} {
		var list struct {
			Items []access `json:"items"`
		}
		c.Do("GET", "/v1/projects", nil).Want(200).JSON(&list)
		var one access
		c.Do("GET", "/v1/projects/"+e.Project.ID, nil).Want(200).JSON(&one)
		if len(list.Items) == 0 || len(one.Perms) == 0 {
			t.Fatalf("%s: list = %+v, one = %+v", name, list, one)
		}
		for _, pa := range append(list.Items, one) {
			if strings.Contains(strings.Join(pa.Perms, ","), "sessions") {
				t.Errorf("%s: project response lists sessions: %v", name, pa.Perms)
			}
		}
	}
}
