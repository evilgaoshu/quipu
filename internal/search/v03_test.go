package search_test

import (
	"context"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/service"
)

// A superseded memory is still found but ranked below its replacement and
// flagged.
func TestSupersededRankedDown(t *testing.T) {
	f := newFx(t, true)
	ctx := context.Background()
	old := f.add(t, f.user, f.project.ID, "Deploy the widgets service with make deploy", domain.KindProcedure)
	repl := f.add(t, f.user, f.project.ID, "Deploy widgets through the release workflow", domain.KindProcedure)
	drain(t, f.a)
	q := search.Request{Query: "deploy the widgets service with make deploy"}
	res, err := f.a.Search.Search(ctx, f.user, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) < 2 || res.Items[0].Memory.ID != old.ID {
		t.Fatalf("before: %v", ids(res))
	}
	_, err = f.a.Memories.AddRelation(ctx, f.user, repl.ID, service.AddRelationInput{ToID: old.ID, Type: domain.RelSupersedes})
	if err != nil {
		t.Fatal(err)
	}
	res, _ = f.a.Search.Search(ctx, f.user, q)
	if len(res.Items) < 2 || res.Items[0].Memory.ID != repl.ID {
		t.Fatalf("after: %v", ids(res))
	}
	for _, it := range res.Items {
		if it.Memory.ID == old.ID && (!it.Signals.Superseded || len(it.Memory.SupersededBy) != 1) {
			t.Errorf("superseded flag: %+v", it)
		}
	}
}
