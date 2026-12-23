package service

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
)

func (e *env) proposed(r *domain.Review) map[string]any {
	e.t.Helper()
	if r == nil {
		e.t.Fatal("not queued for review")
	}
	stored, err := e.st.GetReview(e.ctx, r.ID)
	e.must(err)
	out := map[string]any{}
	e.must(json.Unmarshal(stored.Proposed, &out))
	return out
}

func TestConflictSignal(t *testing.T) {
	long := strings.Repeat("é", maxConflictIDLen+5)
	many := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l"}
	for _, c := range []struct {
		name     string
		in, want []string
	}{
		{"nothing reported", nil, nil},
		{"empty list", []string{}, nil},
		{"trim, prefix, dedupe", []string{" m:01A ", "01A", "", "m: 01B"}, []string{"01A", "01B"}},
		{"nothing usable", []string{"", "  ", "m:"}, []string{unknownConflict}},
		{"length cap", []string{long}, []string{strings.Repeat("é", maxConflictIDLen)}},
		{"count cap", many, many[:MaxRelationsPerWrite]},
	} {
		if got := conflictSignal(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: conflictSignal(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
	secret := "sk-" + strings.Repeat("a1B2c3D4", 5)
	if got := conflictSignal([]string{secret}); len(got) != 1 || strings.Contains(got[0], secret) {
		t.Errorf("secret kept: %q", got)
	}
}

func TestReviewSignalsOnCreate(t *testing.T) {
	e := newEnv(t)
	on := true
	_, err := e.svc.Projects.Update(e.ctx, e.alice, e.proj.ID, UpdateProjectInput{Settings: &domain.ProjectSettings{AgentWriteReview: &on}})
	e.must(err)
	ag := e.agent(e.alice, "bot", domain.PermAll, e.proj)
	add := func(in CreateMemoryInput) *MutationResult {
		t.Helper()
		in.ProjectID, in.Kind = e.proj.ID, domain.KindFact
		res, err := e.svc.Memories.Create(e.ctx, ag, in)
		e.must(err)
		return res
	}

	plain := add(CreateMemoryInput{Content: "plain"})
	if got, want := e.proposed(plain.Review), (map[string]any{"signals": 1.0}); !reflect.DeepEqual(got, want) {
		t.Errorf("plain add proposed = %v, want %v", got, want)
	}

	flagged := add(CreateMemoryInput{Content: "flagged", ConflictsWith: []string{"m:nosuch"}, SuggestedPinned: true})
	want := map[string]any{"signals": 1.0, "conflict": []any{"nosuch"}, "suggested_pinned": true}
	if got := e.proposed(flagged.Review); !reflect.DeepEqual(got, want) {
		t.Errorf("flagged add proposed = %v, want %v", got, want)
	}

	// The extra keys neither block approval nor change what it applies.
	dec, err := e.svc.Reviews.Approve(e.ctx, e.alice, flagged.Review.ID, ApproveInput{})
	e.must(err)
	if m := dec.Memory; m.Status != domain.StatusActive || m.Mode != domain.ModeAuto || m.Content != "flagged" {
		t.Errorf("approved memory: %+v", m)
	}
}

func TestReviewSignalsOnProposeAndAgentChanges(t *testing.T) {
	e := newEnv(t)
	ag := e.agent(e.alice, "bot", domain.PermAll, e.proj)
	check := func(op string, res *MutationResult, err error) *MutationResult {
		t.Helper()
		e.must(err)
		got := e.proposed(res.Review)
		if got["signals"] != 1.0 {
			t.Errorf("%s: proposed = %v, want signals", op, got)
		}
		if _, ok := got["conflict"]; ok {
			t.Errorf("%s: unexpected conflict: %v", op, got)
		}
		if _, ok := got["suggested_pinned"]; ok {
			t.Errorf("%s: unexpected suggested_pinned: %v", op, got)
		}
		return res
	}

	m := e.create(e.alice, "confirmed by a person")
	content := "changed by an agent"
	res, err := e.svc.Memories.Update(e.ctx, ag, m.ID, UpdateMemoryInput{Content: &content})
	up := check("update", res, err)
	res, err = e.svc.Memories.Archive(e.ctx, ag, m.ID, "")
	check("archive", res, err)
	res, err = e.svc.Memories.Delete(e.ctx, ag, m.ID, "")
	check("delete", res, err)
	res, err = e.svc.Memories.Restore(e.ctx, ag, m.ID, 1, "")
	check("restore", res, err)
	res, err = e.svc.Memories.Propose(e.ctx, ag, m.ID, ProposeInput{Op: "update", Content: "proposed text"})
	check("propose update", res, err)
	res, err = e.svc.Memories.Propose(e.ctx, ag, m.ID, ProposeInput{Op: "archive"})
	check("propose archive", res, err)

	dec, err := e.svc.Reviews.Approve(e.ctx, e.alice, up.Review.ID, ApproveInput{})
	e.must(err)
	if dec.Memory.Content != content {
		t.Errorf("approved update: %q", dec.Memory.Content)
	}

	_, err = e.svc.Memories.Archive(e.ctx, e.alice, m.ID, "")
	e.must(err)
	res, err = e.svc.Memories.Unarchive(e.ctx, ag, m.ID, "")
	check("unarchive", res, err)
}

func TestReviewSignalsNotOnImport(t *testing.T) {
	e := newEnv(t)
	rep, err := e.svc.Memories.Import(e.ctx, e.alice, &ImportBatch{Format: "test", Memories: []ImportMemory{
		{Line: 1, Memory: domain.Memory{Content: "imported and waiting", Status: domain.StatusPending}},
	}}, ImportOptions{TargetProjectID: e.proj.ID})
	e.must(err)
	if rep.Created != 1 {
		t.Fatalf("report: %+v", rep)
	}
	page, err := e.svc.Reviews.List(e.ctx, e.alice, ListReviewsInput{MemoryID: rep.Items[0].MemoryID})
	e.must(err)
	if len(page.Items) != 1 {
		t.Fatalf("reviews: %+v", page.Items)
	}
	var got map[string]any
	e.must(json.Unmarshal(page.Items[0].Proposed, &got))
	for _, k := range []string{"signals", "conflict", "suggested_pinned"} {
		if _, ok := got[k]; ok {
			t.Errorf("imported review has %q: %v", k, got)
		}
	}
}
