package stats_test

import (
	"testing"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// REST contract of the v0.3 endpoints: stats, relations, batch/stale
// memory listing, user search and audit target names.
func TestV03Endpoints(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	mk := func(content string) *domain.Memory {
		res, err := e.App.Memories.Create(e.Ctx, e.Alice, service.CreateMemoryInput{ProjectID: e.Project.ID, Content: content, Kind: domain.KindFact})
		e.Must(err)
		return res.Memory
	}
	old, repl := mk("Builds run locally"), mk("Builds run on the remote machine")

	// Stats.
	var ov service.StatsOverview
	c.Do("GET", "/v1/stats/overview?days=7", nil).Want(200).JSON(&ov)
	if ov.Memories.Total != 2 || len(ov.Trend) != 7 || ov.Days != 7 {
		t.Errorf("overview = %+v", ov)
	}
	var inj service.StatsInjections
	c.Do("GET", "/v1/stats/injections?project_id="+e.Project.ID+"&top=5", nil).Want(200).JSON(&inj)
	if inj.ActiveAuto != 2 || inj.NeverInjectedAuto != 2 || len(inj.Series) != 30 {
		t.Errorf("injections = %+v", inj)
	}
	var us service.StatsUsage
	c.Do("GET", "/v1/stats/usage", nil).Want(200).JSON(&us)
	if us.Providers == nil || us.Providers.Scope != "instance" {
		t.Errorf("usage providers = %+v", us.Providers)
	}
	c.Do("GET", "/v1/stats/overview?days=0x", nil).WantError(400, "invalid_argument")
	c.Do("GET", "/v1/stats/overview?days=999", nil).WantError(400, "invalid_argument")
	c.Do("GET", "/v1/stats/usage?project_id=01NOPE", nil).WantError(404, "not_found")
	_, key := e.Agent(e.Alice, "cc", domain.PermRead|domain.PermWrite|domain.PermUpdate, e.Project)
	e.Bearer(key).Do("GET", "/v1/stats/overview", nil).WantError(403, "forbidden")

	// Relations.
	var rv service.RelationView
	c.Do("POST", "/v1/memories/"+repl.ID+"/relations", map[string]any{"to_id": old.ID, "type": "supersedes", "note": "moved"}).
		Want(201).JSON(&rv)
	if rv.Direction != "outgoing" || !rv.Effective || rv.Other.ID != old.ID {
		t.Errorf("relation = %+v", rv)
	}
	c.Do("POST", "/v1/memories/"+repl.ID+"/relations", map[string]any{"to_id": old.ID, "type": "supersedes"}).WantError(409, "conflict")
	c.Do("POST", "/v1/memories/"+repl.ID+"/relations", map[string]any{"to_id": old.ID, "type": "nope"}).WantError(400, "invalid_argument")
	var rels struct {
		Items []service.RelationView `json:"items"`
	}
	c.Do("GET", "/v1/memories/"+old.ID+"/relations", nil).Want(200).JSON(&rels)
	if len(rels.Items) != 1 || rels.Items[0].Direction != "incoming" {
		t.Errorf("relations = %+v", rels.Items)
	}
	var got domain.Memory
	c.Do("GET", "/v1/memories/"+old.ID, nil).Want(200).JSON(&got)
	if len(got.SupersededBy) != 1 {
		t.Errorf("superseded_by = %v", got.SupersededBy)
	}
	// Agents cannot supersede the human memory directly.
	e.Bearer(key).Do("POST", "/v1/memories/"+old.ID+"/relations", map[string]any{"to_id": repl.ID, "type": "supersedes"}).
		WantError(403, "forbidden")
	// memory_add-like REST create with supersedes from an agent goes to review.
	e.Bearer(key).Do("POST", "/v1/projects/"+e.Project.ID+"/memories",
		map[string]any{"content": "Builds run in CI", "kind": "fact", "supersedes": []string{repl.ID}}).Want(202)
	c.Do("DELETE", "/v1/memories/"+old.ID+"/relations?from_id="+repl.ID+"&type=supersedes", nil).Want(204)
	c.Do("DELETE", "/v1/memories/"+old.ID+"/relations", map[string]any{"from_id": repl.ID, "type": "supersedes"}).WantError(404, "not_found")

	// Batch lookup and stale filter.
	var page service.MemoryPage
	c.Do("GET", "/v1/memories?ids="+old.ID+","+repl.ID+",01NOPE", nil).Want(200).JSON(&page)
	if len(page.Items) != 2 {
		t.Errorf("batch = %d", len(page.Items))
	}
	_, err := e.App.Store.Exec(e.Ctx, `UPDATE memories SET updated_at = '2020-01-01T00:00:00.000Z' WHERE id = ?`, old.ID)
	e.Must(err)
	c.Do("GET", "/v1/memories?stale=true", nil).Want(200).JSON(&page)
	if len(page.Items) != 1 || page.Items[0].ID != old.ID || !page.Items[0].Stale {
		t.Errorf("stale = %+v", page.Items)
	}
	c.Do("GET", "/v1/memories?stale=maybe", nil).WantError(400, "invalid_argument")

	// Users ?q=.
	e.User("bobby")
	var users struct {
		Items []domain.User `json:"items"`
	}
	c.Do("GET", "/v1/users?q=BOB", nil).Want(200).JSON(&users)
	if len(users.Items) != 1 || users.Items[0].Username != "bobby" {
		t.Errorf("users?q = %+v", users.Items)
	}

	// Audit target names.
	var audit struct {
		Items []service.AuditEntry `json:"items"`
	}
	c.Do("GET", "/v1/audit?action=memory.create&limit=10", nil).Want(200).JSON(&audit)
	found := false
	for _, a := range audit.Items {
		if a.TargetID == old.ID && a.TargetName == "Builds run locally" {
			found = true
		}
	}
	if !found {
		t.Errorf("audit target names: %+v", audit.Items)
	}
	var n int
	e.Must(e.App.Store.QueryRow(e.Ctx, `SELECT count(*) FROM memory_activity_days`).Scan(&n))
	if n == 0 {
		t.Error("activity rollup empty")
	}
	_ = store.HitWindow
}
