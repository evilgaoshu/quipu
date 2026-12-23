package digest_test

import (
	"context"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/digest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Reviews as the service really writes them get the expected verdict.
func TestReviewContract(t *testing.T) {
	e := apitest.New(t)
	ctx := context.Background()
	on := true
	_, err := e.App.Projects.Update(ctx, e.Alice, e.Project.ID, service.UpdateProjectInput{Settings: &domain.ProjectSettings{AgentWriteReview: &on}})
	e.Must(err)
	ag, _ := e.Agent(e.Alice, "cc", domain.PermAll, e.Project)
	rs := func() []*domain.Review {
		out, err := e.App.Store.ListReviews(ctx, store.ReviewFilter{ProjectIDs: []string{e.Project.ID}, Limit: 50})
		e.Must(err)
		return out
	}
	p := &domain.Principal{Type: domain.ActorAgent, UserID: e.Alice.UserID, AgentID: ag, AgentName: "cc"}
	want := map[string]digest.Rule{}
	add := func(rule digest.Rule, in service.CreateMemoryInput) {
		in.ProjectID, in.Kind = e.Project.ID, domain.KindFact
		res, err := e.App.Memories.Create(ctx, p, in)
		e.Must(err)
		want[res.Review.ID] = rule
	}
	add(digest.RuleNew, service.CreateMemoryInput{Content: "Deploys run on Tuesdays"})
	add(digest.RuleConflict, service.CreateMemoryInput{Content: "Port is 9000", ConflictsWith: []string{""}})
	add(digest.RulePinned, service.CreateMemoryInput{Content: "Answer in French", SuggestedPinned: true})
	h, err := e.App.Memories.Create(ctx, e.Alice, service.CreateMemoryInput{ProjectID: e.Project.ID, Kind: domain.KindFact, Content: "By a person"})
	e.Must(err)
	id := h.Memory.ID
	c, k, m := "By an agent", domain.KindNote, domain.ModeManual
	exp := time.Now().Add(time.Hour)
	pe := &exp
	res, err := e.App.Memories.Update(ctx, p, id, service.UpdateMemoryInput{Content: &c, Kind: &k, Mode: &m, Scope: &domain.Scope{Tags: []string{"x"}}, ExpiresAt: &pe})
	e.Must(err)
	want[res.Review.ID] = digest.RuleHumanMemory
	res, err = e.App.Memories.Restore(ctx, p, id, 1, "")
	e.Must(err)
	want[res.Review.ID] = digest.RuleHumanMemory
	res, err = e.App.Memories.Propose(ctx, p, id, service.ProposeInput{Op: "archive"})
	e.Must(err)
	want[res.Review.ID] = digest.RuleHumanMemory
	got := 0
	for _, r := range rs() {
		mem, err := e.App.Store.GetMemory(ctx, r.MemoryID)
		e.Must(err)
		d := digest.Decide(digest.Input{Review: *r, Memory: mem, Similar: digest.Similarity{Mode: digest.ModeKeyword},
			Thresholds: digest.DefaultThresholds(), Now: time.Now(), Since: time.Unix(1, 0), ExpireDays: 30})
		if d.Rule != want[r.ID] {
			t.Errorf("%s %s: rule %s, want %s", r.Op, r.Proposed, d.Rule, want[r.ID])
		}
		got++
	}
	if got != len(want) {
		t.Errorf("%d reviews, want %d", got, len(want))
	}
}
