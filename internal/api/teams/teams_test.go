package teams_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
)

type team struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	MemberCount int    `json:"member_count"`
	CanManage   bool   `json:"can_manage"`
}

type member struct {
	UserID   string `json:"user_id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

func TestTeamLifecycleOverHTTP(t *testing.T) {
	e := apitest.New(t)
	alice := e.Login("alice", apitest.Password)
	bob, _ := e.User("bob")
	bobC := e.Login("bob", apitest.Password)

	var tm team
	alice.Do("POST", "/v1/teams", map[string]any{"name": "backend", "description": "API team"}).Want(201).JSON(&tm)
	if tm.Role != "owner" || tm.MemberCount != 1 || !tm.CanManage {
		t.Fatalf("team = %+v", tm)
	}
	alice.Do("POST", "/v1/teams", map[string]any{"name": "Backend"}).WantError(409, api.CodeConflict)
	alice.Do("POST", "/v1/teams", map[string]any{"name": " "}).WantError(400, api.CodeInvalidArgument)

	// Outsiders: 404; agents: 403.
	bobC.Do("GET", "/v1/teams/"+tm.ID, nil).WantError(404, api.CodeNotFound)
	_, key := e.Agent(e.Alice, "cc", domain.PermRead, e.Project)
	e.Bearer(key).Do("GET", "/v1/teams", nil).WantError(403, api.CodeForbidden)

	// Members.
	var m member
	alice.Do("POST", "/v1/teams/"+tm.ID+"/members", map[string]any{"user": "bob", "role": "member"}).Want(201).JSON(&m)
	if m.Username != "bob" || m.Role != "member" {
		t.Errorf("member = %+v", m)
	}
	alice.Do("POST", "/v1/teams/"+tm.ID+"/members", map[string]any{"user": "bob"}).WantError(409, api.CodeConflict)
	alice.Do("POST", "/v1/teams/"+tm.ID+"/members", map[string]any{"user": "nobody"}).WantError(404, api.CodeNotFound)
	r := alice.Do("POST", "/v1/teams/"+tm.ID+"/members", map[string]any{"user": "bob", "role": "boss"}).WantError(400, api.CodeInvalidArgument)
	if !r.Contains(`"field":"role"`) {
		t.Errorf("role error without field: %s", r.Body)
	}
	var ms struct{ Items []member }
	bobC.Do("GET", "/v1/teams/"+tm.ID+"/members", nil).Want(200).JSON(&ms)
	if len(ms.Items) != 2 || ms.Items[0].Role != "owner" {
		t.Errorf("members = %+v", ms.Items)
	}
	bobC.Do("POST", "/v1/teams/"+tm.ID+"/members", map[string]any{"user": "alice", "role": "viewer"}).WantError(403, api.CodeForbidden)
	alice.Do("PATCH", "/v1/teams/"+tm.ID+"/members/"+e.Alice.UserID, map[string]any{"role": "admin"}).WantError(409, api.CodeConflict)
	alice.Do("DELETE", "/v1/teams/"+tm.ID+"/members/"+e.Alice.UserID, nil).WantError(409, api.CodeConflict)

	// Team project: members cannot create, owners can; defaults are cautious.
	bobC.Do("POST", "/v1/projects", map[string]any{"name": "facts", "kind": "team", "team_id": tm.ID}).WantError(403, api.CodeForbidden)
	var pa struct {
		Project domain.Project `json:"project"`
	}
	alice.Do("POST", "/v1/projects", map[string]any{"name": "facts", "kind": "team", "team_id": tm.ID}).Want(201).JSON(&pa)
	var settings map[string]any
	bobC.Do("GET", "/v1/projects/"+pa.Project.ID+"/settings", nil).Want(200).JSON(&settings)
	if settings["inject_trust"] != "human" || settings["agent_write_review"] != true || settings["extraction"] != "review" {
		t.Errorf("team settings = %v", settings)
	}

	// Rename, archive (owners), delete refused while projects exist.
	alice.Do("PATCH", "/v1/teams/"+tm.ID, map[string]any{"name": "platform"}).Want(200)
	bobC.Do("POST", "/v1/teams/"+tm.ID+"/archive", nil).WantError(403, api.CodeForbidden)
	alice.Do("DELETE", "/v1/teams/"+tm.ID, nil).WantError(409, api.CodeConflict)
	alice.Do("POST", "/v1/teams/"+tm.ID+"/archive", nil).Want(200)
	// Archived team: its projects are out of reach for members.
	bobC.Do("GET", "/v1/projects/"+pa.Project.ID, nil).WantError(404, api.CodeNotFound)
	alice.Do("POST", "/v1/teams/"+tm.ID+"/unarchive", nil).Want(200)
	bobC.Do("GET", "/v1/projects/"+pa.Project.ID, nil).Want(200)

	// Leave.
	bobC.Do("DELETE", "/v1/teams/"+tm.ID+"/members/"+bob.UserID, nil).Want(204)
	bobC.Do("GET", "/v1/projects/"+pa.Project.ID, nil).WantError(404, api.CodeNotFound)

	// A team without projects can be deleted.
	var t2 team
	alice.Do("POST", "/v1/teams", map[string]any{"name": "empty"}).Want(201).JSON(&t2)
	alice.Do("DELETE", "/v1/teams/"+t2.ID, nil).Want(204)
}

func TestInviteSignupAndLogin(t *testing.T) {
	e := apitest.New(t)
	alice := e.Login("alice", apitest.Password)
	var tm team
	alice.Do("POST", "/v1/teams", map[string]any{"name": "backend"}).Want(201).JSON(&tm)

	var inv struct {
		ID    string `json:"id"`
		Code  string `json:"code"`
		URL   string `json:"url"`
		Role  string `json:"role"`
		State string `json:"state"`
	}
	r := alice.Do("POST", "/v1/teams/"+tm.ID+"/invites", map[string]any{"role": "viewer", "expires_in_hours": 2}).Want(201)
	r.JSON(&inv)
	if !strings.HasPrefix(inv.Code, "qi_") || !strings.HasSuffix(inv.URL, "/invite/"+inv.Code) || inv.State != "pending" || inv.Role != "viewer" {
		t.Fatalf("invite = %+v", inv)
	}
	if r.Header.Get("Cache-Control") != "no-store" {
		t.Error("invite response is cacheable")
	}
	alice.Do("POST", "/v1/teams/"+tm.ID+"/invites", map[string]any{"expires_in_hours": 10000}).WantError(400, api.CodeInvalidArgument)

	// Listing shows metadata only, never the code.
	lr := alice.Do("GET", "/v1/teams/"+tm.ID+"/invites", nil).Want(200)
	if lr.Contains(inv.Code) {
		t.Error("invite list leaks the code")
	}

	anon := e.Anon()
	var pv map[string]any
	anon.Do("GET", "/v1/invites/"+inv.Code, nil).Want(200).JSON(&pv)
	if pv["team_name"] != "backend" || pv["role"] != "viewer" {
		t.Errorf("preview = %v", pv)
	}
	anon.Do("GET", "/v1/invites/qi_nope", nil).WantError(404, api.CodeNotFound)

	anon.Do("POST", "/v1/invites/signup", map[string]any{"code": inv.Code, "username": "dave", "password": "short"}).WantError(400, api.CodeInvalidArgument)
	anon.Do("POST", "/v1/invites/signup", map[string]any{"code": inv.Code, "username": "dave", "password": "dave-password-1"}).Want(201)
	anon.Do("POST", "/v1/invites/signup", map[string]any{"code": inv.Code, "username": "erin", "password": "erin-password-1"}).WantError(404, api.CodeNotFound)
	dave := e.Login("dave", "dave-password-1")
	var list struct{ Items []team }
	dave.Do("GET", "/v1/teams", nil).Want(200).JSON(&list)
	if len(list.Items) != 1 || list.Items[0].Role != "viewer" || list.Items[0].CanManage {
		t.Errorf("dave's teams = %+v", list.Items)
	}

	// An existing user accepts; a second accept of the same code fails.
	e.User("erin")
	erin := e.Login("erin", apitest.Password)
	var inv2 struct {
		ID   string `json:"id"`
		Code string `json:"code"`
	}
	alice.Do("POST", "/v1/teams/"+tm.ID+"/invites", nil).Want(201).JSON(&inv2)
	erin.Do("POST", "/v1/invites/accept", map[string]any{"code": inv2.Code}).Want(200)
	dave.Do("POST", "/v1/invites/accept", map[string]any{"code": inv2.Code}).WantError(404, api.CodeNotFound)
	// Revoke.
	var inv3 struct {
		ID   string `json:"id"`
		Code string `json:"code"`
	}
	alice.Do("POST", "/v1/teams/"+tm.ID+"/invites", nil).Want(201).JSON(&inv3)
	alice.Do("DELETE", "/v1/teams/"+tm.ID+"/invites/"+inv3.ID, nil).Want(204)
	anon.Do("GET", "/v1/invites/"+inv3.Code, nil).WantError(404, api.CodeNotFound)
}

func TestUsersEndpoint(t *testing.T) {
	e := apitest.New(t)
	alice := e.Login("alice", apitest.Password)
	var u domain.User
	alice.Do("POST", "/v1/users", map[string]any{"username": "bob", "email": "bob@example.com", "password": "bob-password-1",
		"must_change_password": false}).Want(201).JSON(&u)
	if u.Username != "bob" || !u.HasPassword || u.IsAdmin {
		t.Fatalf("created = %+v", u)
	}
	r := alice.Do("POST", "/v1/users", map[string]any{"username": "bob"}).WantError(400, api.CodeInvalidArgument)
	if !r.Contains(`"field":"username"`) {
		t.Errorf("duplicate username error: %s", r.Body)
	}
	bob := e.Login("bob", "bob-password-1")
	bob.Do("POST", "/v1/users", map[string]any{"username": "x"}).WantError(403, api.CodeForbidden)

	// Non-admins see only themselves until they share a team.
	var list struct{ Items []domain.User }
	bob.Do("GET", "/v1/users", nil).Want(200).JSON(&list)
	if len(list.Items) != 1 || list.Items[0].Username != "bob" {
		t.Errorf("bob sees %+v", list.Items)
	}
	var tm team
	alice.Do("POST", "/v1/teams", map[string]any{"name": "t"}).Want(201).JSON(&tm)
	alice.Do("POST", "/v1/teams/"+tm.ID+"/members", map[string]any{"user": "bob"}).Want(201)
	var resolved struct{ Items []domain.User }
	bob.Do("GET", "/v1/users?ids="+e.Alice.UserID, nil).Want(200).JSON(&resolved)
	if len(resolved.Items) != 1 || resolved.Items[0].Username != "alice" || resolved.Items[0].Email != "" {
		t.Errorf("bob resolves alice: %+v", resolved.Items)
	}
	alice.Do("GET", "/v1/users", nil).Want(200).JSON(&list)
	if len(list.Items) != 2 {
		t.Errorf("admin sees %d users", len(list.Items))
	}

	// Disable: sessions end immediately.
	alice.Do("PATCH", "/v1/users/"+u.ID, map[string]any{"disabled": true}).Want(200)
	bob.Do("GET", "/v1/auth/me", nil).WantError(http.StatusUnauthorized, api.CodeUnauthenticated)
	anon := e.Anon()
	anon.Do("POST", "/v1/auth/login", map[string]string{"username": "bob", "password": "bob-password-1"}).WantError(401, api.CodeUnauthenticated)
	alice.Do("PATCH", "/v1/users/"+u.ID, map[string]any{"disabled": false}).Want(200)
	e.Login("bob", "bob-password-1")
	alice.Do("PATCH", "/v1/users/"+e.Alice.UserID, map[string]any{"disabled": true}).WantError(409, api.CodeConflict)
	alice.Do("POST", "/v1/users/"+u.ID+"/password", map[string]any{"password": "bob-password-2"}).Want(204)
	e.Login("bob", "bob-password-2")
}
