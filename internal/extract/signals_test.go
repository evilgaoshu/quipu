package extract

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// queueAllAdds makes every extracted add wait for review, so that each one
// has a review item.
func queueAllAdds(t *testing.T, f *dedupeFixture) {
	t.Helper()
	on := true
	if _, err := f.svc.Projects.Update(context.Background(), f.alice, f.project.ID,
		service.UpdateProjectInput{Settings: &domain.ProjectSettings{AgentWriteReview: &on}}); err != nil {
		t.Fatal(err)
	}
	f.targets = f.ext.targets(context.Background(), f.sess)
}

func (f *dedupeFixture) proposed(t *testing.T, reviewID string) map[string]any {
	t.Helper()
	r, err := f.st.GetReview(context.Background(), reviewID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(r.Proposed, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestExtractionReviewSignals(t *testing.T) {
	ctx := context.Background()
	f := newDedupeFixture(t, false)
	old := f.seedMemory(t, "Release notes live in the changelog file")
	queueAllAdds(t, f)

	add := func(content, mode string, conflicts ...string) map[string]any {
		t.Helper()
		out := f.ext.apply(ctx, f.agentP, f.sess, f.targets, Proposal{
			Op: "add", Kind: "fact", Mode: mode, Target: "project", Content: content, ConflictsWith: conflicts,
		}, time.Time{})
		if out.Action != ActPendingReview {
			t.Fatalf("%q: outcome %+v", content, out)
		}
		return f.proposed(t, out.ReviewID)
	}
	check := func(name string, got, want map[string]any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: proposed = %v, want %v", name, got, want)
		}
	}

	check("plain", add("Deploys run on Tuesdays", "auto"), map[string]any{"signals": 1.0})
	check("pinned", add("Always answer in French", "pinned"),
		map[string]any{"signals": 1.0, "suggested_pinned": true})
	check("unknown conflict", add("The API listens on port 9000", "auto", "m:nosuch"),
		map[string]any{"signals": 1.0, "conflict": []any{"nosuch"}})
	check("unusable conflict", add("Logs are shipped to object storage", "auto", ""),
		map[string]any{"signals": 1.0, "conflict": []any{"unknown"}})
	check("known conflict", add("Tickets are tracked in a spreadsheet", "auto", "m:"+old.ID),
		map[string]any{"signals": 1.0, "conflict": []any{old.ID}, "supersedes": []any{old.ID}})

	// Without update permission Create refuses the supersedes and the memory
	// is stored again without relations; the conflict must survive.
	if _, err := f.svc.Grants.Put(ctx, f.alice, f.agent.ID, f.project.ID, domain.PermRead|domain.PermWrite); err != nil {
		t.Fatal(err)
	}
	check("retry without relations", add("Invoices are generated monthly", "pinned", old.ID),
		map[string]any{"signals": 1.0, "conflict": []any{old.ID}, "suggested_pinned": true})

	// An update proposal carries the marker only.
	if _, err := f.svc.Grants.Put(ctx, f.alice, f.agent.ID, f.project.ID, domain.PermAll); err != nil {
		t.Fatal(err)
	}
	up := f.ext.apply(ctx, f.agentP, f.sess, f.targets, Proposal{
		Op: "update", TargetID: &old.ID, Content: "Release notes live in CHANGELOG.md", Mode: "pinned",
		ConflictsWith: []string{old.ID},
	}, time.Time{})
	if up.Action != ActUpdateProposed {
		t.Fatalf("update outcome %+v", up)
	}
	check("update", f.proposed(t, up.ReviewID),
		map[string]any{"signals": 1.0, "content": "Release notes live in CHANGELOG.md"})
}

func TestClientExtractionReviewSignals(t *testing.T) {
	ctx := context.Background()
	f := newDedupeFixture(t, false)
	queueAllAdds(t, f)
	f.ext.cfg.Extractor = config.ExtractorClient
	if _, err := f.st.AppendSessionEvents(ctx, f.sess.ID, []store.SessionEvent{
		{Seq: 1, Role: "user", Content: "Always answer in French. The API moved to port 9000.", Tokens: 20},
	}); err != nil {
		t.Fatal(err)
	}
	claim, err := f.ext.ClaimClient(ctx, f.agentP, ClaimInput{SessionID: f.sess.ID})
	if err != nil || claim == nil {
		t.Fatalf("ClaimClient = %v, %v", claim, err)
	}
	res, err := f.ext.SubmitClient(ctx, f.agentP, claim.LeaseID, SubmitInput{
		LeaseToken: claim.LeaseToken, Harness: "claude-code",
		RawOutput: `{"memories":[
			{"op":"add","kind":"preference","mode":"pinned","target":"project","content":"Always answer in French"},
			{"op":"add","kind":"fact","mode":"auto","target":"project","content":"The API listens on port 9000","conflicts_with":["m:nosuch"]}
		]}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	var outcomes []Outcome
	if err := json.Unmarshal(res.Run.Results, &outcomes); err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 2 {
		t.Fatalf("outcomes = %+v", outcomes)
	}
	for i, want := range []map[string]any{
		{"signals": 1.0, "suggested_pinned": true},
		{"signals": 1.0, "conflict": []any{"nosuch"}},
	} {
		if got := f.proposed(t, outcomes[i].ReviewID); !reflect.DeepEqual(got, want) {
			t.Errorf("outcome %d: proposed = %v, want %v", i, got, want)
		}
	}
}
