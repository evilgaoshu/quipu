package mcpserver_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Review signals are set by the server only.
func TestMCPCannotSetReviewSignals(t *testing.T) {
	e := apitest.New(t)
	on := true
	_, err := e.App.Projects.Update(e.Ctx, e.Alice, e.Project.ID,
		service.UpdateProjectInput{Settings: &domain.ProjectSettings{AgentWriteReview: &on}})
	e.Must(err)
	_, key := e.Agent(e.Alice, "cc", domain.PermAll, e.Project)
	s := connect(t, e, key)

	for name, val := range map[string]any{
		"signals": 0, "conflict": []string{"x"}, "conflicts_with": []string{"x"},
		"ConflictsWith": []string{"x"}, "suggested_pinned": true, "SuggestedPinned": true,
	} {
		if msg := s.call("memory_add", map[string]any{
			"content": "forged " + name, "kind": "fact", "project": e.Project.ID, name: val,
		}, nil, nil); msg == "" {
			t.Errorf("memory_add accepted %q", name)
		}
	}
	var out writeOut
	if msg := s.call("memory_add", map[string]any{"content": "plain", "kind": "fact", "project": e.Project.ID}, nil, &out); msg != "" {
		t.Fatal(msg)
	}
	rs, err := e.App.Store.ListReviews(e.Ctx, store.ReviewFilter{ProjectIDs: []string{e.Project.ID}, Limit: 50})
	e.Must(err)
	if len(rs) != 1 {
		t.Fatalf("reviews = %d, want the plain add only", len(rs))
	}
	var got map[string]any
	e.Must(json.Unmarshal(rs[0].Proposed, &got))
	if want := (map[string]any{"signals": 1.0}); !reflect.DeepEqual(got, want) {
		t.Errorf("proposed = %v, want %v", got, want)
	}
}
