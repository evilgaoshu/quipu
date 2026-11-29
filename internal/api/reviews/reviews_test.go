package reviews_test

import (
	"encoding/json"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

type reviewPage struct {
	Items      []service.ReviewView `json:"items"`
	NextCursor string               `json:"next_cursor"`
}

type decision struct {
	Review service.ReviewView `json:"review"`
	Memory domain.Memory      `json:"memory"`
}

func TestReviewApproveFlow(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	_, key := e.Agent(e.Alice, "laptop", domain.PermAll, e.Project)
	ag := e.Bearer(key)

	var m domain.Memory
	c.Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]any{"content": "Deploys happen on Fridays", "kind": "fact"}).Want(201).JSON(&m)
	ag.Do("PATCH", "/v1/memories/"+m.ID, map[string]any{"content": "Deploys happen on Thursdays", "reason": "schedule moved"}).Want(202)

	var p reviewPage
	c.Do("GET", "/v1/reviews", nil).Want(200).JSON(&p)
	if len(p.Items) != 1 {
		t.Fatalf("pending = %+v", p)
	}
	rv := p.Items[0]
	var proposed map[string]any
	_ = json.Unmarshal(rv.Proposed, &proposed)
	if rv.Action != "update" || rv.MemoryID != m.ID || rv.ProposedBy.Type != domain.ActorAgent || rv.ProposerName != "laptop" ||
		rv.Current == nil || rv.Current.Content != "Deploys happen on Fridays" || proposed["content"] != "Deploys happen on Thursdays" ||
		rv.Reason != "schedule moved" || rv.Stale || rv.BaseVersion != 1 {
		t.Errorf("review view = %+v", rv)
	}
	c.Do("GET", "/v1/reviews/"+rv.ID, nil).Want(200)
	c.Do("GET", "/v1/reviews?project_id="+e.Project.ID+"&status=pending", nil).Want(200).JSON(&p)
	if len(p.Items) != 1 {
		t.Errorf("filtered = %d", len(p.Items))
	}

	// Agents cannot see or decide reviews.
	ag.Do("GET", "/v1/reviews", nil).WantError(403, api.CodeForbidden)
	ag.Do("POST", "/v1/reviews/"+rv.ID+"/approve", nil).WantError(403, api.CodeForbidden)

	// Approve with an edited content.
	var d decision
	c.Do("POST", "/v1/reviews/"+rv.ID+"/approve", map[string]any{"note": "ok", "edited_content": "Deploys happen on Thursdays at 10:00"}).Want(200).JSON(&d)
	if d.Review.Status != domain.ReviewApproved || d.Review.DecidedBy != e.Alice.UserID || d.Review.DecisionNote != "ok" ||
		d.Memory.Content != "Deploys happen on Thursdays at 10:00" || d.Memory.Version != 2 || d.Memory.Trust != domain.TrustHuman {
		t.Errorf("approve = %+v", d)
	}
	c.Do("POST", "/v1/reviews/"+rv.ID+"/approve", nil).WantError(409, api.CodeConflict)
	c.Do("POST", "/v1/reviews/"+rv.ID+"/reject", nil).WantError(409, api.CodeConflict)

	var vs struct {
		Items []domain.MemoryVersion `json:"items"`
	}
	c.Do("GET", "/v1/memories/"+m.ID+"/versions", nil).Want(200).JSON(&vs)
	if len(vs.Items) != 2 || vs.Items[0].Actor.Type != domain.ActorUser || vs.Items[0].Op != domain.OpUpdate {
		t.Errorf("versions after approve = %+v", vs.Items)
	}
	c.Do("GET", "/v1/reviews", nil).Want(200).JSON(&p)
	if len(p.Items) != 0 {
		t.Errorf("still pending: %+v", p.Items)
	}
	c.Do("GET", "/v1/reviews?status=approved", nil).Want(200).JSON(&p)
	if len(p.Items) != 1 {
		t.Errorf("approved: %+v", p.Items)
	}
	c.Do("GET", "/v1/reviews?status=whatever", nil).WantError(400, api.CodeInvalidArgument)
}

