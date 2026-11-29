package audit_test

import (
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
)

type entry struct {
	ID         int64          `json:"id"`
	Actor      domain.Actor   `json:"actor"`
	ActorName  string         `json:"actor_name"`
	Action     string         `json:"action"`
	TargetType string         `json:"target_type"`
	TargetID   string         `json:"target_id"`
	ProjectID  string         `json:"project_id"`
	Meta       map[string]any `json:"meta"`
}

type page struct {
	Items      []entry `json:"items"`
	NextCursor string  `json:"next_cursor"`
}

func actions(p page) map[string]int {
	out := map[string]int{}
	for _, it := range p.Items {
		out[it.Action]++
	}
	return out
}

func TestAuditTrailAndVisibility(t *testing.T) {
	e := apitest.New(t)
	alice := e.Login("alice", apitest.Password)
	alice.Header.Set("User-Agent", "audit-test/1.0")
	bobP, bobProj := e.User("bob")
	bob := e.Login("bob", apitest.Password)
	carolP, carolProj := e.User("carol")
	carol := e.Login("carol", apitest.Password)

	// Personal activity of alice.
	secret := "the deploy password is hunter2-very-secret"
	var m domain.Memory
	alice.Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]any{"content": secret, "kind": "fact"}).Want(201).JSON(&m)
	alice.Do("PATCH", "/v1/memories/"+m.ID, map[string]any{"content": "deploys need a ticket", "reason": "rewrite"}).Want(200)
	alice.Do("POST", "/v1/memories/"+m.ID+"/archive", nil).Want(200)
	alice.Do("POST", "/v1/memories/"+m.ID+"/unarchive", nil).Want(200)
	alice.Do("PUT", "/v1/projects/"+e.Project.ID+"/settings", map[string]any{"inject_trust": "human"}).Want(200)
	_, _ = e.Agent(e.Alice, "laptop", domain.PermRead, e.Project)

	// Team: alice owns, bob admin, carol member.
	var tm struct{ ID string }
	alice.Do("POST", "/v1/teams", map[string]any{"name": "t"}).Want(201).JSON(&tm)
	alice.Do("POST", "/v1/teams/"+tm.ID+"/members", map[string]any{"user": "bob", "role": "admin"}).Want(201)
	alice.Do("POST", "/v1/teams/"+tm.ID+"/members", map[string]any{"user": "carol", "role": "member"}).Want(201)
	var tp struct {
		Project domain.Project `json:"project"`
	}
	alice.Do("POST", "/v1/projects", map[string]any{"name": "shared", "kind": "team", "team_id": tm.ID}).Want(201).JSON(&tp)
	carol.Do("POST", "/v1/projects/"+tp.Project.ID+"/memories", map[string]any{"content": "team fact", "kind": "fact"}).Want(201)
	e.Anon().Do("POST", "/v1/auth/login", map[string]string{"username": "nobody", "password": "x"}).Want(401)
	bob.Do("POST", "/v1/projects/"+bobProj.ID+"/memories", map[string]any{"content": "bob's own", "kind": "note"}).Want(201)

	// Admin (alice) sees everything, including failed logins.
	var all page
	alice.Do("GET", "/v1/audit?limit=200", nil).Want(200).JSON(&all)
	got := actions(all)
	for _, want := range []string{"memory.create", "memory.update", "memory.archive", "memory.unarchive", "project.settings",
		"agent.create", "api_key.create", "grant.put", "team.create", "team.member.add", "project.create", "auth.login", "auth.login_failed"} {
		if got[want] == 0 {
			t.Errorf("admin audit missing %s (have %v)", want, got)
		}
	}
	// No memory content in the log, only hashes; request metadata attached.
	for _, it := range all.Items {
		for _, v := range it.Meta {
			if s, ok := v.(string); ok && strings.Contains(s, "hunter2") {
				t.Errorf("audit entry %s contains memory content: %v", it.Action, it.Meta)
			}
		}
		if it.Action == "memory.update" && it.TargetID == m.ID {
			if it.Meta["user_agent"] != "audit-test/1.0" || it.Meta["ip"] == nil || it.Meta["content_hash"] == nil || it.ActorName != "alice" {
				t.Errorf("memory.update entry = %+v", it)
			}
		}
		if it.Action == "project.settings" {
			if s, ok := it.Meta["settings"].(map[string]any); !ok || s["inject_trust"] == nil {
				t.Errorf("settings diff missing: %v", it.Meta)
			}
		}
	}

	// bob (team admin, not instance admin) sees team-project and team
	// entries and his own, but not alice's personal project or failed logins.
	var bp page
	bob.Do("GET", "/v1/audit?limit=200", nil).Want(200).JSON(&bp)
	seenTeamMemory := false
	for _, it := range bp.Items {
		if it.ProjectID == e.Project.ID {
			t.Errorf("bob sees alice's personal entry %s", it.Action)
		}
		if it.Action == "auth.login_failed" && it.Actor.ID != bobP.UserID {
			t.Errorf("bob sees someone's failed login")
		}
		if it.Action == "memory.create" && it.ProjectID == tp.Project.ID {
			seenTeamMemory = true
		}
	}
	if !seenTeamMemory || actions(bp)["team.member.add"] == 0 {
		t.Errorf("bob's audit = %v", actions(bp))
	}
	bob.Do("GET", "/v1/audit?project_id="+e.Project.ID, nil).WantError(404, api.CodeNotFound)

	// carol (member) does not see the team project's log.
	var cp page
	carol.Do("GET", "/v1/audit?project_id="+tp.Project.ID, nil).WantError(404, api.CodeNotFound)
	carol.Do("GET", "/v1/audit", nil).Want(200).JSON(&cp)
	for _, it := range cp.Items {
		if it.ProjectID != carolProj.ID && (it.ProjectID != "" || it.Actor.ID != carolP.UserID) {
			t.Errorf("carol sees %+v", it)
		}
	}

	// Filters and pagination.
	var f page
	alice.Do("GET", "/v1/audit?action=memory.&project_id="+e.Project.ID, nil).Want(200).JSON(&f)
	for _, it := range f.Items {
		if !strings.HasPrefix(it.Action, "memory.") || it.ProjectID != e.Project.ID {
			t.Errorf("filtered entry %+v", it)
		}
	}
	if len(f.Items) < 4 {
		t.Errorf("memory.* entries: %d", len(f.Items))
	}
	seen := map[int64]bool{}
	cursor := ""
	for i := 0; i < 100; i++ {
		var pg page
		alice.Do("GET", "/v1/audit?limit=3&cursor="+cursor, nil).Want(200).JSON(&pg)
		for _, it := range pg.Items {
			if seen[it.ID] {
				t.Fatalf("duplicate entry %d", it.ID)
			}
			seen[it.ID] = true
		}
		if pg.NextCursor == "" {
			break
		}
		cursor = pg.NextCursor
	}
	if len(seen) != len(all.Items) {
		t.Errorf("paged %d entries, want %d", len(seen), len(all.Items))
	}
	alice.Do("GET", "/v1/audit?since=yesterday", nil).WantError(400, api.CodeInvalidArgument)
	alice.Do("GET", "/v1/audit?since=2000-01-01&until=2000-01-02", nil).Want(200).JSON(&f)
	if len(f.Items) != 0 {
		t.Errorf("time range: %d", len(f.Items))
	}

	_, key := e.Agent(e.Alice, "cc", domain.PermRead, e.Project)
	e.Bearer(key).Do("GET", "/v1/audit", nil).WantError(403, api.CodeForbidden)
}