func TestReviewRejectAndArchive(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	c.Do("PUT", "/v1/projects/"+e.Project.ID+"/settings", map[string]any{"agent_write_review": true}).Want(200)
	_, key := e.Agent(e.Alice, "laptop", domain.PermAll, e.Project)
	ag := e.Bearer(key)

	// A pending add, rejected: the memory ends up soft-deleted.
	var q struct {
		Memory domain.Memory `json:"memory"`
		Review domain.Review `json:"review"`
	}
	ag.Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]any{"content": "Questionable claim", "kind": "fact"}).Want(202).JSON(&q)
	var d decision
	c.Do("POST", "/v1/reviews/"+q.Review.ID+"/approve", map[string]any{"bogus": true}).WantError(400, api.CodeInvalidJSON)
	c.Do("POST", "/v1/reviews/"+q.Review.ID+"/reject", map[string]any{"note": "not true"}).Want(200).JSON(&d)
	if d.Review.Status != domain.ReviewRejected || d.Memory.Status != domain.StatusDeleted {
		t.Errorf("reject add = %+v", d)
	}

	// A pending add, approved: active and human.
	ag.Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]any{"content": "Good claim", "kind": "fact"}).Want(202).JSON(&q)
	var p reviewPage
	c.Do("GET", "/v1/reviews", nil).Want(200).JSON(&p)
	if len(p.Items) != 1 || p.Items[0].Action != "add" || !json.Valid(p.Items[0].Proposed) || string(p.Items[0].Proposed) == "{}" {
		t.Errorf("add review view = %+v", p.Items)
	}
	c.Do("POST", "/v1/reviews/"+q.Review.ID+"/approve", nil).Want(200).JSON(&d)
	if d.Memory.Status != domain.StatusActive || d.Memory.Trust != domain.TrustHuman {
		t.Errorf("approve add = %+v", d)
	}

	// Archive proposals: edited_content is not allowed; approval archives.
	var arch struct {
		Review domain.Review `json:"review"`
	}
	ag.Do("POST", "/v1/memories/"+d.Memory.ID+"/archive", map[string]any{"reason": "outdated"}).Want(202).JSON(&arch)
	c.Do("POST", "/v1/reviews/"+arch.Review.ID+"/approve", map[string]any{"edited_content": "x"}).WantError(400, api.CodeInvalidArgument)
	c.Do("POST", "/v1/reviews/"+arch.Review.ID+"/approve", nil).Want(200).JSON(&d)
	if d.Memory.Status != domain.StatusArchived {
		t.Errorf("approve archive = %+v", d)
	}
}

func TestReviewIsolationAndStale(t *testing.T) {
	e := apitest.New(t)
	e.User("bob")
	c := e.Login("alice", apitest.Password)
	_, key := e.Agent(e.Alice, "laptop", domain.PermAll, e.Project)
	var m domain.Memory
	c.Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]any{"content": "v1", "kind": "fact"}).Want(201).JSON(&m)
	var q struct {
		Review domain.Review `json:"review"`
	}
	e.Bearer(key).Do("PATCH", "/v1/memories/"+m.ID, map[string]any{"content": "agent v2", "reason": "r"}).Want(202).JSON(&q)

	bob := e.Login("bob", apitest.Password)
	var p reviewPage
	bob.Do("GET", "/v1/reviews", nil).Want(200).JSON(&p)
	if len(p.Items) != 0 {
		t.Errorf("bob sees alice's reviews: %+v", p.Items)
	}
	bob.Do("GET", "/v1/reviews/"+q.Review.ID, nil).WantError(404, api.CodeNotFound)
	bob.Do("POST", "/v1/reviews/"+q.Review.ID+"/approve", nil).WantError(404, api.CodeNotFound)
	bob.Do("GET", "/v1/reviews?project_id="+e.Project.ID, nil).WantError(404, api.CodeNotFound)

	// The user edits the memory meanwhile: the proposal is flagged stale.
	c.Do("PATCH", "/v1/memories/"+m.ID, map[string]any{"content": "user v2"}).Want(200)
	var v service.ReviewView
	c.Do("GET", "/v1/reviews/"+q.Review.ID, nil).Want(200).JSON(&v)
	if !v.Stale || v.Current.Content != "user v2" {
		t.Errorf("stale view = %+v", v)
	}
}
